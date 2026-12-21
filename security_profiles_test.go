package connect_backup

import (
	"context"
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
