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
// left out without failing the backup, and one whose list fails otherwise writes nothing (the last backup's file
// stays) and counts the file as failed
func TestBackupStorageConfigsPerResourceType(t *testing.T) {
	ctr := types.InstanceStorageResourceTypeContactTraceRecords
	t.Run("not available", func(t *testing.T) {
		fake := &fakeConnect{integrationsFake: &fakeIntegrations{storageErrs: map[types.InstanceStorageResourceType]error{
			ctr: &types.InvalidRequestException{Message: aws.String("not available")},
		}}}
		cb, out, err := backupIntegrationsOf(t, fake)
		if err != nil {
			t.Fatal(err)
		}
		got := commonFile(t, out, StorageConfigs)
		if strings.Contains(got, string(ctr)) {
			t.Errorf("file holds the resource type Connect refused: %s", got)
		}
		if !strings.Contains(got, `"ResourceType":"CALL_RECORDINGS"`) || !strings.Contains(got, `"ResourceType":"MEDIA_STREAMS"`) {
			t.Errorf("file lacks the resource types listed: %s", got)
		}
		if n := cb.tally.failed[StorageConfigs]; n != 0 {
			t.Errorf("storage configs counted failed %d times", n)
		}
	})
	t.Run("failed", func(t *testing.T) {
		fake := &fakeConnect{integrationsFake: &fakeIntegrations{storageErrs: map[types.InstanceStorageResourceType]error{
			ctr: errBoom,
		}}}
		cb, out, err := backupIntegrationsOf(t, fake)
		if !errors.Is(err, errBoom) || !strings.Contains(err.Error(), string(ctr)) {
			t.Errorf("backup error %v doesn't wrap the failure or name the resource type", err)
		}
		if _, err := os.Stat(filepath.Join(out, testInstanceID, "common", string(StorageConfigs)+".json")); !os.IsNotExist(err) {
			t.Errorf("storage configs file written after a failed list (stat: %v)", err)
		}
		if n := cb.tally.failed[StorageConfigs]; n != 1 {
			t.Errorf("storage configs counted failed %d times, want 1", n)
		}
	})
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

// TestBackupAuthenticationProfilesNotAvailable checks an account Connect refuses authentication profiles to (a feature
// it turns on per account) writes no file and counts it as skipped, not failed
func TestBackupAuthenticationProfilesNotAvailable(t *testing.T) {
	refused := &types.InvalidRequestException{Message: aws.String("Account is not allowed to use this feature")}
	cb, out, err := backupIntegrationsOf(t, failing("ListAuthenticationProfiles", refused))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(out, testInstanceID, "common", string(AuthenticationProfiles)+".json")); !os.IsNotExist(err) {
		t.Errorf("authentication profiles file written (stat: %v)", err)
	}
	if cb.tally.skipped[AuthenticationProfiles] != 1 || cb.tally.failed[AuthenticationProfiles] != 0 {
		t.Errorf("authentication profiles counted %d skipped, %d failed; want 1 and 0",
			cb.tally.skipped[AuthenticationProfiles], cb.tally.failed[AuthenticationProfiles])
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
