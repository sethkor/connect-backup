package connect_backup

import (
	"context"
	"errors"
	"fmt"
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
		if n := cb.tally.skipped[StorageConfigs]; n != 1 {
			t.Errorf("storage configs counted skipped %d times, want 1 (the refused resource type)", n)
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

// restoreIntegration restores data as element's common/ file into dst, backed up from instance ("" for a backup with
// no common/instance.json)
func restoreIntegration(t *testing.T, element ConnectElement, data string, dst *fakeConnect, instance string,
	removeExtras bool) error {
	t.Helper()
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Element: element, ConnectSvc: dst,
		IntoAnotherInstance: instance != testInstanceID, Source: writeCommon(t, string(element)+jsonExtn, data, instance), RemoveExtras: removeExtras}
	return cr.Restore(context.Background())
}

// checkCalls fails t when calls aren't want
func checkCalls(t *testing.T, what string, calls, want []interface{}) {
	t.Helper()
	if !reflect.DeepEqual(calls, want) {
		t.Errorf("%s calls\ngot:  %s\nwant: %s", what, describeCalls(calls), describeCalls(want))
	}
}

// TestRestoreApprovedOrigins restores one origin over an instance holding another: the backup's is associated, and
// the other kept, or with --remove-extras disassociated. Another instance's backup restores too: origins aren't the
// instance's.
func TestRestoreApprovedOrigins(t *testing.T) {
	in := aws.String(testInstanceID)
	for _, removeExtras := range []bool{false, true} {
		dst := &fakeConnect{integrationsFake: &fakeIntegrations{origins: []string{"https://example.net"}}}
		err := restoreIntegration(t, ApprovedOrigins, `["`+testApprovedOrigin+`"]`, dst,
			"00000000-0000-0000-0000-0000000000ff", removeExtras)
		if err != nil {
			t.Fatal(err)
		}
		want := []interface{}{&connect.AssociateApprovedOriginInput{InstanceId: in, Origin: aws.String(testApprovedOrigin)}}
		if removeExtras {
			want = append(want, &connect.DisassociateApprovedOriginInput{InstanceId: in,
				Origin: aws.String("https://example.net")})
		}
		checkCalls(t, fmt.Sprintf("removeExtras %v", removeExtras), dst.calls, want)
	}
}

// TestRestoreSecurityKeys restores a key over an instance holding another: matched by the PEM, the backup's is
// associated and, with --remove-extras, the other disassociated by the instance's association ID
func TestRestoreSecurityKeys(t *testing.T) {
	in := aws.String(testInstanceID)
	other := types.SecurityKey{AssociationId: aws.String("00000000-0000-0000-0000-0000000000aa"), Key: aws.String("other key")}
	dst := &fakeConnect{integrationsFake: &fakeIntegrations{securityKeys: []types.SecurityKey{other}}}
	if err := restoreIntegration(t, SecurityKeys, `[{"AssociationId":"`+testSecurityKeyID+`","Key":"`+testSecurityKeyPEM+
		`"}]`, dst, testInstanceID, true); err != nil {
		t.Fatal(err)
	}
	checkCalls(t, "security key", dst.calls, []interface{}{
		&connect.AssociateSecurityKeyInput{InstanceId: in, Key: aws.String(testSecurityKeyPEM)},
		&connect.DisassociateSecurityKeyInput{InstanceId: in, AssociationId: other.AssociationId},
	})
	// The same key already there (its association ID the instance's own): nothing to do
	dst = &fakeConnect{integrationsFake: &fakeIntegrations{securityKeys: []types.SecurityKey{
		{AssociationId: other.AssociationId, Key: aws.String(testSecurityKeyPEM)},
	}}}
	if err := restoreIntegration(t, SecurityKeys, `[{"AssociationId":"`+testSecurityKeyID+`","Key":"`+testSecurityKeyPEM+
		`"}]`, dst, testInstanceID, true); err != nil {
		t.Fatal(err)
	}
	checkCalls(t, "same security key", dst.calls, nil)
	// Another instance's backup, restored with --type: restored too (only --all keeps keys to their own instance)
	dst = &fakeConnect{integrationsFake: &fakeIntegrations{securityKeys: []types.SecurityKey{other}}}
	if err := restoreIntegration(t, SecurityKeys, `[{"AssociationId":"`+testSecurityKeyID+`","Key":"`+testSecurityKeyPEM+
		`"}]`, dst, "00000000-0000-0000-0000-0000000000ff", false); err != nil {
		t.Fatal(err)
	}
	checkCalls(t, "another instance's security key", dst.calls, []interface{}{
		&connect.AssociateSecurityKeyInput{InstanceId: in, Key: aws.String(testSecurityKeyPEM)},
	})
}

// TestRestoreIntegrationAssociations restores the default association, with a RULES_EVALUATION use case, and a new
// one, over an instance holding the default with a CONNECT_CAMPAIGNS use case instead and another association. The
// new one is created with its use case, the default's use case is created, and the extras (the other use case and
// association) kept, or with --remove-extras deleted, the association's use cases first.
func TestRestoreIntegrationAssociations(t *testing.T) {
	in := aws.String(testInstanceID)
	newArn := "arn:aws:app-integrations:us-east-1:000000000000:event-integration/example-new"
	extraID := "00000000-0000-0000-0000-0000000000ab"
	extraUseCaseID := "00000000-0000-0000-0000-0000000000ac"
	campaignsID := "00000000-0000-0000-0000-0000000000ad"
	data := `[{"IntegrationAssociation":{"IntegrationArn":"` + testIntegrationArn + `","IntegrationType":"EVENT",` +
		`"SourceType":"ZENDESK"},"UseCases":[{"UseCaseType":"RULES_EVALUATION"}]},` +
		`{"IntegrationAssociation":{"IntegrationArn":"` + newArn + `","IntegrationType":"EVENT",` +
		`"SourceApplicationName":"example-new","SourceApplicationUrl":"https://example.com/new","SourceType":"ZENDESK"},` +
		`"UseCases":[{"UseCaseType":"RULES_EVALUATION"}]}]`
	for _, removeExtras := range []bool{false, true} {
		extra := types.IntegrationAssociationSummary{
			IntegrationArn:           aws.String("arn:aws:app-integrations:us-east-1:000000000000:event-integration/example-extra"),
			IntegrationAssociationId: aws.String(extraID),
			IntegrationType:          types.IntegrationTypeEvent,
		}
		dst := &fakeConnect{integrationsFake: &fakeIntegrations{
			associations: append(testIntegrationAssociations(), extra),
			useCases: map[string][]types.UseCase{
				testIntegrationID: {{UseCaseId: aws.String(campaignsID), UseCaseType: types.UseCaseTypeConnectCampaigns}},
				extraID:           {{UseCaseId: aws.String(extraUseCaseID), UseCaseType: types.UseCaseTypeRulesEvaluation}},
			},
		}}
		if err := restoreIntegration(t, IntegrationAssociations, data, dst, testInstanceID, removeExtras); err != nil {
			t.Fatal(err)
		}
		want := []interface{}{
			&connect.CreateUseCaseInput{InstanceId: in, IntegrationAssociationId: aws.String(testIntegrationID),
				UseCaseType: types.UseCaseTypeRulesEvaluation},
		}
		if removeExtras {
			want = append(want, &connect.DeleteUseCaseInput{InstanceId: in,
				IntegrationAssociationId: aws.String(testIntegrationID), UseCaseId: aws.String(campaignsID)})
		}
		want = append(want,
			&connect.CreateIntegrationAssociationInput{InstanceId: in, IntegrationArn: aws.String(newArn),
				IntegrationType: types.IntegrationTypeEvent, SourceApplicationName: aws.String("example-new"),
				SourceApplicationUrl: aws.String("https://example.com/new"), SourceType: types.SourceTypeZendesk},
			&connect.CreateUseCaseInput{InstanceId: in, IntegrationAssociationId: aws.String(testNewIntegrationID),
				UseCaseType: types.UseCaseTypeRulesEvaluation},
		)
		if removeExtras {
			want = append(want,
				&connect.DeleteUseCaseInput{InstanceId: in, IntegrationAssociationId: aws.String(extraID),
					UseCaseId: aws.String(extraUseCaseID)},
				&connect.DeleteIntegrationAssociationInput{InstanceId: in, IntegrationAssociationId: aws.String(extraID)},
			)
		}
		checkCalls(t, fmt.Sprintf("removeExtras %v", removeExtras), dst.calls, want)
	}
}

// TestRestoreIntegrationAssociationUseCasesUnknown checks an association backed up without UseCases (they couldn't
// be listed) leaves the instance's use cases alone, --remove-extras or not
func TestRestoreIntegrationAssociationUseCasesUnknown(t *testing.T) {
	dst := &fakeConnect{}
	data := `[{"IntegrationAssociation":{"IntegrationArn":"` + testIntegrationArn + `","IntegrationType":"EVENT"}}]`
	if err := restoreIntegration(t, IntegrationAssociations, data, dst, testInstanceID, true); err != nil {
		t.Fatal(err)
	}
	checkCalls(t, "use cases unknown", dst.calls, nil)
}

// TestRestoreAuthenticationProfiles restores a profile by its ID, and from another instance's backup by its name,
// updating only one that differs; a profile with neither in the instance refuses the restore before any call
func TestRestoreAuthenticationProfiles(t *testing.T) {
	in := aws.String(testInstanceID)
	backedUp := `[{"Id":"%s","Name":"%s","Description":"restored description","PeriodicSessionDuration":60,` +
		`"SessionInactivityDuration":30,"SessionInactivityHandlingEnabled":true}]`
	update := func(name string) *connect.UpdateAuthenticationProfileInput {
		return &connect.UpdateAuthenticationProfileInput{InstanceId: in, AuthenticationProfileId: aws.String(testAuthProfileID),
			Description: aws.String("restored description"), Name: aws.String(name),
			SessionInactivityDuration: aws.Int32(30), SessionInactivityHandlingEnabled: aws.Bool(true)}
	}
	tests := []struct {
		name, id, profile string
		want              []interface{}
		wantErr           error
	}{
		{"by ID", testAuthProfileID, "Default", []interface{}{update("Default")}, nil},
		{"by ID, renamed back", testAuthProfileID, "Renamed", []interface{}{update("Renamed")}, nil},
		{"by name", "00000000-0000-0000-0000-0000000000ae", "Default", []interface{}{update("Default")}, nil},
		{"neither", "00000000-0000-0000-0000-0000000000ae", "Other", nil, ErrUnmapped},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dst := &fakeConnect{}
			err := restoreIntegration(t, AuthenticationProfiles, fmt.Sprintf(backedUp, tt.id, tt.profile), dst,
				"00000000-0000-0000-0000-0000000000ff", false)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("Restore() = %v, want %v", err, tt.wantErr)
			}
			checkCalls(t, tt.name, dst.calls, tt.want)
		})
	}
	// The instance's own profile restored over itself: nothing to do
	dst := &fakeConnect{}
	b, err := encodeBackup(testAuthProfiles())
	if err != nil {
		t.Fatal(err)
	}
	if err := restoreIntegration(t, AuthenticationProfiles, string(b), dst, testInstanceID, false); err != nil {
		t.Fatal(err)
	}
	checkCalls(t, "unchanged", dst.calls, nil)
}

// TestRestoreAttachedFilesConfigurations updates a scope whose extensions differ, in any order but the same set
// leaves one alone, and makes a scope the instance doesn't list
func TestRestoreAttachedFilesConfigurations(t *testing.T) {
	in := aws.String(testInstanceID)
	data := `[{"AttachmentScope":"CHAT","ExtensionConfiguration":{"AllowedExtensions":[{"Extension":"png"},` +
		`{"Extension":"pdf"}]},"MaximumSizeLimitInBytes":20971520},` +
		`{"AttachmentScope":"TASK","ExtensionConfiguration":{"AllowedExtensions":[{"Extension":"txt"}]},` +
		`"MaximumSizeLimitInBytes":1024}]`
	dst := &fakeConnect{}
	if err := restoreIntegration(t, AttachedFilesConfigurations, data, dst, testInstanceID, false); err != nil {
		t.Fatal(err)
	}
	checkCalls(t, "attached files", dst.calls, []interface{}{
		&connect.UpdateAttachedFilesConfigurationInput{InstanceId: in, AttachmentScope: types.AttachmentScopeTask,
			ExtensionConfiguration: &types.ExtensionConfiguration{AllowedExtensions: []types.AllowedExtension{
				{Extension: aws.String("txt")}}},
			MaximumSizeLimitInBytes: aws.Int64(1024)},
	})
}

// storageData is a storage configs file holding configs, by resource type
func storageData(t *testing.T, configs map[types.InstanceStorageResourceType][]types.InstanceStorageConfig) string {
	t.Helper()
	var list []storageConfigsBackup
	for _, rt := range types.InstanceStorageResourceType("").Values() {
		if c, ok := configs[rt]; ok {
			list = append(list, storageConfigsBackup{ResourceType: rt, StorageConfigs: c})
		}
	}
	b, err := encodeBackup(list)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// s3Storage is an S3 storage config for bucket
func s3Storage(bucket, prefix string) types.InstanceStorageConfig {
	return types.InstanceStorageConfig{StorageType: types.StorageTypeS3,
		S3Config: &types.S3Config{BucketName: aws.String(bucket), BucketPrefix: aws.String(prefix)}}
}

// TestRestoreStorageConfigs restores storage configs over the default instance: the same config (its association ID
// another) is left alone, a differing one of the same storage type replaces the instance's by its association ID, one
// for a resource type the instance has none for is associated, and the instance's configs the backup doesn't hold are
// kept, --remove-extras or not
func TestRestoreStorageConfigs(t *testing.T) {
	in := aws.String(testInstanceID)
	ctr := testStorageConfigs()[types.InstanceStorageResourceTypeContactTraceRecords][0]
	ctr.AssociationId = aws.String("00000000-0000-0000-0000-0000000000af")
	data := storageData(t, map[types.InstanceStorageResourceType][]types.InstanceStorageConfig{
		types.InstanceStorageResourceTypeContactTraceRecords: {ctr},
		types.InstanceStorageResourceTypeCallRecordings:      {s3Storage(testBucket, "restored/CallRecordings")},
		types.InstanceStorageResourceTypeChatTranscripts:     {s3Storage(testUnknownBucket, "restored/ChatTranscripts")},
	})
	dst := &fakeConnect{}
	if err := restoreIntegration(t, StorageConfigs, data, dst, "00000000-0000-0000-0000-0000000000ff", true); err != nil {
		t.Fatal(err)
	}
	recordings := s3Storage(testBucket, "restored/CallRecordings")
	transcripts := s3Storage(testUnknownBucket, "restored/ChatTranscripts")
	checkCalls(t, "storage", dst.calls, []interface{}{
		&connect.AssociateInstanceStorageConfigInput{InstanceId: in,
			ResourceType: types.InstanceStorageResourceTypeChatTranscripts, StorageConfig: &transcripts},
		&connect.UpdateInstanceStorageConfigInput{InstanceId: in, AssociationId: aws.String(testStorageAssocID),
			ResourceType: types.InstanceStorageResourceTypeCallRecordings, StorageConfig: &recordings},
	})
}

// TestRestoreStorageConfigsRefusesMissingBucket checks a config naming a bucket that doesn't exist refuses the restore
// before any change, naming it, even where the other configs could be restored
func TestRestoreStorageConfigsRefusesMissingBucket(t *testing.T) {
	data := storageData(t, map[types.InstanceStorageResourceType][]types.InstanceStorageConfig{
		types.InstanceStorageResourceTypeChatTranscripts: {s3Storage(testBucket, "restored/ChatTranscripts")},
		types.InstanceStorageResourceTypeCallRecordings:  {s3Storage(testMissingBucket, "restored/CallRecordings")},
		types.InstanceStorageResourceTypeMediaStreams: {{StorageType: types.StorageTypeKinesisVideoStream,
			KinesisVideoStreamConfig: &types.KinesisVideoStreamConfig{Prefix: aws.String("example-other")}}},
	})
	dst := &fakeConnect{}
	err := restoreIntegration(t, StorageConfigs, data, dst, testInstanceID, false)
	if err == nil || !strings.Contains(err.Error(), testMissingBucket) || !strings.Contains(err.Error(), "CALL_RECORDINGS") {
		t.Errorf("Restore() = %v, want an error naming %s and its resource type", err, testMissingBucket)
	}
	if err != nil && !strings.Contains(err.Error(), "video stream prefix") {
		t.Errorf("Restore() = %v, want it to name the video stream config too", err)
	}
	checkCalls(t, "missing bucket", dst.calls, nil)
}

// TestRestoreIntegrationRefuses checks a file that isn't the backup's list, an item missing what restore sends, or
// --create, is refused before any call
func TestRestoreIntegrationRefuses(t *testing.T) {
	tests := []struct {
		element       ConnectElement
		data, newName string
	}{
		{ApprovedOrigins, `null`, ""},
		{ApprovedOrigins, `[""]`, ""},
		{ApprovedOrigins, `[]`, "example-copy"},
		{SecurityKeys, `[{"AssociationId":"` + testSecurityKeyID + `"}]`, ""},
		{IntegrationAssociations, `[{"UseCases":[]}]`, ""},
		{IntegrationAssociations, `[{"IntegrationAssociation":{"IntegrationType":"EVENT"}}]`, ""},
		{AuthenticationProfiles, `[{"Name":"Default"}]`, ""},
		{AttachedFilesConfigurations, `[{"MaximumSizeLimitInBytes":1}]`, ""},
		{StorageConfigs, `[{"StorageConfigs":[]}]`, ""},
		{StorageConfigs, `[{"ResourceType":"CALL_RECORDINGS","StorageConfigs":[{"S3Config":{}}]}]`, ""},
		{StorageConfigs, `{"ResourceType":"CALL_RECORDINGS"}`, ""},
	}
	for _, tt := range tests {
		t.Run(string(tt.element)+" "+tt.data+" "+tt.newName, func(t *testing.T) {
			dst := &fakeConnect{}
			cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Element: tt.element, ConnectSvc: dst,
				Source: writeCommon(t, string(tt.element)+jsonExtn, tt.data, ""), NewName: tt.newName}
			if err := cr.Restore(context.Background()); err == nil {
				t.Error("Restore() = nil, want an error")
			}
			checkCalls(t, "refused", dst.calls, nil)
		})
	}
}

// roundTripIntegrations is the round trip's source instance's integration config: each differs from a fresh
// fakeConnect's, so restoring it there makes one change of each kind (the extras kept: no --remove-extras)
func roundTripIntegrations() *fakeIntegrations {
	return &fakeIntegrations{
		storage: map[types.InstanceStorageResourceType][]types.InstanceStorageConfig{
			types.InstanceStorageResourceTypeCallRecordings: {s3Storage(testBucket, "roundtrip/CallRecordings")},
		},
		origins:      []string{"https://example.org"},
		securityKeys: []types.SecurityKey{{AssociationId: aws.String(testSecurityKeyID), Key: aws.String("round trip key")}},
		associations: []types.IntegrationAssociationSummary{{
			IntegrationArn:           aws.String(testRoundTripIntegrationArn),
			IntegrationAssociationId: aws.String(testIntegrationID),
			IntegrationType:          types.IntegrationTypeEvent,
			SourceType:               types.SourceTypeZendesk,
		}},
		useCases: map[string][]types.UseCase{testIntegrationID: {{UseCaseType: types.UseCaseTypeRulesEvaluation}}},
		authProfiles: []types.AuthenticationProfile{{Id: aws.String(testAuthProfileID), Name: aws.String("Default"),
			Description: aws.String("round trip description")}},
		attachedFilesConfigs: []types.AttachedFilesConfigurationSummary{{AttachmentScope: types.AttachmentScopeTask,
			ExtensionConfiguration: &types.ExtensionConfiguration{AllowedExtensions: []types.AllowedExtension{
				{Extension: aws.String("txt")}}},
			MaximumSizeLimitInBytes: aws.Int64(1024)}},
	}
}

const testRoundTripIntegrationArn = "arn:aws:app-integrations:us-east-1:000000000000:event-integration/example-roundtrip"

// wantRestoreIntegrations are roundTripIntegrations' restore calls into a fresh fakeConnect
var wantRestoreIntegrations = map[ConnectElement][]interface{}{
	StorageConfigs: {&connect.UpdateInstanceStorageConfigInput{InstanceId: aws.String(testInstanceID),
		AssociationId: aws.String(testStorageAssocID), ResourceType: types.InstanceStorageResourceTypeCallRecordings,
		StorageConfig: func() *types.InstanceStorageConfig {
			c := s3Storage(testBucket, "roundtrip/CallRecordings")
			return &c
		}()}},
	ApprovedOrigins: {&connect.AssociateApprovedOriginInput{InstanceId: aws.String(testInstanceID),
		Origin: aws.String("https://example.org")}},
	SecurityKeys: {&connect.AssociateSecurityKeyInput{InstanceId: aws.String(testInstanceID),
		Key: aws.String("round trip key")}},
	IntegrationAssociations: {
		&connect.CreateIntegrationAssociationInput{InstanceId: aws.String(testInstanceID),
			IntegrationArn: aws.String(testRoundTripIntegrationArn), IntegrationType: types.IntegrationTypeEvent,
			SourceType: types.SourceTypeZendesk},
		&connect.CreateUseCaseInput{InstanceId: aws.String(testInstanceID),
			IntegrationAssociationId: aws.String(testNewIntegrationID), UseCaseType: types.UseCaseTypeRulesEvaluation},
	},
	AuthenticationProfiles: {&connect.UpdateAuthenticationProfileInput{InstanceId: aws.String(testInstanceID),
		AuthenticationProfileId: aws.String(testAuthProfileID), Name: aws.String("Default"),
		Description: aws.String("round trip description"), SessionInactivityDuration: aws.Int32(30),
		SessionInactivityHandlingEnabled: aws.Bool(true)}},
	AttachedFilesConfigurations: {&connect.UpdateAttachedFilesConfigurationInput{InstanceId: aws.String(testInstanceID),
		AttachmentScope: types.AttachmentScopeTask,
		ExtensionConfiguration: &types.ExtensionConfiguration{AllowedExtensions: []types.AllowedExtension{
			{Extension: aws.String("txt")}}},
		MaximumSizeLimitInBytes: aws.Int64(1024)}},
}

func init() {
	for e, calls := range wantRestoreIntegrations {
		wantRestoreCommon[e] = func(*testing.T, *fakeConnect, string) []interface{} { return calls }
	}
}

// TestRestoreStorageConfigsSkipsVideoStream checks a Kinesis video stream config that differs from the instance's is
// an error, not sent, and that the rest of the file is restored: Connect adds the instance's alias to the prefix it's given, so the backed-up prefix can't be
// sent back as it is
func TestRestoreStorageConfigsSkipsVideoStream(t *testing.T) {
	media := testStorageConfigs()[types.InstanceStorageResourceTypeMediaStreams][0]
	media.KinesisVideoStreamConfig.RetentionPeriodHours = 48
	data := storageData(t, map[types.InstanceStorageResourceType][]types.InstanceStorageConfig{
		types.InstanceStorageResourceTypeMediaStreams: {media},
	})
	dst := &fakeConnect{}
	err := restoreIntegration(t, StorageConfigs, data, dst, testInstanceID, false)
	if err == nil || !strings.Contains(err.Error(), "video stream prefix") {
		t.Errorf("Restore() = %v, want an error saying the video stream config isn't restored", err)
	}
	checkCalls(t, "video stream", dst.calls, nil)
}

// TestRestoreAuthenticationProfileKeepsUnset checks an update names the instance's own value of each setting the backup
// leaves unset, so none is cleared were Connect to take one left out as empty
func TestRestoreAuthenticationProfileKeepsUnset(t *testing.T) {
	profiles := testAuthProfiles()
	profiles[0].AllowedIps, profiles[0].BlockedIps = []string{"198.51.100.0/24"}, []string{"203.0.113.0/24"}
	for _, held := range []string{`"SessionInactivityDuration":45`, `"SessionInactivityDuration":45,"AllowedIps":[],"BlockedIps":[]`} {
		for _, removeExtras := range []bool{false, true} {
			dst := &fakeConnect{integrationsFake: &fakeIntegrations{authProfiles: profiles}}
			data := `[{"Id":"` + testAuthProfileID + `","Name":"Default",` + held + `}]`
			if err := restoreIntegration(t, AuthenticationProfiles, data, dst, testInstanceID, removeExtras); err != nil {
				t.Fatal(err)
			}
			checkCalls(t, held, dst.calls, []interface{}{&connect.UpdateAuthenticationProfileInput{
				InstanceId: aws.String(testInstanceID), AuthenticationProfileId: aws.String(testAuthProfileID),
				Name: aws.String("Default"), Description: profiles[0].Description, AllowedIps: profiles[0].AllowedIps,
				BlockedIps: profiles[0].BlockedIps, SessionInactivityDuration: aws.Int32(45),
				SessionInactivityHandlingEnabled: aws.Bool(true)}})
		}
	}

	// Nor is an empty value sent, which Connect's API reference doesn't allow
	profiles[0].Description, profiles[0].SessionInactivityDuration = aws.String(""), aws.Int32(0)
	profiles[0].AllowedIps, profiles[0].BlockedIps = []string{}, []string{}
	dst := &fakeConnect{integrationsFake: &fakeIntegrations{authProfiles: profiles}}
	data := `[{"Id":"` + testAuthProfileID + `","Name":"Renamed"}]`
	if err := restoreIntegration(t, AuthenticationProfiles, data, dst, testInstanceID, false); err != nil {
		t.Fatal(err)
	}
	checkCalls(t, "empty values", dst.calls, []interface{}{&connect.UpdateAuthenticationProfileInput{
		InstanceId: aws.String(testInstanceID), AuthenticationProfileId: aws.String(testAuthProfileID),
		Name: aws.String("Renamed"), SessionInactivityHandlingEnabled: aws.Bool(true)}})
}

// TestRestoreAuthenticationProfileOnlyWhatsHeld checks a backup holding only some settings is the same as an instance
// profile that matches it in them, whatever else that profile has: nothing is sent
func TestRestoreAuthenticationProfileOnlyWhatsHeld(t *testing.T) {
	dst := &fakeConnect{}
	data := `[{"Id":"` + testAuthProfileID + `","Name":"Default","SessionInactivityDuration":30}]`
	if err := restoreIntegration(t, AuthenticationProfiles, data, dst, testInstanceID, false); err != nil {
		t.Fatal(err)
	}
	checkCalls(t, "only what's held", dst.calls, nil)
}

// TestRestoreBackupGoesOnPastIntegrationFailure checks a whole-backup restore passes over an integration config file
// whose restore fails (a call the role may not make, say), restores the rest and ends with ErrSkipped naming it
func TestRestoreBackupGoesOnPastIntegrationFailure(t *testing.T) {
	target := targetFrom(t, append(slices.Clone(restorable), notRestorable...)...)
	target.authProfileErr = &types.AccessDeniedException{Message: aws.String("not allowed")}
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: goldenBackup, ConnectSvc: target}
	err := cr.RestoreBackup(context.Background())
	if !errors.Is(err, ErrSkipped) || !strings.Contains(err.Error(), "authentication profile") {
		t.Fatalf("RestoreBackup() = %v, want ErrSkipped naming the authentication profile", err)
	}
	if names := target.writeNames(); !slices.Contains(names, "UpdateContactFlowContent") {
		t.Errorf("writes %q: the rest of the backup wasn't restored", names)
	}
}

// TestRestoreAuthenticationProfileIPRanges checks IP ranges added since the backup are kept (the backed-up ones the
// instance lacks are added), an empty backed-up list isn't sent, and --remove-extras sends the backed-up list as it is.
// An instance allowing every address (no allowed ranges) is left so, unless --remove-extras, and a backed-up range
// the instance now blocks isn't allowed again.
func TestRestoreAuthenticationProfileIPRanges(t *testing.T) {
	cases := []struct {
		name         string
		now, blocked []string // the instance's allowed and blocked ranges
		allowed      string
		removeExtras bool
		want         []string // AllowedIps sent; nil means no update
		update       bool
	}{
		{name: "range added since kept", now: []string{"198.51.100.0/24"}, allowed: `["192.0.2.0/24"]`, update: true,
			want: []string{"198.51.100.0/24", "192.0.2.0/24"}},
		{name: "empty list not sent", now: []string{"198.51.100.0/24"}, allowed: `[]`},
		{name: "remove extras replaces", now: []string{"198.51.100.0/24"}, allowed: `["192.0.2.0/24"]`,
			removeExtras: true, update: true, want: []string{"192.0.2.0/24"}},
		{name: "allow all kept", allowed: `["192.0.2.0/24"]`},
		{name: "allow all, remove extras replaces", allowed: `["192.0.2.0/24"]`, removeExtras: true, update: true,
			want: []string{"192.0.2.0/24"}},
		{name: "blocked range not allowed again", now: []string{"198.51.100.0/24"},
			blocked: []string{"203.0.113.0/24"}, allowed: `["192.0.2.0/24","203.0.113.0/24"]`, update: true,
			want: []string{"198.51.100.0/24", "192.0.2.0/24"}},
		{name: "only blocked ranges backed up", now: []string{"198.51.100.0/24"},
			blocked: []string{"203.0.113.0/24"}, allowed: `["203.0.113.0/24"]`},
		{name: "within a blocked range not allowed again", now: []string{"198.51.100.0/24"},
			blocked: []string{"203.0.113.0/24", "2001:db8::/32"},
			allowed: `["203.0.113.7/32","203.0.113.9","2001:db8:1::/48","192.0.2.1"]`, update: true,
			want: []string{"198.51.100.0/24", "192.0.2.1"}},
		{name: "partly blocked range allowed", now: []string{"198.51.100.0/24"}, blocked: []string{"203.0.113.7"},
			allowed: `["203.0.113.0/24"]`, update: true, want: []string{"198.51.100.0/24", "203.0.113.0/24"}},
		{name: "blocked range that isn't one", now: []string{"198.51.100.0/24"}, blocked: []string{"example"},
			allowed: `["example","192.0.2.0/24"]`, update: true, want: []string{"198.51.100.0/24", "192.0.2.0/24"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			profiles := testAuthProfiles()
			profiles[0].AllowedIps, profiles[0].BlockedIps = c.now, c.blocked
			dst := &fakeConnect{integrationsFake: &fakeIntegrations{authProfiles: profiles}}
			data := `[{"AllowedIps":` + c.allowed + `,"Id":"` + testAuthProfileID + `","Name":"Default"}]`
			if err := restoreIntegration(t, AuthenticationProfiles, data, dst, testInstanceID, c.removeExtras); err != nil {
				t.Fatal(err)
			}
			var got *connect.UpdateAuthenticationProfileInput
			for _, call := range dst.calls {
				if in, ok := call.(*connect.UpdateAuthenticationProfileInput); ok {
					got = in
				}
			}
			if !c.update {
				if got != nil {
					t.Fatalf("updated with %v, want no update", got.AllowedIps)
				}
				return
			}
			if got == nil || !slices.Equal(got.AllowedIps, c.want) || !slices.Equal(got.BlockedIps, c.blocked) {
				t.Fatalf("update %+v, want AllowedIps %v and the instance's BlockedIps, %v", got, c.want, c.blocked)
			}
		})
	}
}

// TestRestoreBackupOriginsAndKeysOwnInstanceOnly checks restore --all associates the backed-up approved origins and
// security keys in the instance the backup came from, and into another instance skips them, and the integration
// associations, saying so, as it does storage configs
func TestRestoreBackupOriginsAndKeysOwnInstanceOnly(t *testing.T) {
	for _, target := range []string{testInstanceID, targetInstanceID} {
		dst := &fakeConnect{integrationsFake: &fakeIntegrations{origins: []string{"https://example.net"},
			securityKeys: []types.SecurityKey{{AssociationId: aws.String("00000000-0000-0000-0000-0000000000aa"),
				Key: aws.String("other key")}}}}
		// all: Source is the whole backup's folder, as restore --all gives it
		cr := ConnectRestore{ConnectInstanceId: aws.String(target), Source: goldenBackup, ConnectSvc: dst, all: true}
		m := cr.mapper(aws.String(testInstanceArn))
		var logged strings.Builder
		log.SetOutput(&logged)
		for _, element := range []ConnectElement{ApprovedOrigins, SecurityKeys, IntegrationAssociations} {
			if err := cr.integrationStep(context.Background(), m, element); err != nil {
				log.SetOutput(os.Stderr)
				t.Fatalf("%s into %s: %v", element, target, err)
			}
		}
		log.SetOutput(os.Stderr)
		if len(m.skipped) > 0 {
			t.Errorf("--all into %s skipped %q", target, m.skipped)
		}
		in := aws.String(target)
		var want []interface{}
		if target == testInstanceID {
			want = []interface{}{
				&connect.AssociateApprovedOriginInput{InstanceId: in, Origin: aws.String(testApprovedOrigin)},
				&connect.AssociateSecurityKeyInput{InstanceId: in, Key: aws.String(testSecurityKeyPEM)},
			}
		} else {
			for _, element := range []ConnectElement{ApprovedOrigins, SecurityKeys, IntegrationAssociations} {
				if msg := "Skipped " + string(element) + ": not restored into another instance by --all"; !strings.Contains(logged.String(), msg) {
					t.Errorf("into another instance, log %q lacks %q", logged.String(), msg)
				}
			}
		}
		checkCalls(t, "--all into "+target, dst.calls, want)
	}
}
