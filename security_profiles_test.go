package connect_backup

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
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
