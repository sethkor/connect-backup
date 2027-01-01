package connect_backup

// Restoring published versions and aliases of flows and flow modules
// (https://github.com/sethkor/connect-backup/issues/123), and mapping references to them ("<flow>:<version>",
// "<flow>:<alias ID>") into the instance restored into.
//
// Connect numbers versions itself and makes one only from the content the flow has published at that moment. So a
// version the flow doesn't have can be made in two ways: directly, when the flow's current content is the version's;
// or by publishing the old content, making the version, and publishing the current content again. The second changes
// what contacts run meanwhile, so it's done only to a flow this same restore made, or with RepublishVersions. Without
// it the version, and any alias of it, is reported and left out.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

var (
	// errVersionCycle is a version whose content needs an alias or version not made yet: tried again once more of its
	// flow's are, and final when none is (restoreVersions)
	errVersionCycle = errors.New("flow versions that name each other")
	// errNotPutBack is a flow or module left with an old version's content: the one failure a restore stops at once for
	errNotPutBack = errors.New("the current content was NOT put back")
)

// How often, and how far apart, a restore reads published content back before making a version of it, and tries to put
// the current content back. The AWS client's own retries of a throttled call come on top.
var (
	versionTries = 5
	versionWait  = 2 * time.Second
)

// versionContent is one version's content (or the current content): number and description are a version's, settings a
// module's, and sha the checksum Connect gives the content
type versionContent struct {
	number                              int64
	content, settings, description, sha *string
	arn                                 *string // of the flow or module
}

// flowAlias is an alias of a flow or module
type flowAlias struct {
	id, name    string
	description *string
	version     int64
}

// versionAPI are the Connect calls restoring one kind's versions and aliases makes
type versionAPI struct {
	kind        ConnectElement
	decode      func(data []byte) ([]flowAlias, []versionContent, error)
	aliases     func(ctx context.Context, id string) ([]flowAlias, error)
	versions    func(ctx context.Context, id string) ([]*int64, error)
	describe    func(ctx context.Context, id string) (versionContent, error)
	publish     func(ctx context.Context, id string, c versionContent) error
	makeVersion func(ctx context.Context, id string, sha, description *string) (*int64, error)
	makeAlias   func(ctx context.Context, id string, a flowAlias) (*string, error)
	updateAlias func(ctx context.Context, id string, a flowAlias) error
}

// flowVersions is one backed-up flow's (or module's) aliases and versions, and what's known of the target's
type flowVersions struct {
	api      versionAPI
	element  ConnectElement
	id, name string
	aliases  []flowAlias
	versions []versionContent

	// numbers maps each backed-up version's number to the target's, once matched or made
	numbers map[int64]int64
	// targetVersions, targetContent and targetAliases are the target flow's, read once and added to as they're made
	targetVersions []int64
	targetContent  map[int64]versionContent
	targetAliases  []flowAlias
	listed         struct{ versions, aliases bool }

	matching        map[int64]bool // the versions being matched, to stop at a loop
	restoring, done bool
	err             error // the restore's result, once done
	// failed is why a backed-up version or alias wasn't restored, by its number or alias ID
	failed map[string]error
}

func (v *flowVersions) label() string { return fmt.Sprintf("%s %q", elementLabel(v.element), v.name) }

// version is the backed-up version numbered n
func (v *flowVersions) version(n int64) (versionContent, bool) {
	i := slices.IndexFunc(v.versions, func(c versionContent) bool { return c.number == n })
	if i < 0 {
		return versionContent{}, false
	}
	return v.versions[i], true
}

// versionKind is the backup folder holding the versions of flows or of modules
func versionKind(element ConnectElement) ConnectElement {
	if element == FlowModules {
		return FlowModuleVersions
	}
	return FlowVersions
}

// versionAPI is the calls for the versions and aliases of flows, or of modules, whose changes make an archived one active
// for as long as they take
func (m *mapper) versionAPI(element ConnectElement) versionAPI {
	api := m.versionCalls(element)
	publish, makeVersion, makeAlias, updateAlias := api.publish, api.makeVersion, api.makeAlias, api.updateAlias
	api.publish = func(ctx context.Context, id string, c versionContent) error {
		return m.keepArchived(ctx, element, &id, func() error { return publish(ctx, id, c) })
	}
	api.makeVersion = func(ctx context.Context, id string, sha, description *string) (n *int64, err error) {
		err = m.keepArchived(ctx, element, &id, func() (err error) {
			n, err = makeVersion(ctx, id, sha, description)
			return err
		})
		return n, err
	}
	api.makeAlias = func(ctx context.Context, id string, a flowAlias) (alias *string, err error) {
		err = m.keepArchived(ctx, element, &id, func() (err error) {
			alias, err = makeAlias(ctx, id, a)
			return err
		})
		return alias, err
	}
	api.updateAlias = func(ctx context.Context, id string, a flowAlias) error {
		return m.keepArchived(ctx, element, &id, func() error { return updateAlias(ctx, id, a) })
	}
	return api
}

func (m *mapper) versionCalls(element ConnectElement) versionAPI {
	in := aws.String(m.target.id)
	lists := ConnectBackup{Svc: m.svc, ConnectInstance: types.Instance{Id: in}}
	if element == FlowModules {
		calls := lists.flowModuleVersionCalls()
		return versionAPI{
			kind: FlowModuleVersions,
			decode: func(data []byte) ([]flowAlias, []versionContent, error) {
				var b flowModuleVersionsBackup
				err := decodeBackup(data, &b)
				var versions []versionContent
				for _, c := range b.Versions {
					versions = append(versions, moduleContentOf(c))
				}
				return moduleAliasesOf(b.Aliases), versions, err
			},
			aliases: func(ctx context.Context, id string) ([]flowAlias, error) {
				list, err := calls.aliases(ctx, &id)
				return moduleAliasesOf(list), err
			},
			versions: func(ctx context.Context, id string) ([]*int64, error) { return calls.versions(ctx, &id) },
			describe: func(ctx context.Context, id string) (versionContent, error) {
				c, err := calls.describe(ctx, &id)
				if err != nil || c == nil {
					return versionContent{}, err
				}
				return moduleContentOf(*c), nil
			},
			publish: func(ctx context.Context, id string, c versionContent) error {
				_, err := m.svc.UpdateContactFlowModuleContent(ctx, &connect.UpdateContactFlowModuleContentInput{
					InstanceId: in, ContactFlowModuleId: &id, Content: c.content, Settings: c.settings})
				return err
			},
			makeVersion: func(ctx context.Context, id string, sha, description *string) (*int64, error) {
				o, err := m.svc.CreateContactFlowModuleVersion(ctx, &connect.CreateContactFlowModuleVersionInput{
					InstanceId: in, ContactFlowModuleId: &id, FlowModuleContentSha256: sha, Description: description})
				if err != nil {
					return nil, err
				}
				return o.Version, nil
			},
			makeAlias: func(ctx context.Context, id string, a flowAlias) (*string, error) {
				o, err := m.svc.CreateContactFlowModuleAlias(ctx, &connect.CreateContactFlowModuleAliasInput{InstanceId: in,
					ContactFlowModuleId: &id, AliasName: &a.name, ContactFlowModuleVersion: &a.version, Description: a.description})
				if err != nil {
					return nil, err
				}
				return o.Id, nil
			},
			updateAlias: func(ctx context.Context, id string, a flowAlias) error {
				_, err := m.svc.UpdateContactFlowModuleAlias(ctx, &connect.UpdateContactFlowModuleAliasInput{InstanceId: in,
					ContactFlowModuleId: &id, AliasId: &a.id, Name: &a.name, ContactFlowModuleVersion: &a.version,
					Description: a.description})
				return err
			},
		}
	}
	calls := lists.flowVersionCalls()
	return versionAPI{
		kind: FlowVersions,
		decode: func(data []byte) ([]flowAlias, []versionContent, error) {
			var b flowVersionsBackup
			err := decodeBackup(data, &b)
			var versions []versionContent
			for _, c := range b.Versions {
				versions = append(versions, flowContentOf(c))
			}
			return flowAliasesOf(b.Aliases), versions, err
		},
		aliases: func(ctx context.Context, id string) ([]flowAlias, error) {
			list, err := calls.aliases(ctx, &id)
			return flowAliasesOf(list), err
		},
		versions: func(ctx context.Context, id string) ([]*int64, error) { return calls.versions(ctx, &id) },
		describe: func(ctx context.Context, id string) (versionContent, error) {
			c, err := calls.describe(ctx, &id)
			if err != nil || c == nil {
				return versionContent{}, err
			}
			return flowContentOf(*c), nil
		},
		publish: func(ctx context.Context, id string, c versionContent) error {
			_, err := m.svc.UpdateContactFlowContent(ctx, &connect.UpdateContactFlowContentInput{
				InstanceId: in, ContactFlowId: &id, Content: c.content})
			return err
		},
		makeVersion: func(ctx context.Context, id string, sha, description *string) (*int64, error) {
			o, err := m.svc.CreateContactFlowVersion(ctx, &connect.CreateContactFlowVersionInput{
				InstanceId: in, ContactFlowId: &id, FlowContentSha256: sha, Description: description})
			if err != nil {
				return nil, err
			}
			return o.Version, nil
		},
		makeAlias: func(ctx context.Context, id string, a flowAlias) (*string, error) {
			o, err := m.svc.CreateContactFlowAlias(ctx, &connect.CreateContactFlowAliasInput{InstanceId: in,
				ContactFlowId: &id, AliasName: &a.name, ContactFlowVersion: &a.version, Description: a.description})
			if err != nil {
				return nil, err
			}
			return o.Id, nil
		},
		updateAlias: func(ctx context.Context, id string, a flowAlias) error {
			_, err := m.svc.UpdateContactFlowAlias(ctx, &connect.UpdateContactFlowAliasInput{InstanceId: in,
				ContactFlowId: &id, AliasId: &a.id, Name: &a.name, ContactFlowVersion: &a.version, Description: a.description})
			return err
		},
	}
}

func flowContentOf(c types.ContactFlow) versionContent {
	return versionContent{number: aws.ToInt64(c.Version), content: c.Content, description: c.VersionDescription,
		sha: c.FlowContentSha256, arn: c.Arn}
}

func moduleContentOf(c types.ContactFlowModule) versionContent {
	return versionContent{number: aws.ToInt64(c.Version), content: c.Content, settings: c.Settings,
		description: c.VersionDescription, sha: c.FlowModuleContentSha256, arn: c.Arn}
}

func flowAliasesOf(list []types.ContactFlowAliasSummary) []flowAlias {
	var out []flowAlias
	for _, a := range list {
		out = append(out, flowAlias{id: aws.ToString(a.AliasId), name: aws.ToString(a.AliasName),
			description: a.AliasDescription, version: aws.ToInt64(a.Version)})
	}
	return out
}

func moduleAliasesOf(list []types.ContactFlowModuleAliasSummary) []flowAlias {
	var out []flowAlias
	for _, a := range list {
		out = append(out, flowAlias{id: aws.ToString(a.AliasId), name: aws.ToString(a.AliasName),
			description: a.AliasDescription, version: aws.ToInt64(a.Version)})
	}
	return out
}

// sameVersion reports whether two contents run the same: the JSON is the same but for the flow's Metadata, which
// holds where the editor draws each block, and so are a module's settings
func sameVersion(a, b versionContent) bool {
	return sameJSON(a.content, b.content) && sameJSON(a.settings, b.settings)
}

func sameJSON(a, b *string) bool {
	if aws.ToString(a) == aws.ToString(b) {
		return true
	}
	parse := func(s *string) (map[string]any, bool) {
		out := map[string]any{}
		if aws.ToString(s) == "" {
			return out, true // no settings are the same as empty ones
		}
		err := json.Unmarshal([]byte(*s), &out)
		delete(out, "Metadata")
		return out, err == nil && out != nil
	}
	x, ok := parse(a)
	y, ok2 := parse(b)
	return ok && ok2 && reflect.DeepEqual(x, y)
}

// newFlowVersions reads a flow-versions or flow-module-versions file
func (m *mapper) newFlowVersions(element ConnectElement, data []byte) (*flowVersions, error) {
	r, err := backedUpRef(versionKind(element), data)
	if err != nil {
		return nil, err
	}
	v := &flowVersions{api: m.versionAPI(element), element: element, id: r.id, name: r.name, numbers: map[int64]int64{},
		targetContent: map[int64]versionContent{}, matching: map[int64]bool{}, failed: map[string]error{}}
	v.aliases, v.versions, err = v.api.decode(data)
	return v, err
}

// versionsOf is the backed-up aliases and versions of the flow or module srcID, read once: nil when it has none
func (m *mapper) versionsOf(ctx context.Context, element ConnectElement, srcID string) (*flowVersions, error) {
	if v, ok := m.flowVersions[srcID]; ok {
		return v, nil
	}
	x, err := m.sourceIndex(ctx, versionKind(element))
	if err != nil {
		return nil, err
	}
	var v *flowVersions
	if r, ok := x.byID[srcID]; ok {
		data, err := m.read(ctx, r.source)
		if err != nil {
			return nil, err
		}
		if v, err = m.newFlowVersions(element, data); err != nil {
			return nil, fmt.Errorf("%s: %w", r.source, err)
		}
	}
	m.setVersions(srcID, v)
	return v, nil
}

// publish records content this restore has put on the target flow or module id
func (m *mapper) publish(id *string, c versionContent) {
	if m.published == nil {
		m.published = map[string]versionContent{}
	}
	m.published[aws.ToString(id)] = c
}

func (m *mapper) setVersions(srcID string, v *flowVersions) {
	if m.flowVersions == nil {
		m.flowVersions = map[string]*flowVersions{}
	}
	m.flowVersions[srcID] = v
}

// qualifier maps the version number or alias ID q of the backed-up flow or module srcID to the target's, targetID
// being its flow there. "$LATEST" and the like are the same everywhere, and so is every number and ID in the flow it came
// from, but for a restore that makes versions again: a version naming one of its own flow's names it as made. A
// whole-backup restore maps references before it has restored versions: one whose version or alias the target doesn't
// have yet is mapped to "", the flow alone, and deferred, for the object to be restored again after (redoStep).
func (m *mapper) qualifier(ctx context.Context, element ConnectElement, srcID, targetID, q string) (string, error) {
	same := m.sameInstance() && srcID == targetID
	own := m.flowVersions[srcID]
	if strings.HasPrefix(q, "$") || (same && !m.versioned && (own == nil || !own.restoring)) {
		return q, nil
	}
	v, err := m.versionsOf(ctx, element, srcID)
	if err != nil {
		return "", err
	}
	unmapped := func(format string, args ...any) error {
		return fmt.Errorf("%w: %s %s:%s: %w", ErrUnmapped, elementLabel(element), srcID, q, fmt.Errorf(format, args...))
	}
	if v == nil || !v.holds(q) {
		if same {
			return q, nil
		}
		return "", unmapped("that version or alias isn't in the backup's %s/ (a version no alias points at is saved only "+
			"by backup --versions)", versionKind(element))
	}
	out, err := m.findQualifier(ctx, v, targetID, q)
	if err != nil || out != "" {
		return out, err
	}
	if v.restoring {
		if why := v.failed[q]; why != nil {
			return "", unmapped("not restored: %w", why)
		}
		return "", unmapped("%w: it's needed before it can be made", errVersionCycle)
	}
	if m.versioned && m.restoringVersions && !v.done {
		if err := m.restoreVersions(ctx, v, targetID); errors.Is(err, errNotPutBack) || ctx.Err() != nil {
			return "", err
		}
		if out, err = m.findQualifier(ctx, v, targetID, q); err != nil || out != "" {
			return out, err
		}
	}
	if m.versioned && !m.strict && !m.versionsRestored {
		m.deferred = true
		return "", nil
	}
	if v.err == nil {
		return "", unmapped("instance %s doesn't have it: restore the flow's --type %s file first", m.target.id, versionKind(element))
	}
	why := v.failed[q]
	if why == nil {
		why = v.err
	}
	err = unmapped("not restored: %w", why)
	// The check pass (a dry run, which has an output) refuses the whole restore for this, before anything has changed,
	// unless the version can never be made. Once objects are being changed, what names it is restored naming the flow
	// alone, and that's reported at the end.
	if m.strict || (m.out != nil && !errors.Is(why, errVersionCycle)) {
		return "", err
	}
	m.skip(fmt.Errorf("left naming the flow's current content, not the version or alias backed up: %w", err))
	return "", nil
}

// holds reports whether the backup has the version number or alias ID q
func (v *flowVersions) holds(q string) bool {
	if n, err := strconv.ParseInt(q, 10, 64); err == nil {
		_, ok := v.version(n)
		return ok
	}
	return slices.ContainsFunc(v.aliases, func(a flowAlias) bool { return a.id == q })
}

// findQualifier is the target's number or alias ID for q, "" when it has none yet
func (m *mapper) findQualifier(ctx context.Context, v *flowVersions, targetID, q string) (string, error) {
	if n, err := strconv.ParseInt(q, 10, 64); err == nil {
		t, ok, _, err := m.matchVersion(ctx, v, targetID, n)
		if errors.Is(err, ErrUnmapped) {
			return "", nil // its content can't be mapped yet, so neither can it be matched
		}
		if err != nil || !ok {
			return "", err
		}
		return strconv.FormatInt(t, 10), nil
	}
	i := slices.IndexFunc(v.aliases, func(a flowAlias) bool { return a.id == q })
	a, ok, err := m.targetAlias(ctx, v, targetID, v.aliases[i])
	if err != nil || !ok {
		return "", err
	}
	return a.id, nil
}

// targetAlias is the target flow's alias for the backed-up a: in the backed-up flow itself the one with its ID, else
// the one of its name
func (m *mapper) targetAlias(ctx context.Context, v *flowVersions, targetID string, a flowAlias) (flowAlias, bool, error) {
	if !v.listed.aliases {
		list, err := v.api.aliases(ctx, targetID)
		if err != nil {
			return flowAlias{}, false, fmt.Errorf("could not list %s's aliases: %w", v.label(), err)
		}
		v.targetAliases, v.listed.aliases = list, true
	}
	i := -1
	if m.sameInstance() && targetID == v.id {
		i = slices.IndexFunc(v.targetAliases, func(t flowAlias) bool { return t.id == a.id })
	}
	if i < 0 {
		i = slices.IndexFunc(v.targetAliases, func(t flowAlias) bool { return t.name == a.name })
	}
	if i < 0 {
		return flowAlias{}, false, nil
	}
	return v.targetAliases[i], true, nil
}

// matchVersion is the target's number for the backed-up version n: in the backed-up flow itself the same number, if
// it's still there (a version never changes), else the newest version of the same content, or else of that content as it
// was before the Lex V2 bots it names were made again. When the target has none,
// it's false, with the version's content mapped to the target.
func (m *mapper) matchVersion(ctx context.Context, v *flowVersions, targetID string, n int64) (int64, bool, versionContent, error) {
	none := versionContent{}
	if t, ok := v.numbers[n]; ok {
		return t, true, none, nil
	}
	if !v.listed.versions {
		list, err := v.api.versions(ctx, targetID)
		if err != nil {
			return 0, false, none, fmt.Errorf("could not list %s's versions: %w", v.label(), err)
		}
		for _, t := range list {
			// Skip $LATEST, should Connect list it: it has no number
			if aws.ToInt64(t) > 0 {
				v.targetVersions = append(v.targetVersions, *t)
			}
		}
		v.listed.versions = true
	}
	if m.sameInstance() && targetID == v.id && slices.Contains(v.targetVersions, n) {
		v.numbers[n] = n
		return n, true, none, nil
	}
	c, ok := v.version(n)
	if !ok || c.content == nil {
		return 0, false, none, nil
	}
	if v.matching[n] {
		return 0, false, none, fmt.Errorf("%w: %w: version %d of %s names itself", ErrUnmapped, errVersionCycle, n, v.label())
	}
	v.matching[n] = true
	defer delete(v.matching, n)
	// Mapping can come back here for a version this one names, so both are put back as they were
	strict, keep := m.strict, m.lexAliases.keep
	m.strict, m.lexAliases.keep = true, false
	mapped, err := m.mapContent(ctx, c.content)
	// A version restored before the bot it names was made again still names the old one. It's the same version: a version
	// never changes, and making it again would take --republish-versions.
	var older *versionContent
	if err == nil && m.movesLexAlias(*c.content) {
		m.lexAliases.keep = true
		o := c
		o.content, err = m.mapContent(ctx, c.content)
		older = &o
	}
	m.strict, m.lexAliases.keep = strict, keep
	if err != nil {
		return 0, false, none, fmt.Errorf("could not map version %d of %s: %w", n, v.label(), err)
	}
	c.content = mapped
	var olderVersion int64
	numbers := slices.Clone(v.targetVersions)
	slices.Sort(numbers)
	slices.Reverse(numbers)
	for _, t := range numbers {
		have, ok := v.targetContent[t]
		if !ok {
			have, err = v.api.describe(ctx, targetID+":"+strconv.FormatInt(t, 10))
			if err != nil && expected(err) {
				continue // deleted since it was listed
			}
			if err != nil {
				return 0, false, none, fmt.Errorf("could not describe version %d of %s: %w", t, v.label(), err)
			}
			v.targetContent[t] = have
		}
		if sameVersion(have, c) {
			v.numbers[n] = t
			m.logf("%s: backup version %d → target version %d", v.label(), n, t)
			return t, true, none, nil
		}
		if older != nil && olderVersion == 0 && sameVersion(have, *older) {
			olderVersion = t
		}
	}
	if olderVersion != 0 {
		v.numbers[n] = olderVersion
		m.logf("%s: backup version %d → target version %d", v.label(), n, olderVersion)
		m.warn("%s: version %d, the backup's version %d, names a Lex V2 bot alias that's been replaced: a version can't be changed, "+
			"so publish a new one to use the new bot", v.label(), olderVersion, n)
		return olderVersion, true, none, nil
	}
	return 0, false, c, nil
}

// restoreFlowVersions restores a flow-versions or flow-module-versions file: the versions and aliases of one flow or
// module, which must exist. Its other versions and aliases are left alone.
func (cr *ConnectRestore) restoreFlowVersions(ctx context.Context, element ConnectElement) error {
	if cr.NewName != "" {
		return fmt.Errorf("--create doesn't apply to %s: restore the %s first", versionKind(element), elementLabel(element))
	}
	data, err := cr.readSource(ctx, cr.Source)
	if err != nil {
		return err
	}
	r, err := backedUpRef(versionKind(element), data)
	if err != nil {
		return fmt.Errorf("%s: %w", cr.Source, err)
	}
	m := cr.mapper(&r.arn)
	m.republish = cr.RepublishVersions
	v, ok := m.flowVersions[r.id]
	if !ok || v == nil {
		if v, err = m.newFlowVersions(element, data); err != nil {
			return fmt.Errorf("%s: %w", cr.Source, err)
		}
		m.setVersions(r.id, v)
	}
	// Which instance the backup came from decides how the flow is matched: where the list gave the flow no ARN, its
	// versions have it
	for _, c := range v.versions {
		cr.mapper(c.arn)
	}
	id, err := m.objectID(ctx, element, &v.id, v.name)
	if err != nil {
		return err
	}
	return m.restoreVersions(ctx, v, *id)
}

// restoreVersions restores v's versions and then its aliases into the target flow targetID, once: every one that
// can't be is in the error, and the rest are restored. A version whose content names another version or alias of its own
// flow waits until that's made: it's tried again after each round that made or gave up on something, the flow's current
// content being back on it between rounds, and fails once a round changes nothing.
func (m *mapper) restoreVersions(ctx context.Context, v *flowVersions, targetID string) error {
	if v.done {
		return v.err
	}
	outer := m.restoringVersions
	m.restoringVersions, v.restoring = true, true
	versions, aliases := v.versions, v.aliases
	var errs []error
	for last := false; ; {
		before := len(versions) + len(aliases)
		waiting, err := m.makeVersions(ctx, v, targetID, versions, last)
		errs = append(errs, err)
		if errors.Is(err, errNotPutBack) || ctx.Err() != nil {
			break
		}
		versions = waiting
		aliases, err = m.restoreAliases(ctx, v, targetID, aliases, waiting)
		errs = append(errs, err)
		if len(waiting) == 0 || ctx.Err() != nil {
			break
		}
		last = len(versions)+len(aliases) == before
	}
	// A restore stopped part way hasn't succeeded, whatever it did first
	v.err = errors.Join(append(errs, ctx.Err())...)
	m.restoringVersions, v.restoring, v.done = outer, false, true
	return v.err
}

// makeVersions matches each of versions, v's or those left of them, to one of the target's and makes those it doesn't
// have. It returns the ones waiting for another version or alias of the flow, which fail instead when last is set.
func (m *mapper) makeVersions(ctx context.Context, v *flowVersions, targetID string, versions []versionContent, last bool) (waiting []versionContent, err error) {
	var errs []error
	fail := func(n int64, err error) {
		v.failed[strconv.FormatInt(n, 10)] = err
		errs = append(errs, err)
	}
	var missing []versionContent
	for _, c := range versions {
		_, ok, mapped, err := m.matchVersion(ctx, v, targetID, c.number)
		switch {
		case errors.Is(err, errNotPutBack) || ctx.Err() != nil:
			return nil, err
		case errors.Is(err, errVersionCycle) && !last:
			waiting = append(waiting, c)
		case err != nil:
			fail(c.number, err)
		case !ok && mapped.content == nil:
			fail(c.number, fmt.Errorf("version %d of %s has no content in the backup", c.number, v.label()))
		case !ok:
			missing = append(missing, mapped)
		}
	}
	if len(missing) == 0 {
		return waiting, errors.Join(errs...)
	}
	failAll := func(versions []versionContent, err error) {
		for _, c := range versions {
			fail(c.number, fmt.Errorf("version %d of %s wasn't made: %w", c.number, v.label(), err))
		}
	}
	if of, err := m.currentAgain(ctx, v, missing); err != nil {
		if errors.Is(err, errNotPutBack) || ctx.Err() != nil {
			of = missing
		}
		failAll(of, err)
		// The others can still be made: directly, or by publishing them
		missing = slices.DeleteFunc(missing, func(c versionContent) bool {
			return slices.ContainsFunc(of, func(f versionContent) bool { return f.number == c.number })
		})
		if len(missing) == 0 {
			return waiting, errors.Join(errs...)
		}
	}
	// Content this restore has just published may take a moment to be what Connect gives: anything older put back
	// would undo it
	var current versionContent
	if put, ok := m.published[targetID]; ok {
		current, err = m.readBack(ctx, v, targetID, put)
	} else if current, err = v.api.describe(ctx, targetID); err == nil && current.content == nil {
		err = errors.New("no content in Connect's answer")
	}
	if err != nil {
		failAll(missing, fmt.Errorf("could not read the current content: %w", err))
		return waiting, errors.Join(errs...)
	}

	// Unset settings leave a module's as they are, so where any version or the module has some, they're set in all
	empty := func(c versionContent) bool { return sameJSON(c.settings, nil) }
	if !empty(current) || slices.ContainsFunc(missing, func(c versionContent) bool { return !empty(c) }) {
		if aws.ToString(current.settings) == "" {
			current.settings = aws.String("{}")
		}
		for i := range missing {
			if aws.ToString(missing[i].settings) == "" {
				missing[i].settings = aws.String("{}")
			}
		}
	}

	live, published := current, false
	// Whatever happens below, the current content goes back, even when the restore is cancelled
	defer func() {
		if published && (aws.ToString(live.content) != aws.ToString(current.content) || !sameVersion(live, current)) {
			err = errors.Join(err, m.putBack(context.WithoutCancel(ctx), v, targetID, current))
		}
	}()
	allowed := m.republish || m.madeNow[v.element][targetID]
	var refused error // why the current content can't be published again
	for _, c := range missing {
		if ctx.Err() != nil {
			return waiting, errors.Join(append(errs, ctx.Err())...)
		}
		if !sameVersion(live, c) {
			if !allowed {
				fail(c.number, fmt.Errorf("version %d of %s isn't in instance %s, and making it means publishing its "+
					"content on the flow for a moment: use --republish-versions to allow that", c.number, v.label(), m.target.id))
				continue
			}
			if !published && refused == nil {
				// The current content is published over itself first: what Connect refuses now (it names something
				// since deleted, say) couldn't be put back after
				if refused = v.api.publish(ctx, targetID, current); refused == nil {
					// A later round must read this back, not an old version's content Connect still gives
					m.publish(&targetID, current)
				}
			}
			if refused != nil {
				fail(c.number, fmt.Errorf("version %d of %s wasn't made: Connect refuses the flow's current content, so it "+
					"couldn't be put back after: %w", c.number, v.label(), refused))
				continue
			}
			// Unknown until it's read back: a failed call may have published it
			live, published = versionContent{}, true
			if err := v.api.publish(ctx, targetID, c); err != nil {
				fail(c.number, fmt.Errorf("could not publish version %d of %s to make it again: %w", c.number, v.label(), err))
				continue
			}
			got, err := m.readBack(ctx, v, targetID, c)
			if err != nil {
				fail(c.number, fmt.Errorf("version %d of %s wasn't made: %w", c.number, v.label(), err))
				continue
			}
			live = got
		}
		n, err := v.api.makeVersion(ctx, targetID, live.sha, c.description)
		if err == nil && aws.ToInt64(n) < 1 {
			err = errors.New("no version number in Connect's answer")
		}
		if err != nil {
			fail(c.number, fmt.Errorf("could not make version %d of %s: %w", c.number, v.label(), err))
			continue
		}
		v.numbers[c.number] = *n
		v.targetVersions = append(v.targetVersions, *n)
		v.targetContent[*n] = c
		m.logf("%s: backup version %d → made as version %d", v.label(), c.number, *n)
	}
	return waiting, errors.Join(errs...)
}

// currentAgain restores v's flow or module again, in a whole-backup restore, when its current content was restored
// naming a flow alone, in place of a version or alias made since, and is one of the missing versions' content: that
// version can then be made of it. redoStep would restore it again later, so this publishes nothing it wouldn't. When it
// fails, it also returns the missing versions that can't be made for it: those of the current content, or all of them
// where that couldn't be read or mapped to tell.
func (m *mapper) currentAgain(ctx context.Context, v *flowVersions, missing []versionContent) ([]versionContent, error) {
	if len(m.redo) == 0 {
		return nil, nil
	}
	x, err := m.sourceIndex(ctx, v.element)
	if err != nil {
		return missing, err
	}
	again := redo{v.element, x.byID[v.id].source}
	i := slices.Index(m.redo, again)
	if i < 0 {
		return nil, nil
	}
	data, err := m.read(ctx, again.source)
	if err != nil {
		return missing, err
	}
	var current struct{ Content, Settings *string }
	if err := json.Unmarshal(data, &current); err != nil {
		return missing, fmt.Errorf("%s: %w", again.source, err)
	}
	// Nothing is made for this: what the missing versions name already is, and anything else can wait for redoStep
	strict, restoring, deferred := m.strict, m.restoringVersions, m.deferred
	defer func() { m.strict, m.restoringVersions, m.deferred = strict, restoring, deferred }()
	m.strict, m.restoringVersions = true, false
	content, err := m.mapContent(ctx, current.Content)
	if errors.Is(err, ErrUnmapped) {
		return nil, nil
	}
	if err != nil {
		return missing, err
	}
	var of []versionContent
	for _, c := range missing {
		if sameVersion(c, versionContent{content: content, settings: current.Settings}) {
			of = append(of, c)
		}
	}
	if len(of) == 0 {
		return nil, nil
	}
	m.strict = false
	m.logf("%s: restored again, with the flow versions and aliases it names", v.label())
	if err := m.restoreAgain(ctx, again); err != nil {
		return of, err
	}
	m.redo = slices.Delete(m.redo, i, i+1)
	return nil, nil
}

// readBack reads the target flow's current content until it's want, just published: a version is made of whatever is
// published, so one made too soon would hold the wrong content
func (m *mapper) readBack(ctx context.Context, v *flowVersions, targetID string, want versionContent) (versionContent, error) {
	for try := 1; ; try++ {
		got, err := v.api.describe(ctx, targetID)
		// Settings published unset leave a module's as they were
		if err == nil && (sameVersion(got, want) || (want.settings == nil && sameJSON(got.content, want.content))) {
			return got, nil
		}
		if err == nil {
			err = errors.New("the content Connect gives isn't what was published")
		}
		if try >= versionTries {
			return versionContent{}, err
		}
		select {
		case <-ctx.Done():
			return versionContent{}, ctx.Err()
		case <-time.After(versionWait):
		}
	}
}

// putBack publishes the flow's current content again after versions were made of older content
func (m *mapper) putBack(ctx context.Context, v *flowVersions, targetID string, current versionContent) error {
	var err error
	for try := 1; try <= versionTries; try++ {
		if try > 1 {
			time.Sleep(versionWait)
		}
		if err = v.api.publish(ctx, targetID, current); err != nil {
			continue
		}
		if _, err = m.readBack(ctx, v, targetID, current); err == nil {
			return nil
		}
	}
	return fmt.Errorf("%s (ID %s) in instance %s is running an old version's content: %w; publish its current content "+
		"now, by restoring its file in %s/ or in Connect's flow editor: %w", v.label(), targetID, m.target.id, errNotPutBack,
		v.element, err)
}

// restoreAliases points each backed-up alias at the target's version matching the backed-up one, making an alias the
// flow doesn't have. An alias is where its flow's callers are routed, so each change is printed in a dry run. aliases
// are v's or those left of them: the ones returned are left for when their version, one of waiting, is made.
func (m *mapper) restoreAliases(ctx context.Context, v *flowVersions, targetID string, aliases []flowAlias, waiting []versionContent) (left []flowAlias, err error) {
	var errs []error
	for _, a := range aliases {
		if strings.HasPrefix(a.name, "$") {
			continue // Connect's own
		}
		if slices.ContainsFunc(waiting, func(c versionContent) bool { return c.number == a.version }) {
			left = append(left, a)
			continue
		}
		t, ok, _, err := m.matchVersion(ctx, v, targetID, a.version)
		if err != nil || !ok {
			why := fmt.Errorf("alias %q of %s not restored: its version, %d, isn't", a.name, v.label(), a.version)
			errs = append(errs, why)
			if cause := v.failed[strconv.FormatInt(a.version, 10)]; cause != nil {
				why = fmt.Errorf("%w: %w", why, cause)
			}
			v.failed[a.id] = why
			continue
		}
		have, ok, err := m.targetAlias(ctx, v, targetID, a)
		if err != nil {
			return left, errors.Join(append(errs, err)...)
		}
		want := flowAlias{id: have.id, name: a.name, description: a.description, version: t}
		switch {
		case !ok:
			id, err := v.api.makeAlias(ctx, targetID, want)
			if err == nil && aws.ToString(id) == "" {
				err = errors.New("no alias ID in Connect's answer")
			}
			if err != nil {
				v.failed[a.id] = fmt.Errorf("could not make alias %q of %s: %w", a.name, v.label(), err)
				errs = append(errs, v.failed[a.id])
				continue
			}
			want.id = *id
			v.targetAliases = append(v.targetAliases, want)
			m.logf("%s: alias %q → made, at version %d", v.label(), a.name, t)
		case have.version != t || have.name != a.name ||
			(a.description != nil && aws.ToString(a.description) != aws.ToString(have.description)):
			if err := v.api.updateAlias(ctx, targetID, want); err != nil {
				v.failed[a.id] = fmt.Errorf("could not update alias %q of %s: %w", a.name, v.label(), err)
				errs = append(errs, v.failed[a.id])
				continue
			}
			m.logf("%s: alias %q changed: version %d → %d", v.label(), a.name, have.version, t)
		default:
			m.logf("%s: alias %q unchanged, at version %d", v.label(), a.name, t)
		}
	}
	return left, errors.Join(errs...)
}

// versionsStep restores every flow's or module's versions and aliases in a whole-backup restore. One that can't be is
// passed over and named at the end, but for a flow left with old content, which stops the restore.
func (cr *ConnectRestore) versionsStep(ctx context.Context, m *mapper, kind ConnectElement) error {
	x, err := m.sourceIndex(ctx, kind)
	if err != nil {
		return err
	}
	for _, r := range x.list {
		if err := cr.restoreOne(ctx, m, kind, r.source, "", false); err != nil {
			if errors.Is(err, errNotPutBack) || ctx.Err() != nil {
				return err
			}
			m.skip(err)
		}
	}
	return nil
}

// redo is an object restored naming a flow alone, in place of a version or alias of it that wasn't restored yet
type redo struct {
	element ConnectElement
	source  string
}

// redoStep restores those objects again, now that the versions and aliases are
func (cr *ConnectRestore) redoStep(ctx context.Context, m *mapper) error {
	again := m.redo
	m.redo, m.versionsRestored = nil, true
	for _, r := range again {
		m.logf("%s %s: restored again, with the flow versions and aliases it names", elementLabel(r.element), r.source)
		if err := cr.restoreOne(ctx, m, r.element, r.source, "", false); err != nil {
			return err
		}
	}
	if len(again) > 0 && !cr.DryRun {
		cr.progressf("Restored %d objects again, with the flow versions and aliases they name", len(again))
	}
	return nil
}
