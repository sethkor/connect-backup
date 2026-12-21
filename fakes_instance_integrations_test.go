package connect_backup

import (
	"context"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// Fixture values of the instance's integration config
const (
	testStorageAssocID   = "00000000-0000-0000-0000-000000000030"
	testCTRAssocID       = "00000000-0000-0000-0000-000000000031"
	testMediaAssocID     = "00000000-0000-0000-0000-000000000032"
	testSecurityKeyID    = "00000000-0000-0000-0000-000000000033"
	testIntegrationID    = "00000000-0000-0000-0000-000000000034"
	testUseCaseID        = "00000000-0000-0000-0000-000000000035"
	testAuthProfileID    = "00000000-0000-0000-0000-000000000036"
	testKMSKeyArn        = "arn:aws:kms:us-east-1:000000000000:key/00000000-0000-0000-0000-000000000037"
	testStreamArn        = "arn:aws:kinesis:us-east-1:000000000000:stream/example-stream"
	testIntegrationArn   = "arn:aws:app-integrations:us-east-1:000000000000:event-integration/example-events"
	testApprovedOrigin   = "https://example.com"
	testSecurityKeyPEM   = "example public key, PEM in a real backup"
	testAttachmentMaxLen = int64(20971520)
)

// fakeIntegrations is what a fakeConnect's integration config lists answer with in place of the defaults: each field
// that's nil keeps its default, and an empty one answers with none. storageErrs makes one resource type's list fail.
type fakeIntegrations struct {
	storage              map[types.InstanceStorageResourceType][]types.InstanceStorageConfig
	storageErrs          map[types.InstanceStorageResourceType]error
	origins              []string
	securityKeys         []types.SecurityKey
	associations         []types.IntegrationAssociationSummary
	useCases             map[string][]types.UseCase // by integration association ID
	authProfiles         []types.AuthenticationProfile
	attachedFilesConfigs []types.AttachedFilesConfigurationSummary
}

func testStorageConfigs() map[types.InstanceStorageResourceType][]types.InstanceStorageConfig {
	return map[types.InstanceStorageResourceType][]types.InstanceStorageConfig{
		types.InstanceStorageResourceTypeCallRecordings: {{
			AssociationId: aws.String(testStorageAssocID),
			StorageType:   types.StorageTypeS3,
			S3Config: &types.S3Config{
				BucketName:       aws.String(testBucket),
				BucketPrefix:     aws.String("connect/example-instance/CallRecordings"),
				EncryptionConfig: &types.EncryptionConfig{EncryptionType: types.EncryptionTypeKms, KeyId: aws.String(testKMSKeyArn)},
			},
		}},
		types.InstanceStorageResourceTypeContactTraceRecords: {{
			AssociationId:       aws.String(testCTRAssocID),
			StorageType:         types.StorageTypeKinesisStream,
			KinesisStreamConfig: &types.KinesisStreamConfig{StreamArn: aws.String(testStreamArn)},
		}},
		types.InstanceStorageResourceTypeMediaStreams: {{
			AssociationId: aws.String(testMediaAssocID),
			StorageType:   types.StorageTypeKinesisVideoStream,
			KinesisVideoStreamConfig: &types.KinesisVideoStreamConfig{
				Prefix:               aws.String("example-instance"),
				RetentionPeriodHours: 24,
				EncryptionConfig:     &types.EncryptionConfig{EncryptionType: types.EncryptionTypeKms, KeyId: aws.String(testKMSKeyArn)},
			},
		}},
	}
}

func testSecurityKeys() []types.SecurityKey {
	return []types.SecurityKey{{
		AssociationId: aws.String(testSecurityKeyID),
		CreationTime:  aws.Time(time.Unix(1700000000, 0)),
		Key:           aws.String(testSecurityKeyPEM),
	}}
}

func testIntegrationAssociations() []types.IntegrationAssociationSummary {
	return []types.IntegrationAssociationSummary{{
		InstanceId:                aws.String(testInstanceID),
		IntegrationArn:            aws.String(testIntegrationArn),
		IntegrationAssociationArn: aws.String(testInstanceArn + "/integration-association/" + testIntegrationID),
		IntegrationAssociationId:  aws.String(testIntegrationID),
		IntegrationType:           types.IntegrationTypeEvent,
		SourceApplicationName:     aws.String("example-app"),
		SourceApplicationUrl:      aws.String("https://example.com/app"),
		SourceType:                types.SourceTypeZendesk,
	}}
}

func testUseCases() map[string][]types.UseCase {
	return map[string][]types.UseCase{testIntegrationID: {{
		UseCaseArn:  aws.String(testInstanceArn + "/use-case/" + testUseCaseID),
		UseCaseId:   aws.String(testUseCaseID),
		UseCaseType: types.UseCaseTypeRulesEvaluation,
	}}}
}

func testAuthProfiles() []types.AuthenticationProfile {
	return []types.AuthenticationProfile{{
		Arn:                              aws.String(testInstanceArn + "/authentication-profile/" + testAuthProfileID),
		Description:                      aws.String("The default authentication profile"),
		Id:                               aws.String(testAuthProfileID),
		IsDefault:                        true,
		MaxSessionDuration:               aws.Int32(720),
		Name:                             aws.String("Default"),
		PeriodicSessionDuration:          aws.Int32(60),
		SessionInactivityDuration:        aws.Int32(30),
		SessionInactivityHandlingEnabled: aws.Bool(true),
	}}
}

func testAttachedFilesConfigs() []types.AttachedFilesConfigurationSummary {
	return []types.AttachedFilesConfigurationSummary{{
		AttachmentScope: types.AttachmentScopeChat,
		ExtensionConfiguration: &types.ExtensionConfiguration{AllowedExtensions: []types.AllowedExtension{
			{Extension: aws.String("pdf")}, {Extension: aws.String("png")},
		}},
		InstanceId:              aws.String(testInstanceID),
		MaximumSizeLimitInBytes: aws.Int64(testAttachmentMaxLen),
	}}
}

// integrations is f's integration config: the overrides in f.integrationsFake, the defaults for the rest
func (f *fakeConnect) integrations() fakeIntegrations {
	got := fakeIntegrations{}
	if f.integrationsFake != nil {
		got = *f.integrationsFake
	}
	if got.storage == nil {
		got.storage = testStorageConfigs()
	}
	if got.origins == nil {
		got.origins = []string{testApprovedOrigin}
	}
	if got.securityKeys == nil {
		got.securityKeys = testSecurityKeys()
	}
	if got.associations == nil {
		got.associations = testIntegrationAssociations()
	}
	if got.useCases == nil {
		got.useCases = testUseCases()
	}
	if got.authProfiles == nil {
		got.authProfiles = testAuthProfiles()
	}
	if got.attachedFilesConfigs == nil {
		got.attachedFilesConfigs = testAttachedFilesConfigs()
	}
	return got
}

func (f *fakeConnect) ListInstanceStorageConfigs(_ context.Context, in *connect.ListInstanceStorageConfigsInput, _ ...func(*connect.Options)) (*connect.ListInstanceStorageConfigsOutput, error) {
	if err := f.errs["ListInstanceStorageConfigs"]; err != nil {
		return nil, err
	}
	i := f.integrations()
	if err := i.storageErrs[in.ResourceType]; err != nil {
		return nil, err
	}
	return &connect.ListInstanceStorageConfigsOutput{StorageConfigs: i.storage[in.ResourceType]}, nil
}

func (f *fakeConnect) ListApprovedOrigins(_ context.Context, _ *connect.ListApprovedOriginsInput, _ ...func(*connect.Options)) (*connect.ListApprovedOriginsOutput, error) {
	if err := f.errs["ListApprovedOrigins"]; err != nil {
		return nil, err
	}
	return &connect.ListApprovedOriginsOutput{Origins: f.integrations().origins}, nil
}

func (f *fakeConnect) ListSecurityKeys(_ context.Context, _ *connect.ListSecurityKeysInput, _ ...func(*connect.Options)) (*connect.ListSecurityKeysOutput, error) {
	if err := f.errs["ListSecurityKeys"]; err != nil {
		return nil, err
	}
	return &connect.ListSecurityKeysOutput{SecurityKeys: f.integrations().securityKeys}, nil
}

func (f *fakeConnect) ListIntegrationAssociations(_ context.Context, _ *connect.ListIntegrationAssociationsInput, _ ...func(*connect.Options)) (*connect.ListIntegrationAssociationsOutput, error) {
	if err := f.errs["ListIntegrationAssociations"]; err != nil {
		return nil, err
	}
	return &connect.ListIntegrationAssociationsOutput{IntegrationAssociationSummaryList: f.integrations().associations}, nil
}

func (f *fakeConnect) ListUseCases(_ context.Context, in *connect.ListUseCasesInput, _ ...func(*connect.Options)) (*connect.ListUseCasesOutput, error) {
	if err := f.errs["ListUseCases"]; err != nil {
		return nil, err
	}
	return &connect.ListUseCasesOutput{UseCaseSummaryList: f.integrations().useCases[aws.ToString(in.IntegrationAssociationId)]}, nil
}

func (f *fakeConnect) ListAuthenticationProfiles(_ context.Context, _ *connect.ListAuthenticationProfilesInput, _ ...func(*connect.Options)) (*connect.ListAuthenticationProfilesOutput, error) {
	if err := f.errs["ListAuthenticationProfiles"]; err != nil {
		return nil, err
	}
	var list []types.AuthenticationProfileSummary
	for _, p := range f.integrations().authProfiles {
		list = append(list, types.AuthenticationProfileSummary{Arn: p.Arn, Id: p.Id, IsDefault: p.IsDefault, Name: p.Name})
	}
	return &connect.ListAuthenticationProfilesOutput{AuthenticationProfileSummaryList: list}, nil
}

func (f *fakeConnect) DescribeAuthenticationProfile(_ context.Context, in *connect.DescribeAuthenticationProfileInput, _ ...func(*connect.Options)) (*connect.DescribeAuthenticationProfileOutput, error) {
	if err := f.errs["DescribeAuthenticationProfile"]; err != nil {
		return nil, err
	}
	for _, p := range f.integrations().authProfiles {
		if aws.ToString(p.Id) == aws.ToString(in.AuthenticationProfileId) {
			return &connect.DescribeAuthenticationProfileOutput{AuthenticationProfile: &p}, nil
		}
	}
	return nil, &types.ResourceNotFoundException{Message: aws.String("no such authentication profile")}
}

func (f *fakeConnect) ListAttachedFilesConfigurations(_ context.Context, _ *connect.ListAttachedFilesConfigurationsInput, _ ...func(*connect.Options)) (*connect.ListAttachedFilesConfigurationsOutput, error) {
	if err := f.errs["ListAttachedFilesConfigurations"]; err != nil {
		return nil, err
	}
	return &connect.ListAttachedFilesConfigurationsOutput{AttachedFilesConfigurations: f.integrations().attachedFilesConfigs}, nil
}
