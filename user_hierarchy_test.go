package connect_backup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// TestRestoreUserHierarchyRefuses checks a hierarchy restore refuses a file it can't restore from, and --create for the
// structure, before any Connect call (https://github.com/sethkor/connect-backup/issues/110)
func TestRestoreUserHierarchyRefuses(t *testing.T) {
	const group = `{"Id":"` + testGroupID + `","Name":"example-group","LevelId":"1"}`
	const structure = `{"LevelOne":{"Id":"` + testLevelID + `","Name":"example-level"}}`
	tests := []struct {
		name, body string
		element    ConnectElement
		newName    string
		want       string
	}{
		{"a group file as the structure", group, UserHierarchyStructure, "", "no hierarchy levels"},
		{"a structure with no levels", `{}`, UserHierarchyStructure, "", "no hierarchy levels"},
		{"a structure with a gap", `{"LevelOne":{"Name":"a"},"LevelThree":{"Name":"c"}}`, UserHierarchyStructure, "",
			"has level 3 but not level 2"},
		{"a level with no name", `{"LevelOne":{"Id":"x"}}`, UserHierarchyStructure, "", "level 1 has no Name"},
		{"--create for the structure", structure, UserHierarchyStructure, "example-copy", "--create doesn't apply"},
		{"the structure file as a group", structure, UserHierarchyGroups, "", "no Id, Name and LevelId"},
		{"a flow file as a group", `{"Id":"` + testFlowID + `","Name":"example-flow","Content":"{}"}`,
			UserHierarchyGroups, "", "no Id, Name and LevelId"},
		{"a group with no path, with --create", group, UserHierarchyGroups, "example-copy",
			"doesn't hold the group"},
		{"a group whose parent is missing from the path, with --create",
			`{"Id":"g","Name":"n","LevelId":"2","HierarchyPath":{"LevelTwo":{"Id":"g"}}}`, UserHierarchyGroups, "example-copy",
			"no parent group at level 1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := &fakeConnect{}
			cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: writeSource(t, tt.body),
				Element: tt.element, NewName: tt.newName, ConnectSvc: fake}
			err := cr.Restore(context.Background())
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Restore() = %v, want an error containing %q", err, tt.want)
			}
			if len(fake.calls) != 0 {
				t.Errorf("calls = %v, want none", fake.calls)
			}
		})
	}
}

// TestRestoreUserHierarchyGroupTopLevel checks --create makes a top-level group with no parent
func TestRestoreUserHierarchyGroupTopLevel(t *testing.T) {
	fake := &fakeConnect{}
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Element: UserHierarchyGroups,
		NewName: "example-copy", ConnectSvc: fake, Source: writeSource(t, `{"Id":"`+testGroupID+
			`","Name":"example-group","LevelId":"1","HierarchyPath":{"LevelOne":{"Id":"`+testGroupID+`"}}}`)}
	if err := cr.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(fake.calls) != 1 {
		t.Fatalf("calls = %v, want one CreateUserHierarchyGroup", fake.calls)
	}
	in, ok := fake.calls[0].(*connect.CreateUserHierarchyGroupInput)
	if !ok || in.ParentGroupId != nil || aws.ToString(in.Name) != "example-copy" {
		t.Errorf("call %#v, want CreateUserHierarchyGroup of example-copy with no parent", fake.calls[0])
	}
}

// TestRestoreUserHierarchyErrors checks a failed Connect call is returned, wrapped
func TestRestoreUserHierarchyErrors(t *testing.T) {
	group := `{"Id":"` + testGroupID + `","Name":"example-group","LevelId":"1","HierarchyPath":{"LevelOne":{"Id":"` + testGroupID + `"}}}`
	tests := []struct {
		method, body string
		element      ConnectElement
		newName      string
	}{
		{"UpdateUserHierarchyStructure", `{"LevelOne":{"Name":"a"}}`, UserHierarchyStructure, ""},
		{"UpdateUserHierarchyGroupName", group, UserHierarchyGroups, ""},
		{"CreateUserHierarchyGroup", group, UserHierarchyGroups, "example-copy"},
	}
	for _, tt := range tests {
		cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: writeSource(t, tt.body),
			Element: tt.element, NewName: tt.newName, ConnectSvc: failing(tt.method, errBoom)}
		if err := cr.Restore(context.Background()); !errors.Is(err, errBoom) {
			t.Errorf("%s failing: Restore() = %v, want it to wrap %v", tt.method, err, errBoom)
		}
	}
}

// TestRestoreUserHierarchyStructureLevels checks every backed-up level is sent, by name, in order
func TestRestoreUserHierarchyStructureLevels(t *testing.T) {
	fake := &fakeConnect{}
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Element: UserHierarchyStructure,
		ConnectSvc: fake, Source: writeSource(t, `{"LevelOne":{"Id":"1","Name":"a"},"LevelTwo":{"Name":"b"},`+
			`"LevelThree":{"Name":"c"},"LevelFour":{"Name":"d"},"LevelFive":{"Name":"e"}}`)}
	if err := cr.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(fake.calls) != 1 {
		t.Fatalf("calls = %v, want one UpdateUserHierarchyStructure", fake.calls)
	}
	in, ok := fake.calls[0].(*connect.UpdateUserHierarchyStructureInput)
	if !ok {
		t.Fatalf("calls = %v", fake.calls)
	}
	h := in.HierarchyStructure
	var got []string
	for _, l := range []*types.HierarchyLevelUpdate{h.LevelOne, h.LevelTwo, h.LevelThree, h.LevelFour, h.LevelFive} {
		got = append(got, aws.ToString(l.Name))
	}
	if strings.Join(got, ",") != "a,b,c,d,e" {
		t.Errorf("levels %q, want a to e", got)
	}
}

// noHierarchy is an instance whose DescribeUserHierarchyStructure gives structure
type noHierarchy struct {
	*fakeConnect
	structure *types.HierarchyStructure
}

func (f noHierarchy) DescribeUserHierarchyStructure(context.Context, *connect.DescribeUserHierarchyStructureInput, ...func(*connect.Options)) (*connect.DescribeUserHierarchyStructureOutput, error) {
	return &connect.DescribeUserHierarchyStructureOutput{HierarchyStructure: f.structure}, nil
}

// TestBackupNoHierarchy checks an instance with no agent hierarchy backs up, replacing the levels of an earlier backup,
// whether Connect gives a structure with no levels, as it does, or none, and that restore --all passes over the
// structure and restores the rest (https://github.com/sethkor/connect-backup/issues/267)
func TestBackupNoHierarchy(t *testing.T) {
	for name, structure := range map[string]*types.HierarchyStructure{"no levels": {}, "no structure": nil} {
		t.Run(name, func(t *testing.T) {
			root := goldenEdited(t, nil)
			cb := ConnectBackup{Svc: noHierarchy{&fakeConnect{}, structure}, TheWriter: &FileWriter{BasePath: filepath.Dir(root)},
				ConnectInstance: types.Instance{Id: aws.String(filepath.Base(root))}, tally: newTally()}
			if err := cb.prepare(filepath.Base(root)); err != nil {
				t.Fatal(err)
			}
			if err := cb.backupUserHierarchyStructure(context.Background()); err != nil {
				t.Fatal(err)
			}
			b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(hierarchyStructureFile)))
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(b), "example-level") {
				t.Errorf("the backup still has the last one's level: %s", b)
			}

			target := targetFrom(t, notRestorable...)
			target.objects[HoursOfOperation] = targetChildHours()
			cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: root,
				ConnectSvc: target, CreateMissing: true}
			// The golden backup's group is now one an earlier backup left
			if err := cr.RestoreBackup(context.Background()); err == nil || !strings.Contains(err.Error(), "from an earlier backup") {
				t.Errorf("with a group left: RestoreBackup() = %v, want it refused", err)
			}
			// Nor is the advice to make the group, which would then be refused
			cr.CreateMissing = false
			if err := cr.RestoreBackup(context.Background()); err == nil || !strings.Contains(err.Error(), "from an earlier backup") {
				t.Errorf("with a group left, without CreateMissing: RestoreBackup() = %v, want the files refused", err)
			}
			cr.CreateMissing = true
			if len(target.writes) != 0 {
				t.Errorf("with a group left: %d writes before it was refused", len(target.writes))
			}
			if err := os.RemoveAll(filepath.Join(root, string(UserHierarchyGroups))); err != nil {
				t.Fatal(err)
			}
			editManifest(t, root, func(m *manifest) { m.Types[UserHierarchyGroups].Objects = nil })
			if err := cr.RestoreBackup(context.Background()); err != nil {
				t.Fatalf("RestoreBackup() = %v, want the structure passed over", err)
			}
			if len(target.writes) == 0 {
				t.Error("nothing was restored")
			}
			for _, w := range target.writes {
				if in, ok := w.(*connect.UpdateUserHierarchyStructureInput); ok {
					t.Errorf("the hierarchy was changed: %+v", in.HierarchyStructure)
				}
			}
		})
	}
}

// TestBackupHierarchyGroupsOfOneName backs up two groups of one name under different parents: each gets a file, the one
// with the lower ID the name's own, whatever the order they're listed in, and restore reads both, by their paths. A
// second file of a group, left from when its name was shared, is passed over.
func TestBackupHierarchyGroupsOfOneName(t *testing.T) {
	groups := []objectRef{{id: "d", own: "Team"}, {id: "a", own: "Sales"}, {id: "b", own: "Team"}, {id: "c", own: "Support"}}
	base := t.TempDir()
	w := &FileWriter{BasePath: base}
	if err := w.init(testInstanceID); err != nil {
		t.Fatal(err)
	}
	cb := ConnectBackup{TheWriter: w, ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
		Svc: &fakeTarget{objects: map[ConnectElement][]objectRef{UserHierarchyGroups: groups},
			parents: map[string]string{"b": "a", "d": "c"}}}
	if err := cb.backupUserHierarchyGroups(context.Background()); err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(base, testInstanceID, string(UserHierarchyGroups))
	want := []string{"Sales.json", "Support.json", "Team.json", "Team~d.json"}
	if got := listFiles(t, folder); !slices.Equal(got, want) {
		t.Fatalf("files %q, want %q", got, want)
	}

	old, err := os.ReadFile(filepath.Join(folder, "Team.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "Team~b.json"), old, 0o600); err != nil {
		t.Fatal(err)
	}
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: filepath.Join(base, testInstanceID), all: true,
		ConnectSvc: &fakeTarget{}}
	x, err := cr.mapper(nil).sourceIndex(context.Background(), UserHierarchyGroups)
	if err != nil {
		t.Fatal(err)
	}
	if len(x.list) != len(groups) {
		t.Errorf("%d groups read, want %d", len(x.list), len(groups))
	}
	for id, path := range map[string]string{"b": "Sales / Team", "d": "Support / Team"} {
		if got := shownName(x.byID[id].name); got != path {
			t.Errorf("group %s read as %q, want %q", id, got, path)
		}
	}
	if f := filepath.Base(x.byID["b"].source); f != "Team.json" {
		t.Errorf("group b read from %s, want the file named for its name alone", f)
	}
}

// TestHierarchyGroupFiles names the files of groups that share a name, or whose name is what another's file would be
func TestHierarchyGroupFiles(t *testing.T) {
	group := func(id, name string) types.HierarchyGroup {
		return types.HierarchyGroup{Id: aws.String(id), Name: aws.String(name)}
	}
	listed := map[string]string{"a": "Team", "b": "Team", "c": "Team~b", "d": "Other"}
	for _, tt := range []struct {
		name   string
		groups []types.HierarchyGroup
		want   []string
	}{
		{"all", []types.HierarchyGroup{group("b", "Team"), group("a", "Team"), group("c", "Team~b"), group("d", "Other")},
			[]string{"Team~b~b", "Team", "Team~b", "Other"}},
		// a, which has Team.json, couldn't be described: b doesn't take its file
		{"not all described", []types.HierarchyGroup{group("b", "Team")}, []string{"Team~b~b"}},
	} {
		var got []string
		for _, f := range hierarchyGroupFiles(tt.groups, listed) {
			prefix, err := buildPrefix("/", f)
			if err != nil {
				t.Fatal(err)
			}
			got = append(got, strings.TrimSuffix(strings.TrimPrefix(prefix, string(UserHierarchyGroups)+"/"), jsonExtn))
		}
		if !slices.Equal(got, tt.want) {
			t.Errorf("%s: files %q, want %q", tt.name, got, tt.want)
		}
	}
}

// groupFile is a second-level group's backup file: its name, its parent's name, and the group's own name, ID and when it
// was last changed, 0 for a file that doesn't say
type groupFile struct {
	file, parent, own, id string
	modified              int
}

// groupFolder is a backup's folder holding files
func groupFolder(t *testing.T, files ...groupFile) string {
	t.Helper()
	root := t.TempDir()
	folder := filepath.Join(root, string(UserHierarchyGroups))
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		writeGroupFile(t, root, pathFile{f.file, f.modified, []string{"p=" + f.parent, f.id + "=" + f.own}})
	}
	return root
}

// pathFile is the backup file of a group at any level: its name, when the group was last changed, 0 for a file that
// doesn't say, and the group's path from the top, each group on it "<ID>=<name>", itself last
type pathFile struct {
	file     string
	modified int
	path     []string
}

// writeGroupFile writes f to the groups' folder of the backup at root
func writeGroupFile(t *testing.T, root string, f pathFile) {
	t.Helper()
	var levels []string
	var id, name string
	for i, g := range f.path {
		id, name, _ = strings.Cut(g, "=")
		levels = append(levels, fmt.Sprintf(`"Level%s":{"Id":%q,"Name":%q}`,
			[]string{"One", "Two", "Three", "Four", "Five"}[i], id, name))
	}
	modified := ""
	if f.modified != 0 {
		modified = fmt.Sprintf(`"LastModifiedTime":%d,`, f.modified)
	}
	body := fmt.Sprintf(`{"HierarchyPath":{%s},"Id":%q,%s"LevelId":"%d","Name":%q}`, strings.Join(levels, ","), id,
		modified, len(f.path), name)
	if err := os.WriteFile(filepath.Join(root, string(UserHierarchyGroups), f.file+jsonExtn), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestSourceIndexStaleGroupFiles reads folders holding files an earlier backup left, each into the instance it came
// from, which has the groups of IDs there
func TestSourceIndexStaleGroupFiles(t *testing.T) {
	for _, tt := range []struct {
		name  string
		files []groupFile
		there []string
		want  []string // the groups restored
		byID  map[string]string
	}{
		{"parent renamed", []groupFile{{"Team", "Renamed", "Team", "a", 1000}, {"Team~a", "Sales", "Team", "a", 1000}}, nil,
			[]string{"a Renamed / Team"}, nil},
		{"parent renamed, the current file the other", []groupFile{{"Team", "Sales", "Team", "a", 1000},
			{"Team~a", "Renamed", "Team", "a", 2000}}, nil, []string{"a Renamed / Team"}, nil},
		{"renamed", []groupFile{{"Alpha", "Support", "Alpha", "b", 2000}, {"Team~b", "Support", "Team", "b", 1000}}, nil,
			[]string{"b Support / Alpha"}, map[string]string{"b": "Support / Alpha"}},
		{"renamed, and another made at its path", []groupFile{{"Alpha", "Support", "Alpha", "b", 2000},
			{"Team~b", "Support", "Team", "b", 1000}, {"Team~e", "Support", "Team", "e", 3000}}, nil,
			[]string{"b Support / Alpha", "e Support / Team"}, map[string]string{"b": "Support / Alpha"}},
		{"deleted, and another made at its path", []groupFile{{"Team~b", "Support", "Team", "b", 3000},
			{"Team~c", "Support", "Team", "c", 2000}, {"Team~d", "Care", "Team", "d", 2000},
			{"Team~e", "Care", "Team", "e", 3000}}, nil, []string{"b Support / Team", "e Care / Team"},
			map[string]string{"c": "Support / Team", "d": "Care / Team"}},
		// b was deleted, then d's parent renamed to b's parent's name, which doesn't change d
		{"deleted, and an older one moved to its path", []groupFile{{"Team~b", "Support", "Team", "b", 3000},
			{"Team~d", "Support", "Team", "d", 2000}}, []string{"d"}, []string{"d Support / Team"}, nil},
		{"renamed, the old file without a time", []groupFile{{"Alpha", "Support", "Alpha", "b", 2000},
			{"Team~b", "Support", "Team", "b", 0}}, nil, []string{"b Support / Alpha"}, map[string]string{"b": "Support / Alpha"}},
		// b has e's path by one file and its own by another: it isn't taken for e
		{"renamed, no times, and another at its path", []groupFile{{"Alpha", "Support", "Alpha", "b", 0},
			{"Team~b", "Support", "Team", "b", 0}, {"Team~e", "Support", "Team", "e", 3000}}, []string{"e"},
			[]string{"b Support / Alpha", "e Support / Team"}, map[string]string{"b": "Support / Alpha"}},
		{"no times", []groupFile{{"Team~b", "Support", "Team", "b", 0}, {"Team~d", "Support", "Team", "d", 0}}, nil,
			[]string{"b Support / Team", "d Support / Team"}, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			target := &fakeTarget{objects: map[ConnectElement][]objectRef{}}
			for _, id := range tt.there {
				target.objects[UserHierarchyGroups] = append(target.objects[UserHierarchyGroups], objectRef{id: id, own: "Team"})
			}
			cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: groupFolder(t, tt.files...), all: true,
				ConnectSvc: target}
			x, err := cr.mapper(nil).sourceIndex(context.Background(), UserHierarchyGroups)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			named := 0
			for _, r := range x.list {
				got = append(got, r.id+" "+shownName(r.name))
			}
			for _, refs := range x.byName {
				named += len(refs)
			}
			if !slices.Equal(got, tt.want) || named != len(tt.want) {
				t.Errorf("groups %q, %d of them by name, want %q", got, named, tt.want)
			}
			for by, ids := range x.replaced {
				for _, id := range ids {
					if slices.ContainsFunc(x.list, func(r objectRef) bool { return r.id == id }) {
						t.Errorf("group %s is kept, and replaced by %s too", id, by)
					}
				}
			}
			for id, path := range tt.byID {
				if r := x.byID[id]; shownName(r.name) != path {
					t.Errorf("group %s read as %q, want %q", id, shownName(r.name), path)
				}
			}
		})
	}
}

// TestSourceIndexGroupsOfOnePathByParent reads, for another instance, folders where groups a and b have one path under
// different parents: a, whose file says it changed later, is kept unless the parents say it was deleted
func TestSourceIndexGroupsOfOnePathByParent(t *testing.T) {
	a := pathFile{"Team~a", 3000, []string{"p1=Support", "a=Team"}}
	b := pathFile{"Team", 2000, []string{"p2=Support", "b=Team"}}
	deepA := pathFile{"Team~a", 3000, []string{"g1=Region", "p1=Support", "a=Team"}}
	deepB := pathFile{"Team", 2000, []string{"g2=Region", "p2=Support", "b=Team"}}
	const path, deepPath = "Support / Team", "Region / Support / Team"
	for _, tt := range []struct {
		name  string
		files []pathFile
		path  string
		want  string // the group kept
		other string // the group it replaces
	}{
		{"b's parent renamed to the deleted parent's name", []pathFile{a, b, {"Support~p1", 1000, []string{"p1=Support"}},
			{"Support", 4000, []string{"p2=Support"}}}, path, "b", "a"},
		{"a's parent changed last", []pathFile{a, b, {"Support~p1", 4000, []string{"p1=Support"}},
			{"Support", 1000, []string{"p2=Support"}}}, path, "a", "b"},
		{"a's parent renamed since", []pathFile{a, b, {"Support~p1", 1000, []string{"p1=Support"}},
			{"Care", 5000, []string{"p1=Care"}}, {"Support", 1000, []string{"p2=Support"}}}, path, "b", "a"},
		{"a's parent renamed since, b's without a file", []pathFile{a, b, {"Care", 5000, []string{"p1=Care"}}}, path, "b", "a"},
		{"both parents renamed since", []pathFile{a, b, {"Care", 4000, []string{"p1=Care"}},
			{"Sales", 5000, []string{"p2=Sales"}}}, path, "a", "b"},
		// p1's Support.json was written over by p2's, once p2 had its name
		{"a's parent without a file", []pathFile{a, b, {"Support", 4000, []string{"p2=Support"}}}, path, "b", "a"},
		{"no parent files", []pathFile{a, b}, path, "a", "b"},
		{"parents without times", []pathFile{a, b, {"Support~p1", 0, []string{"p1=Support"}},
			{"Support", 0, []string{"p2=Support"}}}, path, "a", "b"},
		// p1 changed after p2, but g2 was renamed to g1's name after g1 was deleted
		{"b's grandparent renamed", []pathFile{deepA, deepB, {"Support~p1", 3500, []string{"g1=Region", "p1=Support"}},
			{"Support", 2500, []string{"g2=Region", "p2=Support"}}, {"Region~g1", 1000, []string{"g1=Region"}},
			{"Region", 4000, []string{"g2=Region"}}}, deepPath, "b", "a"},
		{"parents under one group", []pathFile{
			{"Team~a", 3000, []string{"g=Region", "p1=Support", "a=Team"}},
			{"Team", 2000, []string{"g=Region", "p2=Support", "b=Team"}},
			{"Support~p1", 1000, []string{"g=Region", "p1=Support"}}, {"Support", 4000, []string{"g=Region", "p2=Support"}},
			{"Region", 1000, []string{"g=Region"}}}, deepPath, "b", "a"},
		{"parents naming each other", []pathFile{a, b, {"Support~p1", 1000, []string{"p2=Support", "p1=Support"}},
			{"Support", 4000, []string{"p1=Support", "p2=Support"}}}, path, "a", "b"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := groupFolder(t)
			for _, f := range tt.files {
				writeGroupFile(t, root, f)
			}
			cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), Source: root, all: true, ConnectSvc: &fakeTarget{}}
			m := cr.mapper(aws.String(testInstanceArn))
			if m.sameInstance() {
				t.Fatal("the restore is into the same instance, want another")
			}
			x, err := m.sourceIndex(context.Background(), UserHierarchyGroups)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, r := range x.byName[strings.ReplaceAll(tt.path, " / ", groupPathSep)] {
				got = append(got, r.id)
			}
			if !slices.Equal(got, []string{tt.want}) {
				t.Errorf("groups at %q: %q, want only %s", tt.path, got, tt.want)
			}
			if !slices.Contains(x.replaced[tt.want], tt.other) {
				t.Errorf("%s replaces %q, want %s", tt.want, x.replaced[tt.want], tt.other)
			}
		})
	}
}

// TestRestoreGroupsReplacedByPath restores, into the instance the backup came from, a group whose path a deleted one had:
// what names the deleted one is given the group that has its path, whether that's still there or made again
func TestRestoreGroupsReplacedByPath(t *testing.T) {
	const made = "22222222-2222-2222-2222-000000000001"
	for _, tt := range []struct {
		name  string
		there []objectRef
		want  string
	}{
		{"still there", []objectRef{{id: "p", own: "Support"}, {id: "b", own: "Team"}}, "b"},
		{"made again", []objectRef{{id: "p", own: "Support"}}, made},
	} {
		t.Run(tt.name, func(t *testing.T) {
			target := &fakeTarget{objects: map[ConnectElement][]objectRef{UserHierarchyGroups: tt.there},
				parents: map[string]string{"b": "p"}}
			cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), all: true, ConnectSvc: target,
				Source: groupFolder(t, groupFile{"Team", "Support", "Team", "b", 3000}, groupFile{"Team~c", "Support", "Team", "c", 2000})}
			ctx, m := context.Background(), cr.mapper(nil)
			if err := cr.backupStep(ctx, m, backupStep{element: UserHierarchyGroups, create: true, restore: true}); err != nil {
				t.Fatal(err)
			}
			for _, id := range []string{"b", "c"} {
				got, err := m.refID(ctx, UserHierarchyGroups, aws.String(id), "")
				if err != nil || aws.ToString(got) != tt.want {
					t.Errorf("group %s mapped to %s, %v, want %s", id, aws.ToString(got), err, tt.want)
				}
			}
			for _, w := range target.writes {
				if in, ok := w.(*connect.UpdateUserHierarchyGroupNameInput); ok && aws.ToString(in.HierarchyGroupId) != tt.want {
					t.Errorf("group %s renamed, want only %s", aws.ToString(in.HierarchyGroupId), tt.want)
				}
			}
		})
	}
}

// TestCreateMissingRefusesGroupsOfOnePath refuses, before anything is made, two groups of one path that nothing chooses
// between
func TestCreateMissingRefusesGroupsOfOnePath(t *testing.T) {
	for _, tt := range []struct {
		name     string
		modified int // the second's
		want     error
	}{
		{"no times", 0, ErrUnmapped},
		{"one time", 1000, ErrUnmapped},
		{"changed later", 2000, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), all: true, CreateMissing: true, ConnectSvc: &fakeTarget{},
				Source: groupFolder(t, groupFile{"Team", "Support", "Team", "b", 1000},
					groupFile{"Team~d", "Support", "Team", "d", tt.modified})}
			if err := cr.checkMissing(context.Background(), cr.mapper(nil)); !errors.Is(err, tt.want) {
				t.Errorf("checkMissing() = %v, want %v", err, tt.want)
			}
		})
	}
}

// secondPageFails lists a fakeTarget's groups, then fails on the next page
type secondPageFails struct{ *fakeTarget }

func (f secondPageFails) ListUserHierarchyGroups(ctx context.Context, in *connect.ListUserHierarchyGroupsInput, opts ...func(*connect.Options)) (*connect.ListUserHierarchyGroupsOutput, error) {
	if in.NextToken != nil {
		return nil, errors.New("throttled")
	}
	out, err := f.fakeTarget.ListUserHierarchyGroups(ctx, in, opts...)
	if err == nil {
		out.NextToken = aws.String("next")
	}
	return out, err
}

// TestBackupHierarchyGroupsPartlyListed writes no group when not all could be listed: the one listed may not be the one
// Team.json is for
func TestBackupHierarchyGroupsPartlyListed(t *testing.T) {
	base := t.TempDir()
	w := &FileWriter{BasePath: base}
	if err := w.init(testInstanceID); err != nil {
		t.Fatal(err)
	}
	cb := ConnectBackup{TheWriter: w, ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
		Svc: secondPageFails{&fakeTarget{objects: map[ConnectElement][]objectRef{UserHierarchyGroups: {{id: "b", own: "Team"}}}}}}
	if err := cb.backupUserHierarchyGroups(context.Background()); err == nil || !strings.Contains(err.Error(), "throttled") {
		t.Errorf("backupUserHierarchyGroups() = %v, want the list's error", err)
	}
	if got := listFiles(t, base); len(got) != 0 {
		t.Errorf("files %q, want none", got)
	}
}
