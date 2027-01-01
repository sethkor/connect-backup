package connect_backup

// How a restore names what it writes to and what it refers to (https://github.com/sethkor/connect-backup/issues/128).
// In the instance the backup came from, an object is named by its backed-up ID, as it always was, unless this restore
// made it again. In another instance (or account, or Region), it's the object of the same name there: the backed-up
// object's name comes from the backup, the target's objects from the target's own lists. A name with no match, or with
// more than one, refuses the restore before it changes anything.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/arn"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// ErrUnmapped is returned, wrapped, when a backed-up object has no single match in the instance restored into
var ErrUnmapped = errors.New("no single match in the instance restored into")

// objectRef is one object, backed up or in the target: its ID, ARN and the name it's matched by (for a hierarchy
// group, its path of names from the top, groupPathSep between them; for a phone number or email address, the number or
// address). own is the object's own name (a group's last name), source the backup file it was read from. modified is
// when a backed-up group was last changed, zero when its file doesn't say, and parent its parent group's ID, "" for a
// top-level group or when its file doesn't say. system is set for a backed-up object that
// restore leaves as it is: a security profile AWS manages, or an agent status that isn't a custom one. saved is set for
// a flow of the target that's only saved, not published.
type objectRef struct {
	id, arn, name, own, source, parent string
	modified                           time.Time
	system, saved                      bool
	// changed is when the object says it was last changed, and written when its file was, zero when not known: which of
	// an object's files is the newest (newer)
	changed, written time.Time
}

// objectIndex is a set of objects of one type, by ID and by name
type objectIndex struct {
	byID   map[string]objectRef
	byName map[string][]objectRef
	list   []objectRef // in the order added
	// replaced is, for a backed-up hierarchy group, the IDs of the deleted ones whose path it has (groupIndex)
	replaced map[string][]string
}

func newObjectIndex() *objectIndex {
	return &objectIndex{byID: map[string]objectRef{}, byName: map[string][]objectRef{}}
}

func (x *objectIndex) add(r objectRef) {
	x.byID[r.id] = r
	x.byName[r.name] = append(x.byName[r.name], r)
	x.list = append(x.list, r)
}

// groupIndex indexes refs, the backed-up hierarchy groups, one for each file, leaving out files that are out of date: a
// folder backed up into again keeps a renamed or deleted group's (hierarchyGroupFiles).
//   - Files of one group: the one that says it changed last is kept (newestGroups).
//   - Groups with one path: Connect allows one at a time, so the others were deleted. In the instance the backup came
//     from, the one still there is kept, else the one whose parent has the path's parent now (withCurrentParent), else
//     the one that changed last. The others are kept by ID only, and in replaced, so what names one is given the group
//     of its path.
//
// Groups with one path that this doesn't settle are all kept, and refused as ambiguous where a restore has to choose.
func (m *mapper) groupIndex(ctx context.Context, refs []objectRef) (*objectIndex, error) {
	files := map[string][]objectRef{}
	for _, r := range refs {
		files[r.id] = append(files[r.id], r)
	}
	var groups []objectRef
	paths, newest := map[string][]objectRef{}, map[string][]objectRef{}
	for _, r := range refs {
		if _, ok := newest[r.id]; ok {
			continue // another file of a group already read
		}
		newest[r.id] = newestGroups(files[r.id])
		for _, g := range newest[r.id] {
			groups = append(groups, g)
			paths[g.name] = append(paths[g.name], g)
		}
	}

	x := newObjectIndex()
	x.replaced = map[string][]string{}
	type replacedRef struct {
		objectRef
		by string
	}
	var dropped []replacedRef
	for _, g := range groups {
		same := paths[g.name]
		if len(same) > 1 {
			current, err := m.currentGroup(ctx, same, newest)
			if err != nil {
				return nil, err
			}
			if current != "" && current != g.id {
				dropped = append(dropped, replacedRef{g, current})
				continue
			}
		}
		x.add(g)
	}
	for _, g := range dropped {
		if _, ok := x.byID[g.id]; !ok { // else another file of the group is kept, under another name
			x.byID[g.id] = g.objectRef
			x.replaced[g.by] = append(x.replaced[g.by], g.id)
		}
	}
	return x, nil
}

// newestGroups is those of files, all of one group, that say they changed last, one that doesn't say when taken to be
// older than any that does: one file, unless files of different names have the same time or none has a time. Of files
// with one name, that's the one named for the name alone.
func newestGroups(files []objectRef) []objectRef {
	latest := files
	if timed := slices.DeleteFunc(slices.Clone(files), func(r objectRef) bool { return r.modified.IsZero() }); len(timed) > 0 {
		latest = latestGroups(timed)
	}
	var out []objectRef
	for _, r := range latest {
		i := slices.IndexFunc(out, func(o objectRef) bool { return o.own == r.own })
		if i < 0 {
			out = append(out, r)
		} else if path.Base(filepath.ToSlash(r.source)) == safeFileName(r.own) {
			out[i] = r
		}
	}
	return out
}

// latestGroups is those of groups that changed last, or all of them when one doesn't say when it changed
func latestGroups(groups []objectRef) []objectRef {
	var latest []objectRef
	for _, r := range groups {
		if r.modified.IsZero() {
			return groups
		}
		if len(latest) > 0 && r.modified.Before(latest[0].modified) {
			continue
		}
		if len(latest) > 0 && r.modified.After(latest[0].modified) {
			latest = nil
		}
		latest = append(latest, r)
	}
	return latest
}

// withCurrentParent is those of groups, which have one path, that can have it now, going by their parents: a group whose
// parent is renamed gets another path, but its own LastModifiedTime stays as it was. newest is each group's newest files
// (newestGroups), by ID. Where parents' files say they have the path, only their groups are kept: a parent with no file
// was most likely deleted, and its file written over by the one that took its name. Of several such parents, Connect
// allowing one at a time, the current one is chosen the same way, then by the time it changed. Where none says so,
// only a group whose parent has another path now is left out, unless that's all of them. A parent's path is shorter
// than its group's, so this ends whatever the files say.
func withCurrentParent(groups []objectRef, newest map[string][]objectRef) []objectRef {
	if !slices.ContainsFunc(groups, func(g objectRef) bool { return g.parent != groups[0].parent }) {
		return groups
	}
	i := strings.LastIndex(groups[0].name, groupPathSep)
	if i < 0 {
		return groups
	}
	parentName := groups[0].name[:i]
	var parents, left, unknown []objectRef
	for _, g := range groups {
		files := newest[g.parent]
		if len(files) == 0 {
			unknown = append(unknown, g)
			continue
		}
		if f := slices.IndexFunc(files, func(p objectRef) bool { return p.name == parentName }); f >= 0 {
			left = append(left, g)
			parents = append(parents, files[f])
		}
	}
	if len(left) == 0 {
		if len(unknown) > 0 {
			return unknown
		}
		return groups
	}
	parents = latestGroups(withCurrentParent(parents, newest))
	return slices.DeleteFunc(left, func(g objectRef) bool {
		return !slices.ContainsFunc(parents, func(p objectRef) bool { return p.id == g.parent })
	})
}

// currentGroup is the ID of the one of groups, which have one path, that has it now, "" when that isn't known. newest is
// each group's newest files, by ID.
func (m *mapper) currentGroup(ctx context.Context, groups []objectRef, newest map[string][]objectRef) (string, error) {
	if m.sameInstance() {
		target, err := m.targetIndex(ctx, UserHierarchyGroups)
		if err != nil {
			return "", err
		}
		var there []objectRef
		for _, g := range groups {
			if _, ok := target.byID[g.id]; ok {
				there = append(there, g)
			}
		}
		if len(there) > 0 {
			return onlyID(there), nil
		}
	}
	return onlyID(latestGroups(withCurrentParent(groups, newest))), nil
}

// onlyID is the ID groups share, "" when they don't share one
func onlyID(groups []objectRef) string {
	for _, g := range groups {
		if g.id != groups[0].id {
			return ""
		}
	}
	return groups[0].id
}

// replace maps the backed-up groups whose path r now has (objectIndex.replaced) to the target's group for r, once r is
// found or made there
func (m *mapper) replace(element ConnectElement, x *objectIndex, r objectRef) {
	for _, old := range x.replaced[r.id] {
		id, ok := m.created[element][r.id]
		if !ok {
			id = r.id // still there, under its own ID
		}
		if m.created[element] == nil {
			m.created[element] = map[string]string{}
		}
		m.created[element][old] = id
		m.logf("%s %s: backup %s → target %s, which has its path now", elementLabel(element), refName(element, r.name, old),
			old, id)
	}
}

// groupPathSep separates the names in a hierarchy group's path: a character no name holds, so a group named "A / B"
// isn't taken for "B" under "A". Messages show it as " / " (shownName).
const groupPathSep = "\x00"

// shownName is how messages show the name an object is matched by
func shownName(name string) string { return strings.ReplaceAll(name, groupPathSep, " / ") }

// instanceARN is an instance's ARN, split: the partition, Region and account its objects' ARNs share, and its ID
type instanceARN struct {
	partition, region, account, id string
}

// parseInstanceARN reads the instance from an instance's ARN, or any of its objects' ("instance/<id>/...")
func parseInstanceARN(s string) (instanceARN, bool) {
	a, err := arn.Parse(s)
	if err != nil || a.Service != "connect" {
		return instanceARN{}, false
	}
	parts := strings.Split(a.Resource, "/")
	if len(parts) < 2 || parts[0] != "instance" || parts[1] == "" {
		return instanceARN{}, false
	}
	return instanceARN{partition: a.Partition, region: a.Region, account: a.AccountID, id: parts[1]}, true
}

func (i instanceARN) String() string {
	return "arn:" + i.partition + ":connect:" + i.region + ":" + i.account + ":instance/" + i.id
}

// mapper maps a backup's IDs and ARNs to the instance restored into. One is made per restore (and shared by every
// object of a whole-backup restore), so each list is read once.
type mapper struct {
	svc    ConnectAPI
	out    io.Writer // where a dry run prints the mapping; nil prints nothing
	target instanceARN
	// targetKnown is set once target's partition, Region and account are read (DescribeInstance)
	targetKnown bool
	// identity is how the target manages identity, once read (targetIdentity)
	identity types.DirectoryType
	// source is the instance the backup came from, its id "" while it isn't known (a file with no ARN): then the
	// restore is taken to be into the same instance, as before
	source instanceARN
	// root is the backup's folder (or s3:// prefix), holding a folder for each type
	root    string
	targets map[ConnectElement]*objectIndex
	sources map[ConnectElement]*objectIndex
	// created maps a backed-up ID to the ID of the object this restore made from it
	created map[ConnectElement]map[string]string
	// madeFrom is the backup file each object a whole-backup restore made was made from, tags and all, by target ID: its
	// in-place pass needn't put back what's in that file again. Another file of the same object (from before it was
	// renamed, or since) is still restored.
	madeFrom map[string]string
	// woken has the IDs of the target's archived flows and modules this restore has made active, until they're archived again
	woken map[string]bool
	// madeNow holds the target IDs of the objects this restore made (made), which a whole-backup restore's in-place
	// pass needn't restore again
	madeNow map[ConnectElement]map[string]bool
	// waiting holds the backed-up quick connects a whole-backup restore puts off until the flows are published
	// (backupStep.published), by ID: true for one the target doesn't have yet, which nothing can name until it's made.
	// restored holds the files of those it has restored.
	waiting, restored map[string]bool
	// skipped names each object a whole-backup restore passed over and went on without (a prompt whose audio it
	// couldn't write, a vocabulary that differs), for its error at the end
	skipped []string
	// groupNumbers is the ARN of each of the target's phone numbers claimed to a traffic distribution group, by ID: how
	// calls name those (numberRef)
	groupNumbers map[string]*string
	lambdas      []string // the Lambda functions associated with the target, once listed
	// lex returns the Lex client to read bots' names with, and lexAliases is what has been read (lex_v2_flows.go)
	lex        func() LexRestoreAPI
	lexAliases lexAliases

	// flowVersions are the backed-up flows' and modules' versions and aliases, by flow ID, nil for one with none
	// (flow_versions_restore.go). versioned is set for a whole-backup restore, which restores them and until then
	// (versionsRestored) maps a reference to one the target lacks to the flow alone, setting deferred, and restores the
	// object that holds it again after (redo). strict refuses such a reference instead, and republish allows a version's
	// old content to be published for a moment on a flow the restore didn't make.
	flowVersions                                           map[string]*flowVersions
	versioned, versionsRestored, restoringVersions, strict bool
	deferred, republish                                    bool
	redo                                                   []redo
	// restoreAgain restores a file again in a whole-backup restore
	restoreAgain func(ctx context.Context, r redo) error
	// published is the content this restore has put on each target flow and module, by ID
	published map[string]versionContent

	all    bool // a whole-backup restore
	listed bool
	read   func(ctx context.Context, source string) ([]byte, error)
	files  func(ctx context.Context, folder string) ([]folderFile, error)

	// manifest is the backup's, nil when it has none or it isn't to be used (manifest_restore.go). older is the files
	// passed over for each type, and unwritten the IDs of the objects the last backup saw that no file has.
	manifest         *manifest
	manifestRead     bool
	older            map[ConnectElement][]folderFile
	unwritten        map[ConnectElement][]string
	readManifestOnce func(ctx context.Context) error
}

// mapper returns cr's mapper, made on first use. sourceARN, any ARN of the backed-up object, names the instance the
// backup came from when that isn't known yet.
func (cr *ConnectRestore) mapper(sourceARN *string) *mapper {
	if cr.m == nil {
		cr.m = &mapper{
			svc:          cr.connectAPI(),
			target:       instanceARN{id: aws.ToString(cr.ConnectInstanceId)},
			root:         cr.backupRoot(),
			targets:      map[ConnectElement]*objectIndex{},
			sources:      map[ConnectElement]*objectIndex{},
			created:      map[ConnectElement]map[string]string{},
			groupNumbers: map[string]*string{},
			waiting:      map[string]bool{}, restored: map[string]bool{},
			lex:   cr.lexRestoreAPI,
			read:  cr.readSource,
			files: cr.listBackup,
			older: map[ConnectElement][]folderFile{}, unwritten: map[ConnectElement][]string{},
			all: cr.all,
		}
		cr.m.readManifestOnce = func(ctx context.Context) error { return cr.readManifest(ctx, cr.m) }
		if cr.DryRun {
			cr.m.out = cr.output()
		}
		// --instance may be the instance's ARN: compare and map by its ID
		if i, ok := parseInstanceARN(aws.ToString(cr.ConnectInstanceId)); ok {
			cr.m.target, cr.m.targetKnown = i, true
		}
	}
	if cr.m.source.id == "" && sourceARN != nil {
		if i, ok := parseInstanceARN(*sourceARN); ok {
			cr.m.source = i
		}
	}
	return cr.m
}

// sameInstance reports whether the restore is into the instance the backup came from (or that isn't known)
func (m *mapper) sameInstance() bool {
	return m.source.id == "" || m.source.id == m.target.id
}

func (m *mapper) logf(format string, args ...any) {
	if m.out != nil {
		_, _ = fmt.Fprintf(m.out, format+"\n", args...)
	}
}

// say reports something a restore didn't do: where a dry run prints, otherwise to the log. A whole-backup restore's
// silent check pass, a dry run that prints nowhere, says nothing, so it's said once.
func (m *mapper) say(format string, args ...any) {
	if m.out != nil {
		m.logf(format, args...)
	} else {
		log.Printf(format, args...)
	}
}

// made records that this restore made the target object id from the backed-up object r
func (m *mapper) made(element ConnectElement, r objectRef, id *string) {
	if id == nil {
		return
	}
	if m.created[element] == nil {
		m.created[element] = map[string]string{}
	}
	m.created[element][r.id] = *id
	if m.madeNow == nil {
		m.madeNow = map[ConnectElement]map[string]bool{}
	}
	if m.madeNow[element] == nil {
		m.madeNow[element] = map[string]bool{}
	}
	m.madeNow[element][*id] = true
	if x := m.targets[element]; x != nil {
		x.add(objectRef{id: *id, name: r.name, own: r.own})
	}
	m.logf("%s %s: backup %s → made as %s", elementLabel(element), refName(element, r.name, r.id), r.id, *id)
}

// isMadeFrom reports whether this whole-backup restore made the target object id from the backup file source
func (m *mapper) isMadeFrom(id *string, source string) bool {
	from, ok := m.madeFrom[aws.ToString(id)]
	return ok && from == source
}

// refID is the target's ID for a backed-up reference srcID to an object of element. name is the backed-up object's
// name where the backup holds it beside the ID ("" to look it up in the backup's files). nil stays nil.
func (m *mapper) refID(ctx context.Context, element ConnectElement, srcID *string, name string) (*string, error) {
	if srcID == nil || *srcID == "" {
		return srcID, nil
	}
	if element == Flows || element == FlowModules {
		// A flow's version or alias: "<flow ID>:<number, alias ID or $LATEST>"
		if flow, q, ok := strings.Cut(*srcID, ":"); ok {
			id, err := m.refID(ctx, element, &flow, name)
			if err != nil {
				return nil, err
			}
			if q, err = m.qualifier(ctx, element, flow, *id, q); err != nil || q == "" {
				return id, err
			}
			return aws.String(*id + ":" + q), nil
		}
	}
	if id, ok := m.created[element][*srcID]; ok {
		return aws.String(id), nil
	}
	if element == QuickConnects && m.waiting[*srcID] {
		return nil, fmt.Errorf("%w: quick connect %s isn't in instance %s, and can be made only once the flow it names is "+
			"published, after what names it here", ErrUnmapped, *srcID, m.target.id)
	}
	if m.sameInstance() {
		return srcID, nil
	}
	if name == "" {
		r, err := m.sourceRef(ctx, element, *srcID)
		if err != nil {
			return nil, err
		}
		name = r.name
	}
	r, ok, err := m.targetByName(ctx, element, name)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("%w: no %s %s in instance %s", ErrUnmapped, elementLabel(element),
			refName(element, name, *srcID), m.target.id)
	}
	if r.id != *srcID {
		m.logf("%s %s: backup %s → target %s", elementLabel(element), refName(element, name, *srcID), *srcID, r.id)
	}
	return aws.String(r.id), nil
}

// refIDs maps each of srcIDs with refID, looking each name up in the backup
func (m *mapper) refIDs(ctx context.Context, element ConnectElement, srcIDs []string) ([]string, error) {
	if srcIDs == nil {
		return nil, nil
	}
	out := make([]string, 0, len(srcIDs))
	var errs []error
	for _, id := range srcIDs {
		mapped, err := m.refID(ctx, element, aws.String(id), "")
		if err != nil {
			errs = append(errs, err)
			continue
		}
		out = append(out, *mapped)
	}
	return out, errors.Join(errs...)
}

// objectID is the ID a restore in place writes to for the backed-up object srcID, named name: refID, with the name
// the restore already has. In another instance, a missing one says how to make it.
func (m *mapper) objectID(ctx context.Context, element ConnectElement, srcID *string, name string) (*string, error) {
	id, err := m.refID(ctx, element, srcID, name)
	if errors.Is(err, ErrUnmapped) {
		// A hierarchy group is matched by its path, but made under its own name
		own := name
		if i := strings.LastIndex(name, groupPathSep); i >= 0 {
			own = name[i+len(groupPathSep):]
		}
		return nil, fmt.Errorf("%w: restore it with --create %q, or the whole backup with --all --create-missing",
			err, own)
	}
	return id, err
}

// find reports whether the target holds the backed-up object r: by ID in the instance the backup came from (or one
// this restore made from it), else by name, among those that aren't another backed-up object's (claimed): two evaluation
// forms may share a title, and one mustn't be restored over the other
func (m *mapper) find(ctx context.Context, element ConnectElement, r objectRef) (bool, error) {
	if _, ok := m.created[element][r.id]; ok {
		return true, nil
	}
	x, err := m.targetIndex(ctx, element)
	if err != nil {
		return false, err
	}
	if m.sameInstance() {
		if _, ok := x.byID[r.id]; ok {
			return true, nil
		}
	}
	free := x.byName[r.name]
	if m.all && len(free) > 0 {
		// Only a whole backup's other objects can claim one. A restore of one file reads that file alone: it may not be
		// allowed to list the backup's others.
		sources, err := m.sourceIndex(ctx, element)
		if err != nil {
			return false, err
		}
		free = nil
		for _, o := range x.byName[r.name] {
			if !m.claimed(sources, element, r, o.id) {
				free = append(free, o)
			}
		}
	}
	if len(free) == 0 {
		return false, nil
	}
	if len(free) > 1 {
		_, _, err := m.targetByName(ctx, element, r.name) // says how many there are
		return false, err
	}
	match := free[0]
	// Mapped from here on, as an object this restore made is: in the same instance, an object made again by hand
	// has a new ID
	if match.id != r.id {
		if m.created[element] == nil {
			m.created[element] = map[string]string{}
		}
		m.created[element][r.id] = match.id
		m.logf("%s %s: backup %s → target %s", elementLabel(element), refName(element, r.name, r.id), r.id, match.id)
	}
	return true, nil
}

// claimed reports whether the target's object id, named as the backed-up object r is, is another backed-up object's: in
// the instance the backup came from, one still there under its own ID; anywhere, one that another of r's name was
// already matched to or made as
func (m *mapper) claimed(sources *objectIndex, element ConnectElement, r objectRef, id string) bool {
	if _, ok := sources.byID[id]; ok && id != r.id && m.sameInstance() {
		return true
	}
	return slices.ContainsFunc(sources.byName[r.name], func(o objectRef) bool {
		return o.id != r.id && m.created[element][o.id] == id
	})
}

// targetByName is the target's one object of element named name: none (false), or an error when there are several
func (m *mapper) targetByName(ctx context.Context, element ConnectElement, name string) (objectRef, bool, error) {
	x, err := m.targetIndex(ctx, element)
	if err != nil {
		return objectRef{}, false, err
	}
	switch matches := x.byName[name]; len(matches) {
	case 0:
		return objectRef{}, false, nil
	case 1:
		return matches[0], true, nil
	default:
		shown := strconv.Quote(shownName(name))
		if element == EmailAddresses {
			shown = "(the same one)" // never the address
		}
		return objectRef{}, false, fmt.Errorf("%w: %d of %s %s in instance %s, so which one is meant isn't known",
			ErrUnmapped, len(matches), elementLabel(element), shown, m.target.id)
	}
}

// sourceRef is the backed-up object of element with ID id, read from the backup's files
func (m *mapper) sourceRef(ctx context.Context, element ConnectElement, id string) (objectRef, error) {
	x, err := m.sourceIndex(ctx, element)
	if err != nil {
		return objectRef{}, err
	}
	r, ok := x.byID[id]
	if !ok {
		return objectRef{}, fmt.Errorf("%w: %s %s isn't in the backup's %s/, so its name isn't known", ErrUnmapped,
			elementLabel(element), id, element)
	}
	if n := len(x.byName[r.name]); n > 1 {
		return objectRef{}, fmt.Errorf("%w: the backup has %d of %s %s, so which one is meant isn't known",
			ErrUnmapped, n, elementLabel(element), refName(element, r.name, id))
	}
	return r, nil
}

// sourceIndex reads every backed-up object of element (chooseFiles), once
func (m *mapper) sourceIndex(ctx context.Context, element ConnectElement) (*objectIndex, error) {
	if x := m.sources[element]; x != nil {
		return x, nil
	}
	if err := m.readManifestOnce(ctx); err != nil {
		return nil, err
	}
	refs, stale, err := m.chooseFiles(ctx, element)
	if err != nil {
		return nil, err
	}
	x := newObjectIndex()
	if element == UserHierarchyGroups {
		if x, err = m.groupIndex(ctx, refs); err != nil {
			return nil, err
		}
	} else {
		for _, r := range refs {
			x.add(r)
		}
	}
	// By ID only: what a file names may have been deleted since, but a name is the current object's
	for _, r := range stale {
		if _, ok := x.byID[r.id]; !ok {
			x.byID[r.id] = r
		}
	}
	m.sources[element] = x
	return x, nil
}

// refFields is where a type's backup file holds the object's ID, ARN and name: under wrap when it's set
type refFields struct{ wrap, id, arn, name string }

var backupRefFields = map[ConnectElement]refFields{
	HoursOfOperation: {"HoursOfOperation", "HoursOfOperationId", "HoursOfOperationArn", "Name"},
	Queues:           {"Queue", "QueueId", "QueueArn", "Name"},
	Flows:            {"", "Id", "Arn", "Name"},
	FlowModules:      {"", "Id", "Arn", "Name"},
	RoutingProfiles:  {"", "RoutingProfileId", "RoutingProfileArn", "Name"},
	SecurityProfiles: {"SecurityProfile", "Id", "Arn", "SecurityProfileName"},
	Prompts:          {"", "PromptId", "PromptARN", "Name"},
	QuickConnects:    {"", "QuickConnectId", "QuickConnectARN", "Name"},
	Users:            {"", "Id", "Arn", "Username"},
	AgentStatuses:    {"", "AgentStatusId", "AgentStatusARN", "Name"},
	// A predefined attribute has no ID or ARN: its name is its ID, in every instance
	PredefinedAttributes: {"", "Name", "", "Name"},
	PhoneNumbers:         {"PhoneNumber", "PhoneNumberId", "PhoneNumberArn", "PhoneNumber"},
	UserHierarchyGroups:  {"", "Id", "Arn", "Name"},
	TaskTemplates:        {"", "Id", "Arn", "Name"},
	Views:                {"", "Id", "Arn", "Name"},
	Workspaces:           {"", "Id", "Arn", "Name"},
	Rules:                {"", "RuleId", "RuleArn", "Name"},
	// Named for the flow or module they belong to
	FlowVersions:       {"", "Id", "Arn", "Name"},
	FlowModuleVersions: {"", "Id", "Arn", "Name"},
	// An evaluation form is matched by its title
	EvaluationForms: {"", "EvaluationFormId", "EvaluationFormArn", "Title"},
	EmailAddresses:  {"", "EmailAddressId", "EmailAddressArn", "EmailAddress"},
	Vocabularies:    {"", "Id", "Arn", "Name"},
	Metrics:         {"", "Id", "Arn", "Name"},
	TestCases:       {"", "Id", "Arn", "Name"},
	// Extraction definitions have unique names; custom metrics and test cases may not, and two of one are refused
	ExtractionDefinitions: {"", "ExtractionDefinitionId", "ExtractionDefinitionArn", "Name"},
	DataTables:            {"", "Id", "Arn", "Name"},
}

// backedUpRef reads an object's ID, ARN and name from its backup file
func backedUpRef(element ConnectElement, data []byte) (objectRef, error) {
	f, ok := backupRefFields[element]
	if !ok {
		return objectRef{}, fmt.Errorf("%s can't be matched by name", element)
	}
	if element == UserHierarchyGroups {
		var g types.HierarchyGroup
		if err := decodeBackup(data, &g); err != nil {
			return objectRef{}, err
		}
		if g.Id == nil || g.Name == nil {
			return objectRef{}, errors.New("no Id and Name in it")
		}
		parent, _ := hierarchyParent(g) // nil when the path doesn't say
		return objectRef{id: *g.Id, arn: aws.ToString(g.Arn), name: groupPath(g), own: *g.Name,
			parent: aws.ToString(parent), modified: aws.ToTime(g.LastModifiedTime)}, nil
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		return objectRef{}, err
	}
	if f.wrap != "" {
		inner := top[f.wrap]
		top = nil
		if err := json.Unmarshal(inner, &top); err != nil || top == nil {
			return objectRef{}, fmt.Errorf("no %s in it", f.wrap)
		}
	}
	str := func(k string) string {
		var s string
		_ = json.Unmarshal(top[k], &s)
		return s
	}
	r := objectRef{id: str(f.id), arn: str(f.arn), name: str(f.name), changed: changedTime(top)}
	r.own = r.name
	switch element {
	case SecurityProfiles:
		r.system = systemSecurityProfile(types.SecurityProfileType(str("Type")))
	case AgentStatuses:
		r.system = systemAgentStatus(types.AgentStatusType(str("Type")))
	}
	if r.id == "" || r.name == "" {
		return objectRef{}, fmt.Errorf("no %s and %s in it", f.id, f.name)
	}
	return r, nil
}

// groupPath is a hierarchy group's path of names from the top level down to it, which names it in another instance:
// a name alone may be used under several parents. A group whose path doesn't hold it is named by its name alone.
func groupPath(g types.HierarchyGroup) string {
	var names []string
	if p := g.HierarchyPath; p != nil {
		for _, level := range []*types.HierarchyGroupSummary{p.LevelOne, p.LevelTwo, p.LevelThree, p.LevelFour, p.LevelFive} {
			if level == nil {
				break
			}
			names = append(names, aws.ToString(level.Name))
			if aws.ToString(level.Id) == aws.ToString(g.Id) {
				return strings.Join(names, groupPathSep)
			}
		}
	}
	return aws.ToString(g.Name)
}

// parentPath is the path of g's parent group: g's path without its last name
func parentPath(g types.HierarchyGroup) string {
	p := groupPath(g)
	if i := strings.LastIndex(p, groupPathSep); i >= 0 {
		return p[:i]
	}
	return ""
}

// targetIndex lists the target's objects of element, once
func (m *mapper) targetIndex(ctx context.Context, element ConnectElement) (*objectIndex, error) {
	if x := m.targets[element]; x != nil {
		return x, nil
	}
	x := newObjectIndex()
	in := aws.String(m.target.id)
	add := func(id, a, name *string) {
		x.add(objectRef{id: aws.ToString(id), arn: aws.ToString(a), name: aws.ToString(name), own: aws.ToString(name)})
	}
	var err error
	switch element {
	case HoursOfOperation:
		err = eachPage(ctx, connect.NewListHoursOfOperationsPaginator(m.svc, &connect.ListHoursOfOperationsInput{InstanceId: in}),
			func(o *connect.ListHoursOfOperationsOutput) {
				for _, v := range o.HoursOfOperationSummaryList {
					add(v.Id, v.Arn, v.Name)
				}
			})
	case Queues:
		err = eachPage(ctx, connect.NewListQueuesPaginator(m.svc, &connect.ListQueuesInput{InstanceId: in,
			QueueTypes: []types.QueueType{types.QueueTypeStandard}}),
			func(o *connect.ListQueuesOutput) {
				for _, v := range o.QueueSummaryList {
					add(v.Id, v.Arn, v.Name)
				}
			})
	case Flows:
		err = eachPage(ctx, listFlows(m.svc, in),
			func(o *connect.ListContactFlowsOutput) {
				for _, v := range o.ContactFlowSummaryList {
					x.add(objectRef{id: aws.ToString(v.Id), arn: aws.ToString(v.Arn), name: aws.ToString(v.Name),
						own: aws.ToString(v.Name), saved: v.ContactFlowStatus == types.ContactFlowStatusSaved})
				}
			})
		if onlyArchivedDenied(err) {
			m.say("Archived flows in the instance aren't looked for, so one of them is taken as missing: %v", err)
			err = nil
		}
	case FlowModules:
		err = eachPage(ctx, listModules(m.svc, in),
			func(o *connect.ListContactFlowModulesOutput) {
				for _, v := range o.ContactFlowModulesSummaryList {
					add(v.Id, v.Arn, v.Name)
				}
			})
	case RoutingProfiles:
		err = eachPage(ctx, connect.NewListRoutingProfilesPaginator(m.svc, &connect.ListRoutingProfilesInput{InstanceId: in}),
			func(o *connect.ListRoutingProfilesOutput) {
				for _, v := range o.RoutingProfileSummaryList {
					add(v.Id, v.Arn, v.Name)
				}
			})
	case SecurityProfiles:
		err = eachPage(ctx, connect.NewListSecurityProfilesPaginator(m.svc, &connect.ListSecurityProfilesInput{InstanceId: in}),
			func(o *connect.ListSecurityProfilesOutput) {
				for _, v := range o.SecurityProfileSummaryList {
					add(v.Id, v.Arn, v.Name)
				}
			})
	case Prompts:
		err = eachPage(ctx, connect.NewListPromptsPaginator(m.svc, &connect.ListPromptsInput{InstanceId: in}),
			func(o *connect.ListPromptsOutput) {
				for _, v := range o.PromptSummaryList {
					add(v.Id, v.Arn, v.Name)
				}
			})
	case QuickConnects:
		err = eachPage(ctx, connect.NewListQuickConnectsPaginator(m.svc, &connect.ListQuickConnectsInput{InstanceId: in}),
			func(o *connect.ListQuickConnectsOutput) {
				for _, v := range o.QuickConnectSummaryList {
					add(v.Id, v.Arn, v.Name)
				}
			})
	case Users:
		err = eachPage(ctx, connect.NewListUsersPaginator(m.svc, &connect.ListUsersInput{InstanceId: in}),
			func(o *connect.ListUsersOutput) {
				for _, v := range o.UserSummaryList {
					add(v.Id, v.Arn, v.Username)
				}
			})
	case AgentStatuses:
		err = eachPage(ctx, connect.NewListAgentStatusesPaginator(m.svc, &connect.ListAgentStatusesInput{InstanceId: in}),
			func(o *connect.ListAgentStatusesOutput) {
				for _, v := range o.AgentStatusSummaryList {
					add(v.Id, v.Arn, v.Name)
				}
			})
	case PredefinedAttributes:
		err = eachPage(ctx, connect.NewListPredefinedAttributesPaginator(m.svc,
			&connect.ListPredefinedAttributesInput{InstanceId: in}),
			func(o *connect.ListPredefinedAttributesOutput) {
				for _, v := range o.PredefinedAttributeSummaryList {
					add(v.Name, nil, v.Name)
				}
			})
	case TaskTemplates:
		err = eachPage(ctx, connect.NewListTaskTemplatesPaginator(m.svc, &connect.ListTaskTemplatesInput{InstanceId: in}),
			func(o *connect.ListTaskTemplatesOutput) {
				for _, v := range o.TaskTemplates {
					add(v.Id, v.Arn, v.Name)
				}
			})
	case Views:
		err = eachPage(ctx, connect.NewListViewsPaginator(m.svc, &connect.ListViewsInput{
			InstanceId: in, Type: types.ViewTypeCustomerManaged,
		}), func(o *connect.ListViewsOutput) {
			for _, v := range o.ViewsSummaryList {
				add(v.Id, v.Arn, v.Name)
			}
		})
	case Workspaces:
		err = eachPage(ctx, connect.NewListWorkspacesPaginator(workspaceReader{m.svc}, &connect.ListWorkspacesInput{
			InstanceId: in, MaxResults: aws.Int32(listPage),
		}), func(o *connect.ListWorkspacesOutput) {
			for _, v := range o.WorkspaceSummaryList {
				add(v.Id, v.Arn, v.Name)
			}
		})
	case PhoneNumbers:
		var numbers, inGroups []types.ListPhoneNumbersSummary
		if numbers, err = claimedNumbers(ctx, m.svc, &connect.ListPhoneNumbersV2Input{InstanceId: in}); err != nil {
			break
		}
		inGroups, err = groupNumbers(ctx, m.svc, in)
		if err != nil && onlyDenied(err) {
			// Not a reason to stop: few instances have a group, and a number not found is refused or skipped by itself
			if !notReplicated(ctx, m.svc, in) {
				m.say("The role can't list the phone numbers claimed to the instance's traffic distribution groups, if it has any, so " +
					"they're taken as not the instance's (connect:ListTrafficDistributionGroups, and connect:ListPhoneNumbersV2 on them)")
			}
			err = nil
		}
		for _, v := range withNumbers(numbers, inGroups) {
			add(v.PhoneNumberId, v.PhoneNumberArn, v.PhoneNumber)
			if ref := numberRef(v); ref != v.PhoneNumberId {
				m.groupNumbers[aws.ToString(v.PhoneNumberId)] = ref
			}
		}
	case EmailAddresses:
		var all []types.EmailAddressMetadata
		all, err = searchEmailAddresses(ctx, m.svc, in)
		for _, v := range all {
			add(v.EmailAddressId, v.EmailAddressArn, v.EmailAddress)
		}
	case UserHierarchyGroups:
		err = m.listGroups(ctx, x)
	case Rules:
		err = eachPage(ctx, connect.NewListRulesPaginator(m.svc, &connect.ListRulesInput{InstanceId: in}),
			func(o *connect.ListRulesOutput) {
				for _, v := range o.RuleSummaryList {
					add(v.RuleId, v.RuleArn, v.Name)
				}
			})
	case EvaluationForms:
		err = eachPage(ctx, connect.NewListEvaluationFormsPaginator(m.svc, &connect.ListEvaluationFormsInput{InstanceId: in}),
			func(o *connect.ListEvaluationFormsOutput) {
				for _, v := range o.EvaluationFormSummaryList {
					add(v.EvaluationFormId, v.EvaluationFormArn, v.Title)
				}
			})
	case Vocabularies:
		err = eachPage(ctx, connect.NewSearchVocabulariesPaginator(m.svc, &connect.SearchVocabulariesInput{InstanceId: in}),
			func(o *connect.SearchVocabulariesOutput) {
				for _, v := range o.VocabularySummaryList {
					// One being deleted is as good as gone, and mustn't make its replacement's name ambiguous
					if v.State != types.VocabularyStateDeleteInProgress {
						add(v.Id, v.Arn, v.Name)
					}
				}
			})
	case Metrics:
		err = eachPage(ctx, connect.NewListMetricsPaginator(m.svc, &connect.ListMetricsInput{
			InstanceId: in, Type: types.MetricTypeCustomerManaged, MaxResults: aws.Int32(listPage),
		}), func(o *connect.ListMetricsOutput) {
			for _, v := range o.MetricSummaryList {
				add(v.Id, v.Arn, v.Name)
			}
		})
	case TestCases:
		err = eachPage(ctx, connect.NewListTestCasesPaginator(m.svc, &connect.ListTestCasesInput{
			InstanceId: in, MaxResults: aws.Int32(listPage),
		}), func(o *connect.ListTestCasesOutput) {
			for _, v := range o.TestCaseSummaryList {
				add(v.Id, v.Arn, v.Name)
			}
		})
	case ExtractionDefinitions:
		err = eachPage(ctx, connect.NewListExtractionDefinitionsPaginator(m.svc, &connect.ListExtractionDefinitionsInput{
			InstanceId: in, MaxResults: aws.Int32(listPage),
		}), func(o *connect.ListExtractionDefinitionsOutput) {
			for _, v := range o.ExtractionDefinitionSummaryList {
				add(v.ExtractionDefinitionId, v.ExtractionDefinitionArn, v.Name)
			}
		})
	case DataTables:
		err = eachPage(ctx, connect.NewListDataTablesPaginator(m.svc, &connect.ListDataTablesInput{InstanceId: in,
			MaxResults: aws.Int32(listPage)}),
			func(o *connect.ListDataTablesOutput) {
				for _, v := range o.DataTableSummaryList {
					add(v.Id, v.Arn, v.Name)
				}
			})
	default:
		return nil, fmt.Errorf("%s can't be matched by name", element)
	}
	if err != nil {
		return nil, fmt.Errorf("could not list the %s of instance %s: %w", elementLabel(element), m.target.id, err)
	}
	m.targets[element] = x
	return x, nil
}

// listGroups adds the target's hierarchy groups to x, each named by its path: the list gives only names, so each
// group is described
func (m *mapper) listGroups(ctx context.Context, x *objectIndex) error {
	in := aws.String(m.target.id)
	var ids []*string
	err := eachPage(ctx, connect.NewListUserHierarchyGroupsPaginator(m.svc, &connect.ListUserHierarchyGroupsInput{InstanceId: in}),
		func(o *connect.ListUserHierarchyGroupsOutput) {
			for _, v := range o.UserHierarchyGroupSummaryList {
				ids = append(ids, v.Id)
			}
		})
	if err != nil {
		return err
	}
	for _, id := range ids {
		out, err := m.svc.DescribeUserHierarchyGroup(ctx, &connect.DescribeUserHierarchyGroupInput{
			InstanceId: in, HierarchyGroupId: id,
		})
		if err != nil {
			return err
		}
		if g := out.HierarchyGroup; g != nil {
			x.add(objectRef{id: aws.ToString(g.Id), arn: aws.ToString(g.Arn), name: groupPath(*g), own: aws.ToString(g.Name)})
		}
	}
	return nil
}

// targetInstance reads the target's partition, Region and account, for the ARNs content is mapped to
func (m *mapper) targetInstance(ctx context.Context) (instanceARN, error) {
	if m.targetKnown {
		return m.target, nil
	}
	out, err := m.svc.DescribeInstance(ctx, &connect.DescribeInstanceInput{InstanceId: aws.String(m.target.id)})
	if err != nil {
		return instanceARN{}, fmt.Errorf("could not describe instance %s: %w", m.target.id, err)
	}
	if out.Instance == nil {
		return instanceARN{}, fmt.Errorf("could not describe instance %s: no instance in the answer", m.target.id)
	}
	i, ok := parseInstanceARN(aws.ToString(out.Instance.Arn))
	if !ok {
		return instanceARN{}, fmt.Errorf("instance %s's ARN %q isn't an instance's", m.target.id, aws.ToString(out.Instance.Arn))
	}
	m.target, m.targetKnown = i, true
	return i, nil
}

// targetIdentity reads how the target manages its users' identity: in Connect, through SAML or in a directory
func (m *mapper) targetIdentity(ctx context.Context) (types.DirectoryType, error) {
	if m.identity != "" {
		return m.identity, nil
	}
	out, err := m.svc.DescribeInstance(ctx, &connect.DescribeInstanceInput{InstanceId: aws.String(m.target.id)})
	if err != nil {
		return "", fmt.Errorf("could not describe instance %s, to tell how it manages identity: %w", m.target.id, err)
	}
	if out.Instance == nil || out.Instance.IdentityManagementType == "" {
		return "", fmt.Errorf("instance %s's description doesn't say how it manages identity, so what its users "+
			"need isn't known", m.target.id)
	}
	m.identity = out.Instance.IdentityManagementType
	return m.identity, nil
}

// arnTypes is the element each object type in a Connect ARN (instance/<id>/<type>/<object id>) is mapped as
var arnTypes = map[string]ConnectElement{
	"queue":                Queues,
	"queue/agent":          Users, // an agent's own queue has the agent's ID
	"contact-flow":         Flows,
	"flow-module":          FlowModules,
	"operating-hours":      HoursOfOperation,
	"prompt":               Prompts,
	"transfer-destination": QuickConnects,
	"agent":                Users,
	"routing-profile":      RoutingProfiles,
	"security-profile":     SecurityProfiles,
	"agent-group":          UserHierarchyGroups,
	"agent-state":          AgentStatuses,
	"task-template":        TaskTemplates,
	"view":                 Views, // a customer-managed view's; Connect's own are the same in every instance
	"rule":                 Rules,
	"evaluation-form":      EvaluationForms,
	"email-address":        EmailAddresses,
	// A custom metric's; Connect's own have names, not IDs, and are the same in every instance
	"metric":                Metrics,
	"test-case":             TestCases,
	"extraction-definition": ExtractionDefinitions,
	"data-table":            DataTables,
	// An instance-scoped form of a number's ARN: unconfirmed whether flow content holds it (issue 167), mapped if so
	"phone-number": PhoneNumbers,
}

const (
	arnPart    = `arn:(aws[a-z-]*):`
	arnAccount = `([a-z0-9-]+):([0-9]{12}):`
	uuidPart   = `([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})`
)

var (
	// connectARNPattern is an instance's ARN, or one of its objects': partition, Region, account, instance ID, then
	// the object's type and ID when it's an object's, and any version or alias after it
	connectARNPattern = regexp.MustCompile(arnPart + `connect:` + arnAccount + `instance/` + uuidPart +
		`(?:/((?:[a-z-]+/)*?[a-z-]+)/` + uuidPart + `(:[0-9A-Za-z$_-]+)?)?`)
	// otherObjectPattern is the ARN of an instance's object, whatever its ID: partition, Region, account, instance ID,
	// type and ID
	otherObjectPattern = regexp.MustCompile(arnPart + `connect:` + arnAccount + `instance/` + uuidPart +
		`/((?:[a-z-]+/)+)([^\s"'\\,;(){}<>/]+)`)
	// startsUUID is an ID connectARNPattern takes
	startsUUID = regexp.MustCompile(`^` + uuidPart)
	// phoneARNPattern is a phone number's ARN, which isn't under an instance
	phoneARNPattern = regexp.MustCompile(arnPart + `connect:` + arnAccount + `phone-number/` + uuidPart)
	// lambdaARNPattern is a Lambda function's ARN: partition, Region, account, name, then any version or alias
	lambdaARNPattern = regexp.MustCompile(arnPart + `lambda:` + arnAccount + `function:([A-Za-z0-9_-]+)(:[A-Za-z0-9_$-]+)?`)
)

// mapContent maps the ARNs in a flow's or module's content: each of the backed-up instance's objects to the target's
// object of the same name, a phone number in the backup's account and Region to the target's number, and a Lambda
// function there to the function of the same name associated with the target. A Lex V2 bot alias's is mapped in the same
// instance too, as a bot made again has another (mapLexAliases). Any other ARN (another account's, a Lex V1
// bot's) is left as it is. Every ARN that can't be mapped is reported, together.
func (m *mapper) mapContent(ctx context.Context, content *string) (*string, error) {
	if content == nil {
		return nil, nil
	}
	named, err := m.mapLexAliases(ctx, *content)
	if err != nil {
		return nil, err
	}
	content = &named
	if m.sameInstance() && !m.versioned && !m.restoringVersions {
		return content, nil
	}
	var errs []error
	var target instanceARN
	if !m.sameInstance() {
		var err error
		if target, err = m.targetInstance(ctx); err != nil {
			return nil, err
		}
	}
	if !m.sameInstance() {
		// An ID connectARNPattern doesn't take leaves an ARN of the target's with the source's ID in it. One that's worked
		// out as the flow runs ($.Attributes.queue) is right in either, and so is one of Connect's own metrics, which have
		// names, the same in every instance.
		for _, at := range otherObjectPattern.FindAllStringIndex(*content, -1) {
			g := otherObjectPattern.FindStringSubmatch((*content)[at[0]:at[1]])
			// {{$.Attributes.queue}}, on its own or after what the pattern took for the ID (queue/agent/{{...}})
			if rest := (*content)[at[1]:]; strings.HasPrefix(rest, "{{") || strings.HasPrefix(rest, "/{{") {
				continue
			}
			if (g[4] == m.source.id || m.source.id == "" && g[4] == m.target.id) && !startsUUID.MatchString(g[6]) &&
				!strings.ContainsAny(g[6], "$*") && g[5] != "metric/" {
				errs = append(errs, fmt.Errorf("%w: %s: its ID isn't one restore can match", ErrUnmapped, g[0]))
			}
		}
	}
	mapped := connectARNPattern.ReplaceAllStringFunc(*content, func(s string) string {
		g := connectARNPattern.FindStringSubmatch(s)
		if g[4] != m.source.id && (m.source.id != "" || g[4] != m.target.id) {
			return s
		}
		if g[5] == "" {
			if m.sameInstance() {
				return s
			}
			return target.String()
		}
		element, ok := arnTypes[g[5]]
		if !ok {
			if m.sameInstance() {
				return s
			}
			errs = append(errs, fmt.Errorf("%w: %s: a %s can't be matched by name", ErrUnmapped, s, g[5]))
			return s
		}
		// A flow's or module's version or alias is mapped with it; any other type's is kept as it is
		ref, suffix := g[6]+g[7], ""
		if element != Flows && element != FlowModules {
			ref, suffix = g[6], g[7]
		}
		id, err := m.refID(ctx, element, &ref, "")
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", s, err))
			return s
		}
		if m.sameInstance() {
			return strings.TrimSuffix(s, g[6]+g[7]) + *id + suffix
		}
		return target.String() + "/" + g[5] + "/" + *id + suffix
	})
	if !m.sameInstance() {
		mapped = phoneARNPattern.ReplaceAllStringFunc(mapped, func(s string) string {
			g := phoneARNPattern.FindStringSubmatch(s)
			if g[2] != m.source.region || g[3] != m.source.account {
				return s
			}
			x, err := m.targetIndex(ctx, PhoneNumbers)
			if err != nil {
				errs = append(errs, err)
				return s
			}
			id, err := m.refID(ctx, PhoneNumbers, aws.String(g[4]), "")
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", s, err))
				return s
			}
			if r, ok := x.byID[*id]; ok && r.arn != "" {
				return r.arn
			}
			return "arn:" + target.partition + ":connect:" + target.region + ":" + target.account + ":phone-number/" + *id
		})
		mapped = lambdaARNPattern.ReplaceAllStringFunc(mapped, func(s string) string {
			g := lambdaARNPattern.FindStringSubmatch(s)
			if g[2] != m.source.region || g[3] != m.source.account {
				return s
			}
			fn, err := m.lambdaFunction(ctx, target, g[4], g[5])
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", s, err))
				return s
			}
			return fn
		})
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return &mapped, nil
}

// lambdaFunction is the target's ARN for the function name (with qualifier, ":alias" or ""), in the target's account
// and Region, which must be associated with the target
func (m *mapper) lambdaFunction(ctx context.Context, target instanceARN, name, qualifier string) (string, error) {
	if !m.listed {
		err := eachPage(ctx, connect.NewListLambdaFunctionsPaginator(m.svc, &connect.ListLambdaFunctionsInput{
			InstanceId: aws.String(m.target.id),
		}), func(o *connect.ListLambdaFunctionsOutput) {
			m.lambdas = append(m.lambdas, o.LambdaFunctions...)
		})
		if err != nil {
			return "", fmt.Errorf("could not list the Lambda functions of instance %s: %w", m.target.id, err)
		}
		m.listed = true
	}
	fn := "arn:" + target.partition + ":lambda:" + target.region + ":" + target.account + ":function:" + name
	if slices.Contains(m.lambdas, fn+qualifier) || slices.Contains(m.lambdas, fn) {
		return fn + qualifier, nil
	}
	return "", fmt.Errorf("%w: Lambda function %s isn't associated with instance %s", ErrUnmapped, name, m.target.id)
}

// warn reports something a restore did that its caller should look at: where a dry run prints, otherwise to the log. A
// whole-backup restore's silent check pass says nothing, so it's said once.
func (m *mapper) warn(format string, args ...any) {
	if m.out != nil {
		m.logf("warning: "+format, args...)
	} else {
		log.Printf("Warning: "+format, args...)
	}
}

// refName is how messages name a backed-up object: its name, quoted, but a phone number or email address by its
// backed-up ID, as the backup names it, so the number or address stays out of logs
func refName(element ConnectElement, name, id string) string {
	if element == PhoneNumbers || element == EmailAddresses {
		return "with backup ID " + id
	}
	return strconv.Quote(shownName(name))
}

// elementLabel is how messages name an element
func elementLabel(element ConnectElement) string {
	return strings.ReplaceAll(string(element), "-", " ")
}

// backupRoot is the folder (or s3:// prefix) holding the backup's type folders: the source itself for a whole-backup
// restore, else the folder above the source file's
func (cr *ConnectRestore) backupRoot() string {
	if cr.all {
		return strings.TrimSuffix(cr.Source, "/")
	}
	if bucket, key, ok := s3Object(cr.Source); ok {
		return "s3://" + bucket + "/" + path.Dir(path.Dir(key))
	}
	// Not Dir of Dir, which for a file given from inside its folder (Sales.json) is that folder
	return filepath.Join(filepath.Dir(cr.Source), "..")
}

// joinSource is a file or folder name under a backup folder or s3:// prefix
func joinSource(root string, names ...string) string {
	if bucket, key, ok := s3Object(root); ok {
		return "s3://" + bucket + "/" + path.Join(append([]string{key}, names...)...)
	}
	return filepath.Join(append([]string{root}, names...)...)
}

// listFolder is listBackup's names
func (cr *ConnectRestore) listFolder(ctx context.Context, folder string) ([]string, error) {
	files, err := cr.listBackup(ctx, folder)
	var names []string
	for _, f := range files {
		names = append(names, f.name)
	}
	return names, err
}
