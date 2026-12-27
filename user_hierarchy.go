package connect_backup

import (
	"context"
	"errors"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// sameNamedGroup is a hierarchy group whose name another group has too, under another parent. Its file (writers.go) is
// named file: its name and ID, as the other's has the name alone.
type sameNamedGroup struct {
	types.HierarchyGroup
	file string
}

// hierarchyGroupFiles is each of groups as it's to be written. A file is named for its group, but Connect lets groups
// under different parents share a name: the one with the lowest ID keeps the file named for the name alone, whatever
// order Connect lists them in, and each of the others is a sameNamedGroup. listed is every group the instance has, by
// ID, those that couldn't be described included: one of them keeps its file from the last backup.
func hierarchyGroupFiles(groups []types.HierarchyGroup, listed map[string]string) []any {
	lowest := map[string]string{}
	for id, name := range listed {
		if l, ok := lowest[name]; !ok || id < l {
			lowest[name] = id
		}
	}
	files := make([]any, len(groups))
	for i, g := range groups {
		name, id := aws.ToString(g.Name), aws.ToString(g.Id)
		if id == lowest[name] {
			files[i] = g
			continue
		}
		// A group may really be named "Team~<id>": its file is its own
		file := name + "~" + id
		for lowest[file] != "" {
			file += "~" + id
		}
		files[i] = sameNamedGroup{g, file}
	}
	return files
}

// backupUserHierarchyGroups writes each hierarchy group to a file, once all are described: a file's name depends on
// whether another group has the group's name (hierarchyGroupFiles)
func (cb ConnectBackup) backupUserHierarchyGroups(ctx context.Context) error {
	cb.start(UserHierarchyGroups, "user Hierarchy Groups")
	var errs []error
	var groups []types.HierarchyGroup
	listed := map[string]string{} // names by ID
	err := eachPage(ctx, connect.NewListUserHierarchyGroupsPaginator(cb.Svc, &connect.ListUserHierarchyGroupsInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(output *connect.ListUserHierarchyGroupsOutput) {

		for _, v := range output.UserHierarchyGroupSummaryList {
			name := aws.ToString(v.Name)
			listed[aws.ToString(v.Id)] = name

			cb.saw(UserHierarchyGroups, v.Id)
			result, err := cb.Svc.DescribeUserHierarchyGroup(ctx, &connect.DescribeUserHierarchyGroupInput{
				InstanceId:       cb.ConnectInstance.Id,
				HierarchyGroupId: v.Id,
			})

			if err == nil && result.HierarchyGroup == nil {
				err = errors.New("no hierarchy group in the answer")
			}
			if err != nil {
				errs = append(errs, cb.describeFailed(UserHierarchyGroups, err, "describe user hierarchy group %q", name))
				continue
			}
			groups = append(groups, *result.HierarchyGroup)
			listed[aws.ToString(v.Id)] = aws.ToString(result.HierarchyGroup.Name) // renamed since it was listed, perhaps
		}
	})
	if err != nil {
		// Which group has the file named for the name alone isn't known without every group: a group's last backup could be
		// written over with another's. None is written, and the last backup's files stay as they are.
		return errors.Join(append(errs, cb.done(UserHierarchyGroups,
			wrapf(err, "list user hierarchy groups, so none is backed up")))...)
	}
	cb.seen.listed(UserHierarchyGroups)
	for i, file := range hierarchyGroupFiles(groups, listed) {
		errs = append(errs, cb.wrote(UserHierarchyGroups,
			cb.TheWriter.write(file), "user hierarchy group %q", aws.ToString(groups[i].Name)))
	}
	return errors.Join(errs...)
}

func (cb ConnectBackup) backupUserHierarchyStructure(ctx context.Context) error {
	cb.start(UserHierarchyStructure, "Hierarchy Structures")

	result, err := cb.Svc.DescribeUserHierarchyStructure(ctx, &connect.DescribeUserHierarchyStructureInput{
		InstanceId: cb.ConnectInstance.Id,
	})

	if err != nil {
		return cb.done(UserHierarchyStructure, wrapf(err, "describe user hierarchy structure"))
	}
	// An instance with no hierarchy has a structure with no levels. None at all is written the same way, so the last
	// backup's levels don't stay.
	var structure types.HierarchyStructure
	if result.HierarchyStructure != nil {
		structure = *result.HierarchyStructure
	}
	return cb.done(UserHierarchyStructure,
		wrapf(cb.TheWriter.write(structure), "write user hierarchy structure"))

}

// restoreUserHierarchyStructure restores common/user-hierarchy-structures.json: the hierarchy's level names, top
// first. Levels the backup doesn't hold are removed, which Connect refuses for a level that has groups. A backup with
// no levels is refused rather than remove the whole hierarchy, and so is --create: an instance has one structure.
func (cr *ConnectRestore) restoreUserHierarchyStructure(ctx context.Context) error {
	if cr.NewName != "" {
		return fmt.Errorf("--create doesn't apply to %s: an instance has one hierarchy structure, restored in place",
			UserHierarchyStructure)
	}
	var s types.HierarchyStructure
	if err := cr.readJSON(ctx, cr.Source, &s); err != nil {
		return err
	}
	var update types.HierarchyStructureUpdate
	slots := []**types.HierarchyLevelUpdate{&update.LevelOne, &update.LevelTwo, &update.LevelThree, &update.LevelFour,
		&update.LevelFive}
	levels := []*types.HierarchyLevel{s.LevelOne, s.LevelTwo, s.LevelThree, s.LevelFour, s.LevelFive}
	n := 0
	for i, l := range levels {
		if l == nil {
			continue
		}
		if i != n {
			return fmt.Errorf("user hierarchy structure source %s has level %d but not level %d", cr.Source, i+1, n+1)
		}
		if aws.ToString(l.Name) == "" {
			return fmt.Errorf("level %d has no Name in user hierarchy structure source %s", i+1, cr.Source)
		}
		*slots[i] = &types.HierarchyLevelUpdate{Name: l.Name}
		n++
	}
	if n == 0 {
		return fmt.Errorf("no hierarchy levels in user hierarchy structure source %s (not a %s file?)", cr.Source,
			UserHierarchyStructure)
	}
	if _, err := cr.connectAPI().UpdateUserHierarchyStructure(ctx, &connect.UpdateUserHierarchyStructureInput{
		InstanceId: cr.ConnectInstanceId, HierarchyStructure: &update,
	}); err != nil {
		return fmt.Errorf("could not update user hierarchy structure: %w", err)
	}
	return nil
}

// restoreUserHierarchyGroup restores a user-hierarchy-groups/ file. In place, by the group's ID, it puts back the
// group's name: Connect can't move a group to another parent. With --create it makes a new group of that name under
// the backup's parent group (none for a top-level group), which must exist. In another instance a group is the group
// with the same path of names from the top there (remap.go). Either way its tags are added (tags.go).
func (cr *ConnectRestore) restoreUserHierarchyGroup(ctx context.Context) error {
	var g types.HierarchyGroup
	if err := cr.readJSON(ctx, cr.Source, &g); err != nil {
		return err
	}
	// LevelId tells a group file from another type's, a flow's say, which has an Id and Name too
	if g.Id == nil || g.Name == nil || g.LevelId == nil {
		return fmt.Errorf("no Id, Name and LevelId in user hierarchy group source %s (not a %s file?)", cr.Source,
			UserHierarchyGroups)
	}
	svc := cr.connectAPI()
	m := cr.mapper(g.Arn)

	if cr.NewName != "" {
		parent, err := hierarchyParent(g)
		if err != nil {
			return fmt.Errorf("user hierarchy group source %s: %w", cr.Source, err)
		}
		if parent, err = m.refID(ctx, UserHierarchyGroups, parent, parentPath(g)); err != nil {
			return fmt.Errorf("could not map user hierarchy group %q's parent to instance %s: %w", aws.ToString(g.Name),
				aws.ToString(cr.ConnectInstanceId), err)
		}
		out, err := svc.CreateUserHierarchyGroup(ctx, &connect.CreateUserHierarchyGroupInput{
			InstanceId: cr.ConnectInstanceId, Name: aws.String(cr.NewName), ParentGroupId: parent,
			Tags: restoredTags(g.Tags),
		})
		if err != nil {
			return fmt.Errorf("could not create user hierarchy group: %w", err)
		}
		name := cr.NewName
		if p := parentPath(g); p != "" {
			name = p + groupPathSep + name
		}
		m.made(UserHierarchyGroups, objectRef{id: *g.Id, name: name, own: cr.NewName}, out.HierarchyGroupId)
		return nil
	}

	id, err := m.objectID(ctx, UserHierarchyGroups, g.Id, groupPath(g))
	if err != nil {
		return err
	}
	if _, err := svc.UpdateUserHierarchyGroupName(ctx, &connect.UpdateUserHierarchyGroupNameInput{
		InstanceId: cr.ConnectInstanceId, HierarchyGroupId: id, Name: g.Name,
	}); err != nil {
		return fmt.Errorf("could not update user hierarchy group name (a deleted group is made again with --create): %w",
			err)
	}
	return wrapf(cr.restoreTags(ctx, svc, g.Arn, id, g.Tags), "user hierarchy group %q", aws.ToString(g.Name))
}

// hierarchyParent is the ID of g's parent group, read from its hierarchy path: the group at the level above g's own.
// It's nil for a top-level group, and an error when the path doesn't hold g.
func hierarchyParent(g types.HierarchyGroup) (*string, error) {
	var path []*types.HierarchyGroupSummary
	if p := g.HierarchyPath; p != nil {
		path = []*types.HierarchyGroupSummary{p.LevelOne, p.LevelTwo, p.LevelThree, p.LevelFour, p.LevelFive}
	}
	for i, level := range path {
		if level == nil || aws.ToString(level.Id) != aws.ToString(g.Id) {
			continue
		}
		if i == 0 {
			return nil, nil
		}
		if path[i-1] == nil || path[i-1].Id == nil {
			return nil, fmt.Errorf("no parent group at level %d of the hierarchy path", i)
		}
		return path[i-1].Id, nil
	}
	return nil, errors.New("the hierarchy path doesn't hold the group, so its parent isn't known")
}
