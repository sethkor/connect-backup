package connect_backup

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// TestBackupSecurityProfileReadsBack backs up the fake instance's security profile and reads its file back: it holds
// the profile as Connect described it and every page of what it allows, so a restore will have it all
func TestBackupSecurityProfileReadsBack(t *testing.T) {
	src := &fakeConnect{}
	base := t.TempDir()
	cb := ConnectBackup{
		Svc:             src,
		TheWriter:       &FileWriter{BasePath: base},
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
	}
	if err := cb.Backup(context.Background()); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(filepath.Join(base, testInstanceID, string(SecurityProfiles), "example-security-profile.json"))
	if err != nil {
		t.Fatal(err)
	}
	var got securityProfileBackup
	if err := decodeBackup(data, &got); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	described, _ := src.DescribeSecurityProfile(ctx, &connect.DescribeSecurityProfileInput{})
	apps, _ := src.ListSecurityProfileApplications(ctx, &connect.ListSecurityProfileApplicationsInput{})
	modules, _ := src.ListSecurityProfileFlowModules(ctx, &connect.ListSecurityProfileFlowModulesInput{})
	var permissions []string
	for _, page := range testSecProfilePermissionPages {
		permissions = append(permissions, page...)
	}
	want := securityProfileBackup{
		SecurityProfile:    described.SecurityProfile,
		Permissions:        permissions,
		Applications:       apps.Applications,
		AllowedFlowModules: modules.AllowedFlowModules,
		AllowedAIAgents:    []types.AIAgent{},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("security profile read back\ngot:  %s\nwant: %s", dump(reflect.ValueOf(got)), dump(reflect.ValueOf(want)))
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
