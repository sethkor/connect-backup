package connect_backup

import (
	"bytes"
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// backUpSecurityProfile backs src up to a folder and returns its security profile's file
func backUpSecurityProfile(t *testing.T, src *fakeConnect) string {
	t.Helper()
	base := t.TempDir()
	cb := ConnectBackup{
		Svc:             src,
		TheWriter:       &FileWriter{BasePath: base},
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
	}
	if err := cb.Backup(context.Background()); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(base, testInstanceID, string(SecurityProfiles), "example-security-profile.json")
}

// TestBackupSecurityProfileReadsBack backs up the fake instance's security profile and reads its file back: it holds
// the profile as Connect described it and every page of what it allows, so a restore will have it all
func TestBackupSecurityProfileReadsBack(t *testing.T) {
	data, err := os.ReadFile(backUpSecurityProfile(t, &fakeConnect{}))
	if err != nil {
		t.Fatal(err)
	}
	var got securityProfileBackup
	if err := decodeBackup(data, &got); err != nil {
		t.Fatal(err)
	}

	src := testSecurityProfile()
	want := securityProfileBackup{
		SecurityProfile:    src.profile,
		Permissions:        joinPages(src.permissionPages),
		Applications:       joinPages(src.applicationPages),
		AllowedFlowModules: joinPages(src.flowModulePages),
		AllowedAIAgents:    joinPages(src.aiAgentPages),
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("security profile read back\ngot:  %s\nwant: %s", dump(reflect.ValueOf(got)), dump(reflect.ValueOf(want)))
	}
	// The permissions and applications come in two pages each, so the backup followed NextToken for both
	if len(want.Permissions) != 3 || len(want.Applications) != 2 || len(want.AllowedAIAgents) != 1 {
		t.Errorf("fixture: %d permissions, %d applications, %d AI agents, want 3, 2 and 1", len(want.Permissions),
			len(want.Applications), len(want.AllowedAIAgents))
	}
}

// TestBackupSecurityProfileEmptyLists checks a profile that allows nothing is written with every list as "[]", so a
// restore can tell it from a file that left a list out
func TestBackupSecurityProfileEmptyLists(t *testing.T) {
	data, err := os.ReadFile(backUpSecurityProfile(t, &fakeConnect{securityProfile: emptySecurityProfile()}))
	if err != nil {
		t.Fatal(err)
	}
	for _, list := range []string{"Permissions", "Applications", "AllowedFlowModules", "AllowedAIAgents"} {
		if !strings.Contains(string(data), `"`+list+`":[]`) {
			t.Errorf("no empty %s in %s", list, data)
		}
	}
}

// TestBackupSecurityProfileNoAnswer checks a describe that answers without a profile fails that profile, counted as
// failed and written nowhere, and the backup goes on with everything else
func TestBackupSecurityProfileNoAnswer(t *testing.T) {
	out := t.TempDir()
	cb := ConnectBackup{
		Svc:             &fakeConnect{noSecurityProfile: true},
		TheWriter:       &FileWriter{BasePath: out},
		RawFlow:         true,
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
		tally:           newTally(),
	}
	if err := cb.Backup(context.Background()); err == nil {
		t.Fatal("Backup() = nil, want the profile's failure")
	}
	if cb.tally.failed[SecurityProfiles] != 1 || cb.tally.skipped[SecurityProfiles] != 0 {
		t.Errorf("security profiles: %d failed, %d skipped, want 1 and 0",
			cb.tally.failed[SecurityProfiles], cb.tally.skipped[SecurityProfiles])
	}
	if got, want := listFiles(t, out), goldenWithout(t, "security-profiles/"); !slices.Equal(got, want) {
		t.Errorf("files written\ngot:  %q\nwant: %q", got, want)
	}
}

// restoreSecurityProfileInto restores source in place into dst and returns the calls it made
func restoreSecurityProfileInto(t *testing.T, dst *fakeConnect, source string) []interface{} {
	t.Helper()
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: source, Element: SecurityProfiles,
		ConnectSvc: dst}
	if err := cr.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	return dst.calls
}

// TestRestoreSecurityProfileUnchanged restores a profile over one that matches it, its lists in another order: nothing
// is written
func TestRestoreSecurityProfileUnchanged(t *testing.T) {
	source := backUpSecurityProfile(t, &fakeConnect{})
	same := testSecurityProfile()
	same.permissionPages = [][]string{{"AccessMetrics"}, {"OutboundCallAccess", "BasicAgentAccess"}}
	same.applicationPages = [][]types.Application{joinPages(same.applicationPages)}
	slices.Reverse(same.applicationPages[0])
	if calls := restoreSecurityProfileInto(t, &fakeConnect{securityProfile: same}, source); len(calls) != 0 {
		t.Errorf("calls %s, want none", describeCalls(calls))
	}
}

// TestRestoreSecurityProfileOnlyWhatDiffers restores the default profile over one that allows nothing: every setting
// the backup holds is sent, and a list empty in both (hierarchy restrictions) isn't
func TestRestoreSecurityProfileOnlyWhatDiffers(t *testing.T) {
	source := backUpSecurityProfile(t, &fakeConnect{})
	calls := restoreSecurityProfileInto(t, &fakeConnect{securityProfile: emptySecurityProfile()}, source)
	src := testSecurityProfile()
	p := src.profile
	want := []interface{}{&connect.UpdateSecurityProfileInput{
		InstanceId: aws.String(testInstanceID), SecurityProfileId: aws.String(testSecProfileID),
		Description: p.Description, AllowedAccessControlTags: p.AllowedAccessControlTags,
		Permissions: joinPages(src.permissionPages), Applications: joinPages(src.applicationPages),
		AllowedFlowModules: joinPages(src.flowModulePages), AllowedAIAgents: joinPages(src.aiAgentPages),
		TagRestrictedResources: p.TagRestrictedResources,
	}}
	if !reflect.DeepEqual(calls, want) {
		t.Errorf("calls differ\ngot:  %s\nwant: %s", describeCalls(calls), describeCalls(want))
	}
}

// TestRestoreSecurityProfileClearsLists restores a profile that allows nothing over the default one: each list and the
// access control tags are sent empty, clearing them, and the description, which the backup doesn't hold, isn't sent
func TestRestoreSecurityProfileClearsLists(t *testing.T) {
	source := backUpSecurityProfile(t, &fakeConnect{securityProfile: emptySecurityProfile()})
	calls := restoreSecurityProfileInto(t, &fakeConnect{}, source)
	want := []interface{}{&connect.UpdateSecurityProfileInput{
		InstanceId: aws.String(testInstanceID), SecurityProfileId: aws.String(testSecProfileID),
		AllowedAccessControlTags: map[string]string{}, Permissions: []string{}, Applications: []types.Application{},
		AllowedFlowModules: []types.FlowModule{}, AllowedAIAgents: []types.AIAgent{}, TagRestrictedResources: []string{},
	}}
	if !reflect.DeepEqual(calls, want) {
		t.Errorf("calls differ\ngot:  %s\nwant: %s", describeCalls(calls), describeCalls(want))
	}
	// An empty list must reach Connect as [], not be left out (which would leave the list as it is)
	if in, ok := calls[0].(*connect.UpdateSecurityProfileInput); !ok || in.Permissions == nil || in.AllowedAIAgents == nil {
		t.Errorf("empty lists sent as nil: %s", describeCalls(calls))
	}
}

// TestRestoreSecurityProfileAWSManaged leaves a profile AWS manages as it is, and doesn't copy it with --create
func TestRestoreSecurityProfileAWSManaged(t *testing.T) {
	managed := emptySecurityProfile()
	managed.profile.Type = types.SecurityProfileTypeAwsManaged
	managed.profile.Description = aws.String("managed by AWS")
	source := backUpSecurityProfile(t, &fakeConnect{securityProfile: managed})
	for _, newName := range []string{"", "example-copy"} {
		dst := &fakeConnect{}
		cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: source, Element: SecurityProfiles,
			NewName: newName, ConnectSvc: dst}
		if err := cr.Restore(context.Background()); err != nil {
			t.Errorf("--create %q: %v", newName, err)
		}
		if len(dst.calls) != 0 {
			t.Errorf("--create %q: calls %s, want none", newName, describeCalls(dst.calls))
		}
	}
}

// TestRestoreSecurityProfileRefusesPartialFile refuses a file missing any of the lists before any call: restoring it
// would clear what the profile allows
func TestRestoreSecurityProfileRefusesPartialFile(t *testing.T) {
	source := filepath.Join(t.TempDir(), "example-security-profile.json")
	if err := os.WriteFile(source, []byte(`{"SecurityProfile":{"Id":"`+testSecProfileID+`","SecurityProfileName":"x"},`+
		`"Permissions":[],"Applications":[],"AllowedFlowModules":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	dst := &fakeConnect{}
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: source, Element: SecurityProfiles,
		ConnectSvc: dst}
	if err := cr.Restore(context.Background()); err == nil || !strings.Contains(err.Error(), "AllowedAIAgents") {
		t.Errorf("Restore() = %v, want it refused, naming the lists", err)
	}
	if len(dst.calls) != 0 {
		t.Errorf("calls %s, want none", describeCalls(dst.calls))
	}
}

// TestRestoreSecurityProfileUpdateFails reports a failed update, and puts no tags on a profile it didn't restore
func TestRestoreSecurityProfileUpdateFails(t *testing.T) {
	src := testSecurityProfile()
	src.profile.Tags = testTags()
	source := backUpSecurityProfile(t, &fakeConnect{securityProfile: src})
	dst := &fakeConnect{securityProfile: emptySecurityProfile(), errs: map[string]error{"UpdateSecurityProfile": errBoom}}
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: source, Element: SecurityProfiles,
		ConnectSvc: dst}
	if err := cr.Restore(context.Background()); err == nil || !strings.Contains(err.Error(), "could not update security profile") {
		t.Errorf("Restore() = %v, want the update's failure", err)
	}
	for _, c := range dst.calls {
		if _, ok := c.(*connect.TagResourceInput); ok {
			t.Error("tagged a profile whose update failed")
		}
	}
}

// granularAccess is a granular access control configuration with one attribute's allowed values
func granularAccess(values []string) *types.GranularAccessControlConfiguration {
	return &types.GranularAccessControlConfiguration{
		DataTableAccessControlConfiguration: &types.DataTableAccessControlConfiguration{
			PrimaryAttributeAccessControlConfiguration: &types.PrimaryAttributeAccessControlConfigurationItem{
				PrimaryAttributeValues: []types.PrimaryAttributeValue{{
					AccessType: types.AccessTypeAllow, AttributeName: aws.String("example-attribute"), Values: values,
				}},
			},
		},
	}
}

// TestSecurityProfileUpdateComparesNestedLists checks the order of a list inside a setting, and nil for empty there, is
// no difference, while another value is
func TestSecurityProfileUpdateComparesNestedLists(t *testing.T) {
	profile := func(g *types.GranularAccessControlConfiguration, permissions []string) *securityProfileBackup {
		return &securityProfileBackup{
			SecurityProfile: &types.SecurityProfile{GranularAccessControlConfiguration: g},
			Applications: []types.Application{{Namespace: aws.String("example-app"), ApplicationPermissions: permissions,
				Type: types.ApplicationTypeThirdPartyApplication}},
		}
	}
	for _, tt := range []struct {
		name                   string
		backup, now            *securityProfileBackup
		granular, applications bool // sent
	}{
		{"another order", profile(granularAccess([]string{"a", "b"}), []string{"x", "y"}),
			profile(granularAccess([]string{"b", "a"}), []string{"y", "x"}), false, false},
		{"nil for empty", profile(granularAccess([]string{}), []string{}), profile(granularAccess(nil), nil), false, false},
		{"another value", profile(granularAccess([]string{"a", "b"}), []string{"x", "y"}),
			profile(granularAccess([]string{"a", "c"}), []string{"x", "z"}), true, true},
		{"none now", profile(granularAccess([]string{"a"}), nil), profile(nil, nil), true, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID)}
			in := cr.securityProfileUpdate(aws.String(testSecProfileID), tt.backup, tt.now)
			granular := in != nil && in.GranularAccessControlConfiguration != nil
			applications := in != nil && in.Applications != nil
			if granular != tt.granular || applications != tt.applications {
				t.Errorf("granular access sent %v and applications sent %v, want %v and %v", granular, applications,
					tt.granular, tt.applications)
			}
		})
	}
}

// writeManagedProfile adds a profile AWS manages to the backup folder root, allowing a flow module the backup lacks
func writeManagedProfile(t *testing.T, root string) string {
	t.Helper()
	data, err := encodeBackup(securityProfileBackup{
		SecurityProfile: &types.SecurityProfile{Id: aws.String(testNewSecProfileID), Type: types.SecurityProfileTypeAwsManaged,
			Arn:                 aws.String(testInstanceArn + "/security-profile/" + testNewSecProfileID),
			SecurityProfileName: aws.String("example-managed-profile")},
		Permissions: []string{}, Applications: []types.Application{}, AllowedAIAgents: []types.AIAgent{},
		AllowedFlowModules: []types.FlowModule{{FlowModuleId: aws.String(testSecModuleID), Type: types.FlowModuleTypeMcp}},
	})
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(root, string(SecurityProfiles), "example-managed-profile.json")
	if err := os.WriteFile(source, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return source
}

// copyGoldenBackup copies the golden backup to a new folder, for a test to change
func copyGoldenBackup(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), testInstanceID)
	if err := os.CopyFS(root, os.DirFS(goldenBackup)); err != nil {
		t.Fatal(err)
	}
	return root
}

// TestRestoreSecurityProfileAWSManagedUnmapped leaves a profile AWS manages alone in another instance too, even one
// allowing a flow module that can't be mapped
func TestRestoreSecurityProfileAWSManagedUnmapped(t *testing.T) {
	target := targetFrom(t, SecurityProfiles)
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: writeManagedProfile(t, copyGoldenBackup(t)),
		Element: SecurityProfiles, ConnectSvc: target}
	if err := cr.Restore(context.Background()); err != nil {
		t.Error(err)
	}
	if len(target.writes) != 0 {
		t.Errorf("changed the instance: %q", target.writeNames())
	}
}

// TestRestoreBackupLeavesSystemObjects restores a backup whose AWS-managed security profile, and whose Available and
// Offline agent statuses, the target has none of: they're not missing, since restore never makes them, and each is said
// to be left alone once
func TestRestoreBackupLeavesSystemObjects(t *testing.T) {
	root := copyGoldenBackup(t)
	writeManagedProfile(t, root)
	editManifest(t, root, func(m *manifest) {
		m.Types[SecurityProfiles].Objects = append(m.Types[SecurityProfiles].Objects,
			manifestObject{Id: testNewSecProfileID, File: "example-managed-profile.json"})
	})
	for _, createMissing := range []bool{false, true} {
		target := targetFrom(t, append(slices.Clone(restorable), notRestorable...)...)
		target.objects[AgentStatuses] = slices.DeleteFunc(target.objects[AgentStatuses],
			func(r objectRef) bool { return r.name != "example-agent-status" })
		var logged bytes.Buffer
		log.SetOutput(&logged)
		cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: root, ConnectSvc: target,
			CreateMissing: createMissing}
		err := cr.RestoreBackup(context.Background())
		log.SetOutput(os.Stderr)
		if err != nil {
			t.Fatalf("CreateMissing %v: %v", createMissing, err)
		}
		for _, want := range []string{`security profile "example-managed-profile"`, `agent status "Available"`,
			`agent status "Offline"`} {
			if n := strings.Count(logged.String(), want); n != 1 {
				t.Errorf("CreateMissing %v: %s logged %d times, want once:\n%s", createMissing, want, n, logged.String())
			}
		}
	}
}

// refusingTarget refuses every security profile update, as Connect does one naming an AI agent that isn't there
type refusingTarget struct{ *fakeTarget }

func (refusingTarget) UpdateSecurityProfile(context.Context, *connect.UpdateSecurityProfileInput, ...func(*connect.Options)) (*connect.UpdateSecurityProfileOutput, error) {
	return nil, errBoom
}

// TestRestoreBackupSecurityProfileRefused checks a security profile Connect refuses doesn't leave the flows this
// restore made unpublished
func TestRestoreBackupSecurityProfileRefused(t *testing.T) {
	target := targetFrom(t, notRestorable...)
	target.objects[HoursOfOperation] = targetChildHours()
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: goldenBackup, CreateMissing: true,
		ConnectSvc: refusingTarget{target}}
	if err := cr.RestoreBackup(context.Background()); !errors.Is(err, errBoom) {
		t.Fatalf("RestoreBackup() = %v, want the update's failure", err)
	}
	for _, want := range []string{"UpdateContactFlowContent", "UpdateTaskTemplate", "CreateRule"} {
		if !slices.Contains(target.writeNames(), want) {
			t.Errorf("no %s before the refused security profile: %q", want, target.writeNames())
		}
	}
}
