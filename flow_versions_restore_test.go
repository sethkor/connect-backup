package connect_backup

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
)

func init() { versionWait = 0 }

var goldenFlowVersions = filepath.Join(goldenBackup, "flow-versions", "example-flow.json")

// flowVersionsRestore restores the golden flow's versions and aliases into target
func flowVersionsRestore(target *fakeTarget, republish bool) ConnectRestore {
	return ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: goldenFlowVersions, Element: FlowVersions,
		ConnectSvc: target, RepublishVersions: republish}
}

// emptyVersions leaves the target's flow with no version or alias
func emptyVersions(target *fakeTarget) *fakeVersions {
	v := target.versionsOf(aws.String(targetID(testFlowID)))
	v.versions, v.aliases = nil, nil
	return v
}

func wantAliases(t *testing.T, v *fakeVersions, want map[string]int64) {
	t.Helper()
	got := map[string]int64{}
	for _, a := range v.aliases {
		got[a.name] = a.version
	}
	if len(got) != len(want) {
		t.Errorf("aliases %v, want %v", got, want)
	}
	for name, n := range want {
		if got[name] != n {
			t.Errorf("alias %s at version %d, want %d", name, got[name], n)
		}
	}
}

// goldenEdited is a copy of the golden backup with each edit, old text to new, made in the file it names
func goldenEdited(t *testing.T, edits map[string][2]string) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), testInstanceID)
	err := filepath.WalkDir(goldenBackup, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(goldenBackup, p)
		if err != nil {
			return err
		}
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(root, rel), 0o755)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if e, ok := edits[filepath.ToSlash(rel)]; ok {
			if !strings.Contains(string(data), e[0]) {
				t.Fatalf("%s has no %q", rel, e[0])
			}
			data = []byte(strings.Replace(string(data), e[0], e[1], 1))
		}
		return os.WriteFile(filepath.Join(root, rel), data, 0o600)
	})
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// TestRestoreFlowVersionsMatched checks versions the target has under other numbers are matched by content, not made
// again, and an alias is pointed at the target's number: restored twice, the second changes nothing
func TestRestoreFlowVersionsMatched(t *testing.T) {
	target := targetFrom(t, Flows)
	v := target.versionsOf(aws.String(targetID(testFlowID)))
	v.aliases = append(v.aliases, flowAlias{id: "other", name: "other", version: targetVersion2})
	for _, want := range [][]string{{"UpdateContactFlowAlias"}, nil} {
		target.writes = nil
		cr := flowVersionsRestore(target, false)
		if err := cr.Restore(context.Background()); err != nil {
			t.Fatal(err)
		}
		if got := target.writeNames(); !slices.Equal(got, want) {
			t.Fatalf("calls %q, want %q", got, want)
		}
	}
	wantAliases(t, v, map[string]int64{"live": targetVersion2, "next": targetVersion3, "other": targetVersion2})
}

// TestRestoreFlowVersionsLiveFlow checks a flow the instance already had never gets a version's old content unless
// that's asked for, and that its current content is put back when it is
func TestRestoreFlowVersionsLiveFlow(t *testing.T) {
	target := targetFrom(t, Flows)
	v := emptyVersions(target)
	cr := flowVersionsRestore(target, false)
	err := cr.Restore(context.Background())
	if err == nil || !strings.Contains(err.Error(), "--republish-versions") || !strings.Contains(err.Error(), `alias "live"`) {
		t.Errorf("Restore() = %v, want it to name --republish-versions and the alias", err)
	}
	if len(target.writes) != 0 {
		t.Fatalf("changed the instance: %q", target.writeNames())
	}

	cr = flowVersionsRestore(target, true)
	if err := cr.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	// The current content is published over itself first, and again last
	want := []string{"UpdateContactFlowContent", "UpdateContactFlowContent", "CreateContactFlowVersion", "UpdateContactFlowContent",
		"CreateContactFlowVersion", "UpdateContactFlowContent", "CreateContactFlowAlias", "CreateContactFlowAlias"}
	if got := target.writeNames(); !slices.Equal(got, want) {
		t.Errorf("calls %q, want %q", got, want)
	}
	if got := aws.ToString(v.current.content); got != testPlainContent {
		t.Errorf("the flow is left with %s, want its current content", got)
	}
	for i, n := range []int64{2, 3} {
		if got := aws.ToString(v.versions[i].content); got != testVersionContent(n) {
			t.Errorf("version %d made of %s, want the backup's version %d", i+1, got, n)
		}
	}
	wantAliases(t, v, map[string]int64{"live": 1, "next": 2})
}

// TestRestoreFlowVersionsCurrentContent checks a version whose content is what the flow has now is made without
// publishing anything, whatever its Metadata
func TestRestoreFlowVersionsCurrentContent(t *testing.T) {
	target := targetFrom(t, Flows)
	v := emptyVersions(target)
	v.current.content = aws.String(strings.TrimSuffix(testVersionContent(3), "}") + `,"Metadata":{"x":1}}`)
	cr := flowVersionsRestore(target, false)
	if err := cr.Restore(context.Background()); err == nil || strings.Contains(err.Error(), "version 3") {
		t.Errorf("Restore() = %v, want version 2 alone refused", err)
	}
	if got, want := target.writeNames(), []string{"CreateContactFlowVersion", "CreateContactFlowAlias"}; !slices.Equal(got, want) {
		t.Errorf("calls %q, want %q", got, want)
	}
	wantAliases(t, v, map[string]int64{"next": 1})
}

// TestRestoreFlowVersionsPutBack checks the current content goes back on the flow when making a version fails or the
// restore is cancelled, and that failing to put it back says so
func TestRestoreFlowVersionsPutBack(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	made := false
	for _, tt := range []struct {
		name    string
		err     func(call any) error
		wantErr error
		content string
	}{
		{"version refused", func(call any) error {
			if _, ok := call.(*connect.CreateContactFlowVersionInput); ok {
				return errBoom
			}
			return nil
		}, errBoom, testPlainContent},
		{"cancelled", func(call any) error {
			if _, ok := call.(*connect.CreateContactFlowVersionInput); ok {
				cancel()
				return ctx.Err()
			}
			return nil
		}, context.Canceled, testPlainContent},
		{"not put back", func(call any) error {
			switch in := call.(type) {
			case *connect.CreateContactFlowVersionInput:
				made = true
			case *connect.UpdateContactFlowContentInput:
				if made && aws.ToString(in.Content) == testPlainContent {
					return errBoom
				}
			}
			return nil
		}, errNotPutBack, testVersionContent(3)},
		{"current content refused", func(call any) error {
			if in, ok := call.(*connect.UpdateContactFlowContentInput); ok && aws.ToString(in.Content) == testPlainContent {
				return errBoom
			}
			return nil
		}, errBoom, testPlainContent},
		{"cancelled during the put-back", func(call any) error {
			if in, ok := call.(*connect.UpdateContactFlowContentInput); ok && aws.ToString(in.Content) == testVersionContent(3) {
				cancel2()
			}
			return nil
		}, context.Canceled, testPlainContent},
	} {
		t.Run(tt.name, func(t *testing.T) {
			target := targetFrom(t, Flows)
			v := emptyVersions(target)
			runCtx := context.Background()
			target.versionErr = tt.err
			if tt.name == "cancelled" {
				runCtx = ctx
			}
			if tt.name == "cancelled during the put-back" {
				runCtx = ctx2
			}
			cr := flowVersionsRestore(target, true)
			if err := cr.Restore(runCtx); !errors.Is(err, tt.wantErr) {
				t.Errorf("Restore() = %v, want it to wrap %v", err, tt.wantErr)
			}
			if got := aws.ToString(v.current.content); got != tt.content {
				t.Errorf("the flow is left with %s, want %s", got, tt.content)
			}
			if len(v.aliases) != 0 {
				t.Errorf("aliases made: %v", v.aliases)
			}
		})
	}
}

// TestRestoreFlowVersionsDryRun prints an alias's change of version, and changes nothing
func TestRestoreFlowVersionsDryRun(t *testing.T) {
	target := targetFrom(t, Flows)
	var out bytes.Buffer
	cr := flowVersionsRestore(target, false)
	cr.DryRun, cr.Out = true, &out
	if err := cr.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`alias "live" changed: version 7 → 5`, "would call UpdateContactFlowAlias ",
		`alias "next" unchanged, at version 7`} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("dry run output has no %q:\n%s", want, out.String())
		}
	}
	if len(target.writes) != 0 {
		t.Errorf("changed the instance: %q", target.writeNames())
	}
}

// TestMapQualifiedFlow maps a reference to a flow's version or alias to the target's own number or alias ID, and
// refuses one the backup doesn't hold
func TestMapQualifiedFlow(t *testing.T) {
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: filepath.Join(goldenBackup, "flows", "x.json"),
		ConnectSvc: targetFrom(t, Flows)}
	m := cr.mapper(aws.String(testInstanceArn))
	for q, want := range map[string]string{"$LATEST": "$LATEST", testAliasID: targetAliasID, "2": "5", "3": "7"} {
		content := `"` + testInstanceArn + "/contact-flow/" + testFlowID + ":" + q + `"`
		got, err := m.mapContent(context.Background(), &content)
		if err != nil {
			t.Errorf("%s: %v", q, err)
			continue
		}
		if want := `"` + targetInstanceArn + "/contact-flow/" + targetID(testFlowID) + ":" + want + `"`; *got != want {
			t.Errorf("%s mapped to %s, want %s", q, *got, want)
		}
	}
	if _, err := m.refID(context.Background(), Flows, aws.String(testFlowID+":9"), ""); !errors.Is(err, ErrUnmapped) {
		t.Errorf("a version the backup hasn't: %v, want ErrUnmapped", err)
	}
}

// aliasedQueue is an edit of the golden queue that makes its outbound flow the flow's alias live
var aliasedQueue = [2]string{`"OutboundFlowId":"` + testFlowID + `"`, `"OutboundFlowId":"` + testFlowID + ":" + testAliasID + `"`}

// lastOutboundFlow is the outbound flow the last call to set one gave the queue
func lastOutboundFlow(target *fakeTarget) string {
	flow := ""
	for _, w := range target.writes {
		if in, ok := w.(*connect.UpdateQueueOutboundCallerConfigInput); ok {
			flow = aws.ToString(in.OutboundCallerConfig.OutboundFlowId)
		}
	}
	return flow
}

// TestRestoreBackupAliasedQueue checks a queue naming a flow's alias ends up naming the alias a whole-backup restore
// made, though queues are restored before it; and that when the alias can't be made, the restore is refused before
// anything changes
func TestRestoreBackupAliasedQueue(t *testing.T) {
	root := goldenEdited(t, map[string][2]string{"queues/example-queue.json": aliasedQueue})
	target := targetFrom(t, notRestorable...)
	target.objects[HoursOfOperation] = targetChildHours()
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: root, ConnectSvc: target, CreateMissing: true}
	if err := cr.RestoreBackup(context.Background()); err != nil {
		t.Fatal(err)
	}
	flow, alias, _ := strings.Cut(lastOutboundFlow(target), ":")
	v := target.versionsOf(&flow)
	if i := slices.IndexFunc(v.aliases, func(a flowAlias) bool { return a.name == "live" }); i < 0 || v.aliases[i].id != alias {
		t.Errorf("the queue's outbound flow is %s:%s, want the alias made, of %v", flow, alias, v.aliases)
	}
	// The queue it names is the one made
	if got := aws.ToString(v.current.content); !strings.Contains(got, targetInstanceArn+"/queue/22222222-") ||
		strings.Contains(got, sourceIDPrefix) {
		t.Errorf("the flow made is left with %s, want the backup's current content, naming the target's objects", got)
	}

	target = targetFrom(t, append(slices.Clone(restorable), notRestorable...)...)
	emptyVersions(target)
	cr = ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: root, ConnectSvc: target}
	if err := cr.RestoreBackup(context.Background()); !errors.Is(err, ErrUnmapped) || !strings.Contains(err.Error(), "--republish-versions") {
		t.Errorf("RestoreBackup() = %v, want ErrUnmapped naming --republish-versions", err)
	}
	if len(target.writes) != 0 {
		t.Errorf("changed the instance: %q", target.writeNames())
	}
}

// TestRestoreBackupVersionCycle checks a version whose content names its own flow's alias, which can't be made first,
// is reported, with what names it restored naming the flow alone
func TestRestoreBackupVersionCycle(t *testing.T) {
	self := testInstanceArn + "/contact-flow/" + testFlowID + ":" + testAliasID
	root := goldenEdited(t, map[string][2]string{
		"queues/example-queue.json":       aliasedQueue,
		"flow-versions/example-flow.json": {`\"StartAction\":\"v2\"`, `\"StartAction\":\"` + self + `\"`},
	})
	target := targetFrom(t, notRestorable...)
	target.objects[HoursOfOperation] = targetChildHours()
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: root, ConnectSvc: target, CreateMissing: true}
	if err := cr.RestoreBackup(context.Background()); !errors.Is(err, ErrSkipped) || !strings.Contains(err.Error(), errVersionCycle.Error()) {
		t.Fatalf("RestoreBackup() = %v, want ErrSkipped naming the loop", err)
	}
	flow := lastOutboundFlow(target)
	if strings.Contains(flow, ":") {
		t.Errorf("the queue's outbound flow is %s, want the flow alone", flow)
	}
	wantAliases(t, target.versionsOf(&flow), map[string]int64{"next": 1})
}

// TestRestoreModuleVersionsSettings checks a module with no settings has none again after a version with some is made
func TestRestoreModuleVersionsSettings(t *testing.T) {
	root := goldenEdited(t, map[string][2]string{"flow-module-versions/example-module.json": {`"Settings":"{}"`,
		`"Settings":"{\"x\":1}"`}})
	target := targetFrom(t, FlowModules)
	v := target.versionsOf(aws.String(targetID(testModuleID)))
	v.versions, v.aliases = nil, nil
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Element: FlowModuleVersions, ConnectSvc: target,
		Source: filepath.Join(root, "flow-module-versions", "example-module.json"), RepublishVersions: true}
	if err := cr.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := aws.ToString(v.versions[0].settings); got != `{"x":1}` {
		t.Errorf("the version was made with settings %s, want the backup's", got)
	}
	if c, s := aws.ToString(v.current.content), aws.ToString(v.current.settings); c != testPlainContent || s != "{}" {
		t.Errorf("the module is left with content %s and settings %s, want its own and none", c, s)
	}
	wantAliases(t, v, map[string]int64{"live": 1})
}

// TestRestoreFlowVersionsStale checks a version isn't made while Connect still gives the content before it
func TestRestoreFlowVersionsStale(t *testing.T) {
	target := targetFrom(t, Flows)
	v := emptyVersions(target)
	target.staleReads = 2
	cr := flowVersionsRestore(target, true)
	if err := cr.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	for i, n := range []int64{2, 3} {
		if got := aws.ToString(v.versions[i].content); got != testVersionContent(n) {
			t.Errorf("version %d made of %s, want the backup's version %d", i+1, got, n)
		}
	}
}

// TestRestoreBackupVersionNeedsAnother checks a module's version whose content names a flow's alias is made after that
// alias, though modules' versions are restored first
func TestRestoreBackupVersionNeedsAnother(t *testing.T) {
	root := goldenEdited(t, map[string][2]string{"flow-module-versions/example-module.json": {`\"StartAction\":\"v2\"`,
		`\"StartAction\":\"` + testInstanceArn + "/contact-flow/" + testFlowID + ":" + testAliasID + `\"`}})
	target := targetFrom(t, notRestorable...)
	target.objects[HoursOfOperation] = targetChildHours()
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: root, ConnectSvc: target, CreateMissing: true}
	if err := cr.RestoreBackup(context.Background()); err != nil {
		t.Fatal(err)
	}
	var alias, content string
	for _, v := range target.flows {
		for _, a := range v.aliases {
			if a.name == "live" && len(v.versions) == 2 {
				alias = a.id
			}
		}
		if len(v.versions) == 1 {
			content = aws.ToString(v.versions[0].content)
		}
	}
	if alias == "" || !strings.Contains(content, ":"+alias+`"`) {
		t.Errorf("the module's version holds %s, want the alias made, %q", content, alias)
	}
}

// TestRestoreBackupMixedFailures checks a queue naming an alias that only needs --republish-versions still refuses the
// restore, where another version of the same flow can never be made
func TestRestoreBackupMixedFailures(t *testing.T) {
	self := testInstanceArn + "/contact-flow/" + testFlowID + ":" + testAliasID
	next := [2]string{aliasedQueue[0], strings.Replace(aliasedQueue[1], testAliasID, testNextAliasID, 1)}
	root := goldenEdited(t, map[string][2]string{
		"queues/example-queue.json":       next,
		"flow-versions/example-flow.json": {`\"StartAction\":\"v2\"`, `\"StartAction\":\"` + self + `\"`},
	})
	target := targetFrom(t, append(slices.Clone(restorable), notRestorable...)...)
	emptyVersions(target)
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: root, ConnectSvc: target}
	if err := cr.RestoreBackup(context.Background()); !errors.Is(err, ErrUnmapped) || errors.Is(err, errVersionCycle) {
		t.Errorf("RestoreBackup() = %v, want ErrUnmapped for the alias next alone", err)
	}
	if len(target.writes) != 0 {
		t.Errorf("changed the instance: %q", target.writeNames())
	}
}

// TestRestoreFlowVersionsNamingOwn checks a version whose content names another version of its own flow, or an alias of
// one, is made after it, with the current content back on the flow in between, and matched when restored again; and that
// where the other can't be made, both say why
func TestRestoreFlowVersionsNamingOwn(t *testing.T) {
	for name, q := range map[string]string{"version": "2", "alias": testAliasID} {
		t.Run(name, func(t *testing.T) {
			root := goldenEdited(t, map[string][2]string{"flow-versions/example-flow.json": {`\"StartAction\":\"v3\"`,
				`\"StartAction\":\"` + testInstanceArn + "/contact-flow/" + testFlowID + ":" + q + `\"`}})
			target := targetFrom(t, Flows)
			v := emptyVersions(target)
			restore := func(republish bool) error {
				target.writes = nil
				cr := flowVersionsRestore(target, republish)
				cr.Source = filepath.Join(root, "flow-versions", "example-flow.json")
				return cr.Restore(context.Background())
			}

			err := restore(false)
			if err == nil || !strings.Contains(err.Error(), "--republish-versions") || errors.Is(err, errVersionCycle) {
				t.Errorf("Restore() = %v, want it to name --republish-versions, and no loop", err)
			}
			if len(target.writes) != 0 {
				t.Fatalf("changed the instance: %q", target.writeNames())
			}

			if err := restore(true); err != nil {
				t.Fatal(err)
			}
			round := []string{"UpdateContactFlowContent", "UpdateContactFlowContent", "CreateContactFlowVersion",
				"UpdateContactFlowContent", "CreateContactFlowAlias"}
			if got, want := target.writeNames(), append(slices.Clone(round), round...); !slices.Equal(got, want) {
				t.Errorf("calls %q, want %q", got, want)
			}
			if got := aws.ToString(v.current.content); got != testPlainContent {
				t.Errorf("the flow is left with %s, want its current content", got)
			}
			wantAliases(t, v, map[string]int64{"live": 1, "next": 2})
			want := "1"
			if name == "alias" {
				want = v.aliases[0].id
			}
			want = targetInstanceArn + "/contact-flow/" + targetID(testFlowID) + ":" + want + `"`
			if got := aws.ToString(v.versions[1].content); !strings.Contains(got, want) {
				t.Errorf("version 2 made of %s, want it to name %s", got, want)
			}

			if err := restore(false); err != nil {
				t.Errorf("restored again: %v", err)
			}
			if len(target.writes) != 0 {
				t.Errorf("restored again: changed the instance: %q", target.writeNames())
			}
		})
	}
}

// naming is the golden backup with the flow's version 3 naming its own version or alias q, and other edits
func naming(t *testing.T, q string, edits map[string][2]string) string {
	t.Helper()
	all := map[string][2]string{"flow-versions/example-flow.json": {`\"StartAction\":\"v3\"`,
		`\"StartAction\":\"` + testInstanceArn + "/contact-flow/" + testFlowID + ":" + q + `\"`}}
	for f, e := range edits {
		all[f] = e
	}
	return goldenEdited(t, all)
}

// TestRestoreFlowVersionsNamingOwnSameInstance checks that in the flow the backup came from too, a version naming
// another that was deleted and is made again names it as made, and one naming a version still there is unchanged
func TestRestoreFlowVersionsNamingOwnSameInstance(t *testing.T) {
	for _, tt := range []struct {
		name, q  string
		have     versionContent
		version2 string // the number version 2 has after
	}{
		{"version made again", "2", versionContent{number: 4, content: aws.String(testVersionContent(4))}, "5"},
		{"alias made again", testAliasID, versionContent{number: 4, content: aws.String(testVersionContent(4))}, "5"},
		{"version kept", "2", versionContent{number: 2, content: aws.String(testVersionContent(2))}, "2"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			target := targetFrom(t)
			v := target.versionsOf(aws.String(testFlowID))
			v.versions, v.aliases = []versionContent{tt.have}, nil
			restore := func(republish bool) {
				t.Helper()
				target.writes = nil
				cr := flowVersionsRestore(target, republish)
				cr.ConnectInstanceId = aws.String(testInstanceID)
				cr.Source = filepath.Join(naming(t, tt.q, nil), "flow-versions", "example-flow.json")
				if err := cr.Restore(context.Background()); err != nil {
					t.Fatal(err)
				}
			}
			restore(true)
			want := tt.version2
			if tt.q == testAliasID {
				want = v.aliases[0].id
			}
			want = testInstanceArn + "/contact-flow/" + testFlowID + ":" + want + `"`
			if got := aws.ToString(v.versions[len(v.versions)-1].content); !strings.Contains(got, want) {
				t.Errorf("version 3 made of %s, want it to name %s", got, want)
			}
			if got := aws.ToString(v.current.content); got != testPlainContent {
				t.Errorf("the flow is left with %s, want its current content", got)
			}
			restore(false)
			if len(target.writes) != 0 {
				t.Errorf("restored again: changed the instance: %q", target.writeNames())
			}
		})
	}
}

// staleAfterAlias gives the content before the current once, after each alias is made: between two rounds
type staleAfterAlias struct{ *fakeTarget }

func (f staleAfterAlias) CreateContactFlowAlias(ctx context.Context, in *connect.CreateContactFlowAliasInput, opts ...func(*connect.Options)) (*connect.CreateContactFlowAliasOutput, error) {
	f.versionsOf(in.ContactFlowId).stale = 1
	return f.fakeTarget.CreateContactFlowAlias(ctx, in, opts...)
}

// TestRestoreFlowVersionsStaleRound checks an old version's content, which Connect still gives as a second round
// starts, isn't taken for the flow's current content and left on it
func TestRestoreFlowVersionsStaleRound(t *testing.T) {
	target := targetFrom(t, Flows)
	v := emptyVersions(target)
	cr := flowVersionsRestore(target, true)
	cr.ConnectSvc = staleAfterAlias{target}
	cr.Source = filepath.Join(naming(t, "2", nil), "flow-versions", "example-flow.json")
	if err := cr.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := aws.ToString(v.current.content); got != testPlainContent {
		t.Errorf("the flow is left with %s, want its current content", got)
	}
	wantAliases(t, v, map[string]int64{"live": 1, "next": 2})
}

// TestRestoreFlowVersionsSecondRoundFails checks a restore cancelled in its second round puts the current content back,
// and that one that can't put it back then says so
func TestRestoreFlowVersionsSecondRoundFails(t *testing.T) {
	for _, tt := range []struct {
		name     string
		cancel   bool
		wantErr  error
		versions int
	}{
		{"cancelled", true, context.Canceled, 1},
		{"not put back", false, errNotPutBack, 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			target := targetFrom(t, Flows)
			v := emptyVersions(target)
			made := 0
			target.versionErr = func(call any) error {
				switch in := call.(type) {
				case *connect.CreateContactFlowVersionInput:
					if made++; made == 2 && tt.cancel {
						cancel()
						return ctx.Err()
					}
				case *connect.UpdateContactFlowContentInput:
					if made == 2 && !tt.cancel && aws.ToString(in.Content) == testPlainContent {
						return errBoom
					}
				}
				return nil
			}
			cr := flowVersionsRestore(target, true)
			cr.Source = filepath.Join(naming(t, "2", nil), "flow-versions", "example-flow.json")
			if err := cr.Restore(ctx); !errors.Is(err, tt.wantErr) {
				t.Errorf("Restore() = %v, want it to wrap %v", err, tt.wantErr)
			}
			if got := aws.ToString(v.current.content); (got == testPlainContent) != tt.cancel {
				t.Errorf("the flow is left with %s", got)
			}
			if len(v.versions) != tt.versions {
				t.Errorf("%d versions made, want %d", len(v.versions), tt.versions)
			}
			wantAliases(t, v, map[string]int64{"live": 1})
		})
	}
}

// unreadable fails to describe a flow's current content
type unreadable struct{ *fakeTarget }

func (f unreadable) DescribeContactFlow(ctx context.Context, in *connect.DescribeContactFlowInput, opts ...func(*connect.Options)) (*connect.DescribeContactFlowOutput, error) {
	if !strings.Contains(aws.ToString(in.ContactFlowId), ":") {
		return nil, errBoom
	}
	return f.fakeTarget.DescribeContactFlow(ctx, in, opts...)
}

// TestRestoreFlowVersionsUnreadable checks that where the current content can't be read, a version waiting for one that
// so wasn't made fails for that, not as a loop
func TestRestoreFlowVersionsUnreadable(t *testing.T) {
	target := targetFrom(t, Flows)
	emptyVersions(target)
	cr := flowVersionsRestore(target, true)
	cr.ConnectSvc = unreadable{target}
	cr.Source = filepath.Join(naming(t, "2", nil), "flow-versions", "example-flow.json")
	err := cr.Restore(context.Background())
	if !errors.Is(err, errBoom) || errors.Is(err, errVersionCycle) {
		t.Errorf("Restore() = %v, want it to wrap %v, and no loop", err, errBoom)
	}
	if len(target.writes) != 0 {
		t.Errorf("changed the instance: %q", target.writeNames())
	}
}

// TestRestoreBackupChainedVersion checks a queue naming an alias whose version names another that only needs
// --republish-versions refuses the whole-backup restore, saying so, before anything changes
func TestRestoreBackupChainedVersion(t *testing.T) {
	root := naming(t, "2", map[string][2]string{"queues/example-queue.json": {aliasedQueue[0],
		strings.Replace(aliasedQueue[1], testAliasID, testNextAliasID, 1)}})
	target := targetFrom(t, append(slices.Clone(restorable), notRestorable...)...)
	emptyVersions(target)
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: root, ConnectSvc: target}
	err := cr.RestoreBackup(context.Background())
	if !errors.Is(err, ErrUnmapped) || errors.Is(err, errVersionCycle) || !strings.Contains(err.Error(), "--republish-versions") {
		t.Errorf("RestoreBackup() = %v, want ErrUnmapped naming --republish-versions, and no loop", err)
	}
	if len(target.writes) != 0 {
		t.Errorf("changed the instance: %q", target.writeNames())
	}
}

// TestRestoreFlowVersionsMutual checks two versions that name each other fail, naming the loop, and the flow isn't
// touched
func TestRestoreFlowVersionsMutual(t *testing.T) {
	self := testInstanceArn + "/contact-flow/" + testFlowID
	root := goldenEdited(t, map[string][2]string{"flow-versions/example-flow.json": {`\"StartAction\":\"v3\"`,
		`\"StartAction\":\"` + self + `:2\"`}})
	file := filepath.Join(root, "flow-versions", "example-flow.json")
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	data = bytes.Replace(data, []byte(`\"StartAction\":\"v2\"`), []byte(`\"StartAction\":\"`+self+`:3\"`), 1)
	if err := os.WriteFile(file, data, 0o600); err != nil {
		t.Fatal(err)
	}
	target := targetFrom(t, Flows)
	emptyVersions(target)
	cr := flowVersionsRestore(target, true)
	cr.Source = file
	if err := cr.Restore(context.Background()); !errors.Is(err, errVersionCycle) {
		t.Errorf("Restore() = %v, want it to wrap %v", err, errVersionCycle)
	}
	if len(target.writes) != 0 {
		t.Errorf("changed the instance: %q", target.writeNames())
	}
}

// TestRestoreBackupCurrentNamesAlias checks a version that is a module's current content, which names a flow's alias made
// later in the same restore, is made without publishing anything the restore wouldn't have: the current content is
// published naming the flow alone, then once more naming the alias
func TestRestoreBackupCurrentNamesAlias(t *testing.T) {
	alias := testInstanceArn + "/contact-flow/" + testFlowID + ":" + testAliasID
	root := goldenEdited(t, map[string][2]string{
		"flows-module/example-module.json":         {`\"Actions\":[]`, `\"StartAction\":\"` + alias + `\",\"Actions\":[]`},
		"flow-module-versions/example-module.json": {`\"StartAction\":\"v2\"`, `\"StartAction\":\"` + alias + `\"`},
	})
	target := targetFrom(t, append(slices.Clone(restorable), notRestorable...)...)
	flow := target.versionsOf(aws.String(targetID(testFlowID)))
	flow.aliases = nil
	module := target.versionsOf(aws.String(targetID(testModuleID)))
	module.versions, module.aliases = nil, nil
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: root, ConnectSvc: target}
	if err := cr.RestoreBackup(context.Background()); err != nil {
		t.Fatal(err)
	}
	var contents []string
	for _, w := range target.writes {
		if in, ok := w.(*connect.UpdateContactFlowModuleContentInput); ok {
			contents = append(contents, aws.ToString(in.Content))
		}
	}
	i := slices.IndexFunc(flow.aliases, func(a flowAlias) bool { return a.name == "live" })
	if i < 0 || len(module.versions) != 1 {
		t.Fatalf("flow aliases %v and %d module versions, want live and 1", flow.aliases, len(module.versions))
	}
	mapped := targetInstanceArn + "/contact-flow/" + targetID(testFlowID)
	if len(contents) != 2 || !strings.Contains(contents[0], mapped+`"`) || !strings.Contains(contents[1], mapped+":"+flow.aliases[i].id+`"`) {
		t.Errorf("published %q on the module, want it naming the flow, then the alias %s", contents, flow.aliases[i].id)
	}
	if got := aws.ToString(module.versions[0].content); len(contents) == 2 && got != contents[1] {
		t.Errorf("the version was made of %s, want %s", got, contents[1])
	}
	wantAliases(t, module, map[string]int64{"live": 1})
}

// TestRestoreBackupCurrentAgainRefused checks a module whose current content Connect refuses once it names the alias
// made has no version made of it, and that the restore says why
func TestRestoreBackupCurrentAgainRefused(t *testing.T) {
	alias := testInstanceArn + "/contact-flow/" + testFlowID + ":" + testAliasID
	root := goldenEdited(t, map[string][2]string{
		"flows-module/example-module.json":         {`\"Actions\":[]`, `\"StartAction\":\"` + alias + `\",\"Actions\":[]`},
		"flow-module-versions/example-module.json": {`\"StartAction\":\"v2\"`, `\"StartAction\":\"` + alias + `\"`},
	})
	target := targetFrom(t, append(slices.Clone(restorable), notRestorable...)...)
	target.versionsOf(aws.String(targetID(testFlowID))).aliases = nil
	module := target.versionsOf(aws.String(targetID(testModuleID)))
	module.versions, module.aliases = nil, nil
	target.versionErr = func(call any) error {
		in, ok := call.(*connect.UpdateContactFlowModuleContentInput)
		if ok && strings.Contains(aws.ToString(in.Content), targetID(testFlowID)+":") {
			return errBoom
		}
		return nil
	}
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: root, ConnectSvc: target}
	if err := cr.RestoreBackup(context.Background()); !errors.Is(err, errBoom) {
		t.Errorf("RestoreBackup() = %v, want it to wrap %v", err, errBoom)
	}
	if len(module.versions) != 0 || len(module.aliases) != 0 {
		t.Errorf("module versions %v and aliases %v made, want none", module.versions, module.aliases)
	}
}

// TestRestoreBackupCurrentAgainRefusedOthersMade checks that where a module's current content is refused once it names the
// alias made, only the version of that content isn't made: another is, and the current content is put back after
func TestRestoreBackupCurrentAgainRefusedOthersMade(t *testing.T) {
	alias := testInstanceArn + "/contact-flow/" + testFlowID + ":" + testAliasID
	root := goldenEdited(t, map[string][2]string{
		"flows-module/example-module.json":         {`\"Actions\":[]`, `\"StartAction\":\"` + alias + `\",\"Actions\":[]`},
		"flow-module-versions/example-module.json": {`\"StartAction\":\"v2\"`, `\"StartAction\":\"` + alias + `\"`},
	})
	file := filepath.Join(root, "flow-module-versions", "example-module.json")
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	data = bytes.Replace(data, []byte(`"Versions":[`), []byte(`"Versions":[{"Content":"{\"Version\":\"2019-10-30\",`+
		`\"StartAction\":\"v1\",\"Actions\":[]}","Id":"`+testModuleID+`","Name":"example-module","Settings":"{}","Version":1},`), 1)
	if err := os.WriteFile(file, data, 0o600); err != nil {
		t.Fatal(err)
	}
	target := targetFrom(t, append(slices.Clone(restorable), notRestorable...)...)
	target.versionsOf(aws.String(targetID(testFlowID))).aliases = nil
	module := target.versionsOf(aws.String(targetID(testModuleID)))
	module.versions, module.aliases = nil, nil
	target.versionErr = func(call any) error {
		in, ok := call.(*connect.UpdateContactFlowModuleContentInput)
		if ok && strings.Contains(aws.ToString(in.Content), targetID(testFlowID)+":") {
			return errBoom
		}
		return nil
	}
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: root,
		ConnectSvc: target, RepublishVersions: true}
	if err := cr.RestoreBackup(context.Background()); !errors.Is(err, errBoom) {
		t.Errorf("RestoreBackup() = %v, want it to wrap %v", err, errBoom)
	}
	if len(module.versions) != 1 || !strings.Contains(aws.ToString(module.versions[0].content), `"v1"`) || len(module.aliases) != 0 {
		t.Errorf("module versions %v and aliases %v made, want version 1's content alone, and no alias", module.versions,
			module.aliases)
	}
	if got := aws.ToString(module.current.content); !strings.Contains(got, targetID(testFlowID)+`"`) {
		t.Errorf("the module is left with %s, want its current content, naming the flow alone", got)
	}
}
