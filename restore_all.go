package connect_backup

// Restoring a whole backup (restore --all, https://github.com/sethkor/connect-backup/issues/128)

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"slices"
	"sort"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
)

// backupStep is one pass of a whole-backup restore over one type: make the objects the instance doesn't have
// (create), restore each in place (restore), or both, create first
type backupStep struct {
	element         ConnectElement
	create, restore bool
	// stub makes each missing object with only what it needs to exist, for its restore in place to finish later
	stub bool
	// skipMissing skips, naming it, an object the instance doesn't have and restore can't make (a phone number, which
	// is claimed), where a restore in place would refuse it
	skipMissing bool
	// published passes over, for the type's next step, a quick connect naming a flow the instance has only saved
	// (waitsForFlow)
	published bool
	// redo restores again what named a flow version or alias before it was restored
	redo bool
	// values restores the data tables' values, when asked to (dataTableValuesStep)
	values bool
}

// backupSteps is the dependency order of a whole-backup restore: each type after the types it refers to. Flows are
// made first (saved, not published, which Connect doesn't check) so queues can name their outbound flow and flows can
// name each other, then published last, once everything they name exists. Hours are made bare first, so each can name
// its parents and children when restored. Agent statuses refer to nothing, so they go first, and so do predefined
// attributes, which users' proficiencies name, and views, which flows can name. Prompts refer to nothing
// either, and go before the queues that can name them. Security profiles are made without their flow modules before
// anything refers to them, and restored whole after all but the phone numbers: nothing waits for that, and Connect
// can refuse one (an AI agent of another account or Region, say), which then leaves no flow made but not published. Queues are made without their quick connects,
// which name users (who name routing profiles, which name queues) and queues, and restored in place once the quick
// connects exist. A quick connect goes before the flows, which can name it, unless the flow it names is only saved:
// Connect refuses it until that flow is published (https://github.com/sethkor/connect-backup/issues/175), so it goes
// right after the flows, and the queues after it. Task templates name flows and a flow module, and flows can name them: a missing one is made once
// the flows are made (saved), naming them but not its wrap-up module (Connect refuses a template naming no flow), and
// restored in place, module and all, once the flows are published. Evaluation forms (whose review notifications name users) and then rules (whose actions name
// flows, users and evaluation forms, and whose conditions name queues, task templates and the like) go after them.
// Between the two go custom metrics (whose filters can name queues, users and the like), extraction definitions (which
// name nothing, and rules' actions name) and test cases, which name flows and their versions, phone numbers and almost
// any other type. Nothing needs a metric or a test case, so one that can't be restored is passed over (skippable).
// Content that names one of the three by its ARN is matched, but what's restored before them (a flow, module or
// task template) is refused, in the check pass, when the target doesn't have the item yet.
// Workspaces, whose pages name views and can give them the ID of nearly anything, and which are assigned to users and
// routing profiles, go after those: nothing refers to them.
// Phone numbers go last, routed to their flows once those are published; one the instance hasn't
// claimed is skipped. Missing email addresses are made before anything else: the instance may refuse one (its domain
// isn't set up there), and a backup whose flows name that one is refused while nothing else has changed
// (checkUnmadeAddresses). Each gets its alias, another address, once all are made, before the queues that name them.
// Vocabularies refer to nothing, and only each language's default refers to them: Connect takes
// minutes to make one, so the missing ones are made early, without waiting, and waited for at the very end, before the
// defaults are set. One that can't be restored is passed over (skippable). The instance's integration config refers to
// nothing restored here, so it goes first, each type from its file in common/ (integrationSteps). Flow and module
// versions and aliases go once every flow is published; what named one the instance didn't have yet (a queue's outbound
// flow, another flow) names the flow alone until then, and is restored again after (redoStep). Data tables, which flows
// can name, go before them; their values, which can name nearly anything, are restored near the end, and only when asked
// for.
var backupSteps = []backupStep{
	{element: EmailAddresses, create: true, stub: true},
	{element: StorageConfigs, restore: true},
	{element: ApprovedOrigins, restore: true},
	{element: SecurityKeys, restore: true},
	{element: IntegrationAssociations, restore: true},
	{element: AuthenticationProfiles, restore: true},
	{element: AttachedFilesConfigurations, restore: true},
	{element: AgentStatuses, create: true, restore: true},
	{element: PredefinedAttributes, create: true, restore: true},
	{element: Views, create: true, restore: true},
	{element: DataTables, create: true, restore: true},
	{element: Vocabularies, create: true, stub: true},
	{element: HoursOfOperation, create: true, stub: true},
	{element: HoursOfOperation, restore: true},
	{element: Prompts, create: true, restore: true},
	{element: UserHierarchyStructure, restore: true},
	{element: UserHierarchyGroups, create: true, restore: true},
	{element: SecurityProfiles, create: true, stub: true},
	{element: Flows, create: true, stub: true},
	{element: TaskTemplates, create: true, stub: true},
	{element: EmailAddresses, restore: true},
	{element: Queues, create: true, stub: true},
	{element: RoutingProfiles, create: true, restore: true},
	{element: Users, create: true, restore: true},
	{element: QuickConnects, create: true, restore: true, published: true},
	{element: FlowModules, create: true, restore: true},
	{element: Flows, restore: true},
	{element: QuickConnects, create: true, restore: true},
	{element: Queues, restore: true},
	{element: FlowModuleVersions, restore: true},
	{element: FlowVersions, restore: true},
	{redo: true},
	{element: TaskTemplates, restore: true},
	{element: EvaluationForms, create: true, restore: true},
	{element: Metrics, create: true, restore: true},
	{element: ExtractionDefinitions, create: true, restore: true},
	{element: TestCases, create: true, restore: true},
	{element: Rules, create: true, restore: true},
	{element: Workspaces, create: true, restore: true},
	{element: DataTables, values: true},
	{element: SecurityProfiles, restore: true},
	{element: PhoneNumbers, restore: true, skipMissing: true},
	{element: Vocabularies, restore: true},
	{element: DefaultVocabularies, restore: true},
}

// hierarchyStructureFile is the user hierarchy structure's file in a backup
const hierarchyStructureFile = "common/user-hierarchy-structures.json"

// RestoreBackup restores every object of a backup, Source being the backup's folder (or s3:// prefix: the one named
// for the instance it came from), into the instance, in dependency order (backupSteps). Objects are matched as a
// restore of one is (remap.go); one the instance has no match for is refused, or made with CreateMissing. A dry run
// goes first, printing nothing: every object and reference must resolve before anything changes. With DryRun, that's
// all it does, printing the mapping and the calls.
func (cr *ConnectRestore) RestoreBackup(ctx context.Context) error {
	if cr.NewName != "" {
		return errors.New("--create applies to one object, not to a whole backup: use --create-missing")
	}
	check := cr.fresh()
	check.DryRun = true
	if !cr.DryRun {
		check.Out, check.checking = io.Discard, true
	}
	// A prompt the check pass would skip is skipped by the real one too, which goes on without it
	if err := check.restoreBackup(ctx); err != nil && (cr.DryRun || !errors.Is(err, ErrSkipped)) {
		return err
	}
	if cr.DryRun {
		return nil
	}
	run := cr.fresh()
	return run.restoreBackup(ctx)
}

// fresh is a copy of cr for one pass of a whole-backup restore, with its own clients and mapper
func (cr *ConnectRestore) fresh() *ConnectRestore {
	c := *cr
	c.all, c.stub, c.m, c.svc = true, false, nil, nil
	return &c
}

func (cr *ConnectRestore) restoreBackup(ctx context.Context) error {
	m := cr.mapper(nil)
	// The backup's instance file names the instance it came from
	var instance types.Instance
	if err := cr.readJSON(ctx, joinSource(m.root, "common", "instance.json"), &instance); err != nil {
		return fmt.Errorf("%s doesn't look like a backup's folder (the one named for the instance it came from): %w",
			cr.Source, err)
	}
	if i, ok := parseInstanceARN(aws.ToString(instance.Arn)); ok {
		m.source = i
	}
	m.versioned = true
	m.restoreAgain = func(ctx context.Context, r redo) error { return cr.restoreOne(ctx, m, r.element, r.source, "", false) }
	if err := cr.checkOtherInstance(instanceID(instance)); err != nil {
		return err
	}

	if err := cr.checkManifest(ctx, m); err != nil {
		return err
	}
	if err := cr.checkHierarchy(ctx, m); err != nil {
		return err
	}
	if err := cr.checkMissing(ctx, m); err != nil {
		return err
	}
	if err := cr.leaveTraffic(ctx, m); err != nil {
		return err
	}
	if err := cr.leaveNotifications(ctx, m); err != nil {
		return err
	}
	if err := cr.leaveLexDefinitions(ctx, m); err != nil {
		return err
	}
	for _, step := range backupSteps {
		if err := cr.backupStep(ctx, m, step); err != nil {
			return err
		}
		if step.element == EmailAddresses && step.create {
			if err := cr.checkUnmadeAddresses(ctx, m); err != nil {
				return err
			}
		}
	}
	if len(m.skipped) > 0 {
		if cr.DryRun {
			return fmt.Errorf("%w: a restore would skip these and restore the rest: %s", ErrSkipped, strings.Join(m.skipped, "; "))
		}
		return fmt.Errorf("%w (the rest is restored): %s", ErrSkipped, strings.Join(m.skipped, "; "))
	}
	return nil
}

// ErrSkipped is returned, wrapped, by a whole-backup restore that passed over objects it couldn't restore and restored
// the rest: a prompt whose audio Connect would have to read from a local backup, or that has no audio in the backup,
// a vocabulary, a custom metric, a test case, an integration config or default vocabularies file whose restore failed
// (integrationStep), a flow version or alias (versionsStep), a data table's values (dataTableValuesStep), or an email
// address the instance couldn't make, its alias, or its place in a queue (email_addresses.go)
var ErrSkipped = errors.New("not everything can be restored")

// skip records that a whole-backup restore passed over an object, and warns: in a dry run where it prints, otherwise
// to the log (the silent check pass says nothing)
func (m *mapper) skip(err error) {
	if slices.Contains(m.skipped, err.Error()) {
		return // several objects name the same missing flow version
	}
	m.skipped = append(m.skipped, err.Error())
	if m.out != nil {
		m.logf("skipped: %v", err)
	} else {
		log.Printf("skipped: %v", err)
	}
}

// checkHierarchy refuses hierarchy group files beside a structure with no levels: they're an earlier backup's, of groups
// since deleted, and Connect can't make a group without its level. It's before checkMissing, whose advice to make the
// groups would be wrong.
func (cr *ConnectRestore) checkHierarchy(ctx context.Context, m *mapper) error {
	if !m.hasCommon(UserHierarchyStructure) {
		return nil
	}
	source := joinSource(m.root, filepathOf(hierarchyStructureFile)...)
	var s types.HierarchyStructure
	if err := cr.readJSON(ctx, source, &s); err != nil {
		if isNotFound(err) {
			return nil // no hierarchy in the backup
		}
		return err
	}
	if s != (types.HierarchyStructure{}) {
		return nil
	}
	groups, err := m.sourceIndex(ctx, UserHierarchyGroups)
	if err != nil {
		return err
	}
	if n := len(groups.list); n > 0 {
		return fmt.Errorf("the backup's hierarchy structure %s has no levels, so its %d files in %s/ are from an earlier "+
			"backup: delete them, then restore again", source, n, UserHierarchyGroups)
	}
	return nil
}

// checkMissing refuses, without CreateMissing, a backup holding objects the instance has no match for, naming them all,
// but for those restore neither makes nor changes (objectRef.system). With it, only hierarchy groups are checked
// (checkGroupPaths).
func (cr *ConnectRestore) checkMissing(ctx context.Context, m *mapper) error {
	if cr.CreateMissing {
		return m.checkGroupPaths(ctx)
	}
	var missing []string
	seen := map[ConnectElement]bool{}
	for _, step := range backupSteps {
		if !step.create || seen[step.element] {
			continue
		}
		seen[step.element] = true
		x, err := m.sourceIndex(ctx, step.element)
		if err != nil {
			return err
		}
		// In the instance the backup came from, an object that's still there is matched by its ID, whatever its name:
		// two evaluation forms may share a title. The instance is listed only for a type the backup has something to match
		// in: a backup with no vocabularies, say, needs no permission to list them.
		target := newObjectIndex()
		if m.sameInstance() && slices.ContainsFunc(x.list, func(r objectRef) bool { return !r.system }) {
			if target, err = m.targetIndex(ctx, step.element); err != nil {
				return err
			}
		}
		for _, r := range x.list {
			if r.system {
				continue
			}
			if _, ok := target.byID[r.id]; ok {
				continue
			}
			n := 0
			for _, same := range x.byName[r.name] {
				if _, ok := target.byID[same.id]; !ok {
					n++
				}
			}
			if n > 1 {
				return fmt.Errorf("%w: the backup has %d of %s %s, so which one is meant isn't known", ErrUnmapped, n,
					elementLabel(step.element), refName(step.element, r.name, r.id))
			}
			found, err := m.find(ctx, step.element, r)
			if err != nil {
				return err
			}
			if !found {
				missing = append(missing, fmt.Sprintf("%s %s", elementLabel(step.element),
					refName(step.element, r.name, r.id)))
			}
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("%w: instance %s has no %s: make them with --create-missing", ErrUnmapped, m.target.id,
			strings.Join(missing, ", "))
	}
	return nil
}

// checkGroupPaths refuses a backup with several hierarchy groups of one path that groupIndex couldn't choose from, unless
// all are still in the instance: Connect allows one at a time, so making the second would stop the restore partway
func (m *mapper) checkGroupPaths(ctx context.Context) error {
	x, err := m.sourceIndex(ctx, UserHierarchyGroups)
	if err != nil {
		return err
	}
	for _, r := range x.list {
		n := len(x.byName[r.name])
		if n < 2 {
			continue
		}
		if m.sameInstance() {
			target, err := m.targetIndex(ctx, UserHierarchyGroups)
			if err != nil {
				return err
			}
			if _, ok := target.byID[r.id]; ok {
				continue
			}
		}
		return fmt.Errorf("%w: the backup has %d of %s %q, so which one is meant isn't known", ErrUnmapped, n,
			elementLabel(UserHierarchyGroups), shownName(r.name))
	}
	return nil
}

// integrationSteps are the integration config types a whole-backup restore restores, each from common/<type>.json, and
// the default vocabularies, whose file it restores the same way
var integrationSteps = map[ConnectElement]bool{StorageConfigs: true, ApprovedOrigins: true, SecurityKeys: true,
	IntegrationAssociations: true, AuthenticationProfiles: true, AttachedFilesConfigurations: true,
	DefaultVocabularies: true}

// sameInstanceOnly are the integration config types a whole-backup restore restores only into the instance the backup
// came from: storage configs would point another instance at the backed-up instance's buckets and streams, and
// approved origins and security keys would let the backed-up instance's web sites embed it, and the tokens signed
// with its keys in, and integration associations would join it to the backed-up instance's Customer Profiles, Cases or
// Wisdom domain
var sameInstanceOnly = map[ConnectElement]bool{StorageConfigs: true, ApprovedOrigins: true, SecurityKeys: true,
	IntegrationAssociations: true}

// integrationStep restores one integration config file of the backup: a backup taken before it was backed up has none,
// and is passed over. Storage configs, approved origins, security keys and integration associations go only into the instance the backup came
// from (sameInstanceOnly): into another, they're restored only on request (restore --type <type>).
func (cr *ConnectRestore) integrationStep(ctx context.Context, m *mapper, element ConnectElement) error {
	// m.source.id is empty where the backup doesn't say which instance it came from: these aren't restored then
	// either, as it could be another
	if sameInstanceOnly[element] && (m.source.id == "" || !m.sameInstance()) {
		m.logf("%s: not restored into another instance by --all: restore them with --type %s --into-another-instance", element, element)
		if !cr.DryRun {
			log.Printf("Skipped %s: not restored into another instance by --all (restore them with --type %s --into-another-instance)",
				element, element)
		}
		return nil
	}
	if !m.hasCommon(element) {
		return nil
	}
	source := joinSource(m.root, "common", string(element)+jsonExtn)
	if _, err := cr.readSource(ctx, source); err != nil {
		if isNotFound(err) {
			return nil // backed up by an older version
		}
		return err
	}
	// A failure here (a Connect limit, a call the role may not make, a profile the target lacks) is passed over, as a
	// prompt's audio is: the integration config goes first, and the rest of the backup doesn't depend on it
	if err := cr.restoreOne(ctx, m, element, source, "", false); err != nil {
		if ctx.Err() != nil {
			return err // the restore was stopped
		}
		m.skip(err)
	}
	return nil
}

// backupStep runs one step over every backed-up object of its type
func (cr *ConnectRestore) backupStep(ctx context.Context, m *mapper, step backupStep) error {
	if step.redo {
		return cr.redoStep(ctx, m)
	}
	if step.values {
		return cr.dataTableValuesStep(ctx, m)
	}
	if step.element == FlowVersions || step.element == FlowModuleVersions {
		return cr.versionsStep(ctx, m, step.element)
	}
	if integrationSteps[step.element] {
		return cr.integrationStep(ctx, m, step.element)
	}
	if step.element == UserHierarchyStructure {
		if !m.hasCommon(step.element) {
			return nil
		}
		source := joinSource(m.root, filepathOf(hierarchyStructureFile)...)
		var s types.HierarchyStructure
		if err := cr.readJSON(ctx, source, &s); err != nil {
			if isNotFound(err) {
				return nil // no hierarchy in the backup
			}
			return err
		}
		if s == (types.HierarchyStructure{}) {
			// The instance had no hierarchy: Connect gives it a structure with no levels. One the target has is left as it is.
			// checkHierarchy has refused group files beside it.
			m.say("%s: not restored, as the backed-up instance had no hierarchy", step.element)
			return nil
		}
		return cr.restoreOne(ctx, m, step.element, source, "", false)
	}
	x, err := m.sourceIndex(ctx, step.element)
	if err != nil {
		return err
	}
	refs := append([]objectRef(nil), x.list...)
	if step.element == UserHierarchyGroups {
		// Parents first: a group's path is its parent's and its own name
		sort.SliceStable(refs, func(i, j int) bool {
			return strings.Count(refs[i].name, groupPathSep) < strings.Count(refs[j].name, groupPathSep)
		})
	}
	for _, r := range refs {
		if r.system {
			// Left as it is, whether or not the instance has one of its name: the restore in place only says so
			if step.restore {
				if err := cr.restoreOne(ctx, m, step.element, r.source, "", false); err != nil {
					return err
				}
			}
			continue
		}
		if m.restored[r.source] {
			continue // by the type's step before
		}
		found, err := m.find(ctx, step.element, r)
		if err != nil {
			return err
		}
		if step.element == QuickConnects {
			if step.published {
				waits, err := cr.waitsForFlow(ctx, m, r.source)
				if err != nil {
					return err
				}
				if waits {
					m.waiting[r.id] = !found
					continue
				}
			}
			delete(m.waiting, r.id)
			m.restored[r.source] = true
		}
		if !found && step.skipMissing {
			// By ID: a phone number's name is the number
			m.logf("%s %s: not in instance %s, skipped: restore can't make it", elementLabel(step.element), r.id, m.target.id)
			if !cr.DryRun {
				log.Printf("Skipped %s %s: not in instance %s, and restore can't make it", elementLabel(step.element), r.id,
					m.target.id)
			}
			continue
		}
		if !found && !step.create && (step.element == Vocabularies || step.element == EmailAddresses) {
			continue // the step before couldn't make it, and said so
		}
		if step.create && !found {
			if err := cr.restoreOne(ctx, m, step.element, r.source, r.own, step.stub); err != nil {
				if skippable(ctx, step.element, err) {
					m.skip(err) // not made, so there's nothing to restore in place either
					continue
				}
				return err
			}
			if id, ok := m.created[step.element][r.id]; ok {
				if m.madeFrom == nil {
					m.madeFrom = map[string]string{}
				}
				m.madeFrom[id] = r.source
			}
		}
		m.replace(step.element, x, r)
		if step.restore {
			if err := cr.restoreOne(ctx, m, step.element, r.source, "", false); err != nil {
				if skippable(ctx, step.element, err) {
					m.skip(err)
					continue
				}
				return err
			}
		}
	}
	return nil
}

// waitsForFlow reports whether the quick connect in the backup file source names a flow the instance has only saved,
// never published: one this restore made and hasn't published yet, or one an earlier restore that stopped left so.
// Connect answers a quick connect naming one with ResourceNotFoundException.
func (cr *ConnectRestore) waitsForFlow(ctx context.Context, m *mapper, source string) (bool, error) {
	var q types.QuickConnect
	if err := cr.readJSON(ctx, source, &q); err != nil {
		return false, err
	}
	var flow string
	if c := q.QuickConnectConfig; c != nil {
		switch {
		case c.UserConfig != nil:
			flow = aws.ToString(c.UserConfig.ContactFlowId)
		case c.QueueConfig != nil:
			flow = aws.ToString(c.QueueConfig.ContactFlowId)
		case c.FlowConfig != nil:
			flow = aws.ToString(c.FlowConfig.ContactFlowId)
		}
	}
	flow, _, _ = strings.Cut(flow, ":") // without its version or alias
	if flow == "" {
		return false, nil
	}
	id, err := m.refID(ctx, Flows, &flow, "")
	if errors.Is(err, ErrUnmapped) {
		return false, nil // the quick connect's own restore says so
	}
	if err != nil {
		return false, err
	}
	if m.madeNow[Flows][*id] {
		return true, nil
	}
	target, err := m.targetIndex(ctx, Flows)
	if err != nil {
		return false, err
	}
	return target.byID[*id].saved, nil
}

// skippable reports whether a whole-backup restore passes over err, from restoring an object of element, and goes on
// without it: a prompt whose audio it can't write, an email address the instance can't make, and any vocabulary (one that differs from the instance's, which
// Connect can't change, one it couldn't make, or a limit reached), which nothing but the defaults refers to. So is any
// custom metric or test case, which nothing refers to: a test case that calls a phone number can't go into another
// instance until the number does, and mustn't hold up the rest. Two of one name aren't: find stops the restore, as it does
// for any type, since writing to the wrong one can't be undone.
func skippable(ctx context.Context, element ConnectElement, err error) bool {
	return promptAudioSkippable(err) || (ctx.Err() == nil && (element == Vocabularies || element == Metrics || element == TestCases ||
		emailAddressSkippable(err)))
}

// restoreOne restores one file with the shared mapper and clients: made under newName when it's set, else in place
func (cr *ConnectRestore) restoreOne(ctx context.Context, m *mapper, element ConnectElement, source, newName string, stub bool) error {
	c := *cr
	c.Element, c.Source, c.NewName, c.stub, c.m = element, source, newName, stub, m
	c.svc = cr.connectAPI()
	m.deferred = false
	err := c.Restore(ctx)
	if r := (redo{element, source}); m.deferred && !slices.Contains(m.redo, r) {
		m.redo = append(m.redo, r)
	}
	if err != nil {
		if element == PhoneNumbers || element == EmailAddresses {
			// Its file is named for the number or address: its errors name it by its backed-up ID instead (refName)
			return fmt.Errorf("%s: %w", elementLabel(element), err)
		}
		return fmt.Errorf("%s %s: %w", elementLabel(element), source, err)
	}
	return nil
}

// filepathOf splits a backup-relative name at its "/"s, for joinSource
func filepathOf(name string) []string {
	return strings.Split(name, "/")
}

// isForbidden is an S3 read refused for want of permission, which is also how S3 answers a missing object to a caller
// that may not list the bucket
func isForbidden(err error) bool {
	var apiErr smithy.APIError
	return errors.As(err, &apiErr) && (apiErr.ErrorCode() == "AccessDenied" || apiErr.ErrorCode() == "Forbidden")
}

// sourceListed reports whether the backup's bucket lists source, an s3:// object that couldn't be read. It's false when
// the list is forbidden too: whether the object is there can't be known then. Any other failure to list is an error.
func (cr *ConnectRestore) sourceListed(ctx context.Context, source string) (bool, error) {
	bucket, key, ok := s3Object(source)
	if !ok {
		return false, nil
	}
	key, _ = cleanS3Key(key)
	list, err := cr.s3API().ListObjectsV2(ctx, &s3.ListObjectsV2Input{
		Bucket: aws.String(bucket), Prefix: aws.String(key), MaxKeys: aws.Int32(1),
	})
	if isForbidden(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("could not list %s: %w", source, err)
	}
	// Keys are listed in order, so the key itself comes before any longer one it starts
	return len(list.Contents) > 0 && aws.ToString(list.Contents[0].Key) == key, nil
}

// isNotFound reports whether err is a backup file that isn't there, a local file or an S3 object, rather than one
// that couldn't be read
func isNotFound(err error) bool {
	var noKey *s3types.NoSuchKey
	var apiErr smithy.APIError
	return errors.Is(err, os.ErrNotExist) || errors.As(err, &noKey) ||
		(errors.As(err, &apiErr) && apiErr.ErrorCode() == "NotFound")
}
