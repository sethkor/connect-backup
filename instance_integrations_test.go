package connect_backup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// backupIntegrationsOf backs up fake's integration config into a folder and returns the backup and its error
func backupIntegrationsOf(t *testing.T, fake *fakeConnect) (ConnectBackup, string, error) {
	t.Helper()
	out := t.TempDir()
	cb := ConnectBackup{
		Svc:             fake,
		TheWriter:       &FileWriter{BasePath: out},
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
		tally:           newTally(),
	}
	if err := cb.TheWriter.init(testInstanceID); err != nil {
		t.Fatal(err)
	}
	return cb, out, cb.backupInstanceIntegrations(context.Background())
}

// commonFile reads one of the backup's common/ files
func commonFile(t *testing.T, out string, element ConnectElement) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(out, testInstanceID, "common", string(element)+".json"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestBackupIntegrationsEmpty checks an instance with no integration config writes an empty list to each file, so a
// restore can tell "none" from a file that's missing
func TestBackupIntegrationsEmpty(t *testing.T) {
	fake := &fakeConnect{integrationsFake: &fakeIntegrations{
		storage:              map[types.InstanceStorageResourceType][]types.InstanceStorageConfig{},
		origins:              []string{},
		securityKeys:         []types.SecurityKey{},
		associations:         []types.IntegrationAssociationSummary{},
		authProfiles:         []types.AuthenticationProfile{},
		attachedFilesConfigs: []types.AttachedFilesConfigurationSummary{},
	}}
	_, out, err := backupIntegrationsOf(t, fake)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []ConnectElement{StorageConfigs, ApprovedOrigins, SecurityKeys, IntegrationAssociations,
		AuthenticationProfiles, AttachedFilesConfigurations} {
		if got := commonFile(t, out, e); got != "[]" {
			t.Errorf("%s = %s, want []", e, got)
		}
	}
}

// TestBackupStorageConfigsPerResourceType checks a resource type Connect refuses (one the instance doesn't offer) is
// left out without failing the backup, and one whose list fails otherwise is left out, the rest still written and
// the file counted as failed
func TestBackupStorageConfigsPerResourceType(t *testing.T) {
	refused := &types.InvalidRequestException{Message: aws.String("not available")}
	tests := []struct {
		name    string
		err     error
		wantErr bool
	}{
		{"not available", refused, false},
		{"failed", errBoom, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := &fakeConnect{integrationsFake: &fakeIntegrations{
				storageErrs: map[types.InstanceStorageResourceType]error{
					types.InstanceStorageResourceTypeContactTraceRecords: tt.err,
				},
			}}
			cb, out, err := backupIntegrationsOf(t, fake)
			if gotErr := err != nil; gotErr != tt.wantErr {
				t.Fatalf("backup error = %v, want an error: %v", err, tt.wantErr)
			}
			if tt.wantErr && (!errors.Is(err, errBoom) || !strings.Contains(err.Error(), "CONTACT_TRACE_RECORDS")) {
				t.Errorf("error %v doesn't wrap the failure or name the resource type", err)
			}
			got := commonFile(t, out, StorageConfigs)
			if strings.Contains(got, "CONTACT_TRACE_RECORDS") {
				t.Errorf("file holds the resource type whose list failed: %s", got)
			}
			if !strings.Contains(got, `"ResourceType":"CALL_RECORDINGS"`) || !strings.Contains(got, `"ResourceType":"MEDIA_STREAMS"`) {
				t.Errorf("file lacks the resource types listed: %s", got)
			}
			wantFailed := 0
			if tt.wantErr {
				wantFailed = 1
			}
			if n := cb.tally.failed[StorageConfigs]; n != wantFailed {
				t.Errorf("storage configs counted failed %d times, want %d", n, wantFailed)
			}
		})
	}
}

// TestBackupIntegrationAssociationUseCasesUnknown checks an association whose use cases can't be listed is written
// without UseCases (a restore then leaves its use cases alone), and the failure returned
func TestBackupIntegrationAssociationUseCasesUnknown(t *testing.T) {
	_, out, err := backupIntegrationsOf(t, failing("ListUseCases", errBoom))
	if !errors.Is(err, errBoom) {
		t.Fatalf("backup error = %v, want it to wrap %v", err, errBoom)
	}
	got := commonFile(t, out, IntegrationAssociations)
	if strings.Contains(got, "UseCases") || !strings.Contains(got, testIntegrationID) {
		t.Errorf("integration associations = %s, want the association without UseCases", got)
	}
}

// TestBackupAuthenticationProfileDeleted checks a profile deleted between the list and the describe is left out
// without failing the backup
func TestBackupAuthenticationProfileDeleted(t *testing.T) {
	fake := failing("DescribeAuthenticationProfile", &types.ResourceNotFoundException{Message: aws.String("gone")})
	cb, out, err := backupIntegrationsOf(t, fake)
	if err != nil {
		t.Fatal(err)
	}
	if got := commonFile(t, out, AuthenticationProfiles); got != "[]" {
		t.Errorf("authentication profiles = %s, want []", got)
	}
	if n := cb.tally.failed[AuthenticationProfiles]; n != 0 {
		t.Errorf("authentication profiles counted failed %d times", n)
	}
	if n := cb.tally.skipped[AuthenticationProfiles]; n != 1 {
		t.Errorf("authentication profiles counted skipped %d times, want 1", n)
	}
}
