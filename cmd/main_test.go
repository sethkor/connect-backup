package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
	"github.com/aws/aws-sdk-go-v2/service/lexmodelsv2"
	lextypes "github.com/aws/aws-sdk-go-v2/service/lexmodelsv2/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
	"github.com/sethkor/connect-backup"
)

// Fixture IDs: obviously fake, so nothing here looks like a real instance or account.
const (
	testInstanceID  = "00000000-0000-0000-0000-000000000000"
	testDemoFlowID  = "00000000-0000-0000-0000-000000000001"
	testFlowID      = "00000000-0000-0000-0000-000000000002"
	testUserID      = "00000000-0000-0000-0000-000000000003"
	testQueueID     = "00000000-0000-0000-0000-000000000006"
	testProfileID   = "00000000-0000-0000-0000-000000000007"
	testHoursID     = "00000000-0000-0000-0000-000000000005"
	testNewHoursID  = "00000000-0000-0000-0000-000000000109"
	testBucket      = "example-bucket"
	testInstanceArn = "arn:aws:connect:us-east-1:000000000000:instance/" + testInstanceID
)

var errBoom = errors.New("boom: the Connect call failed")

// fakeConnect is an instance holding a demo flow, a flow of its own, one user, one routing profile with one queue and
// one hours of operation with no overrides or child hours; every other list is empty. errs makes a call fail: the
// error under the method's name is its answer. calls records the methods called, in order, and inputs the restore and
// rename calls' inputs. A call it doesn't implement panics through the nil embedded interface. (The root package's
// fakes are in its _test files, which other packages can't import.)
type fakeConnect struct {
	connect_backup.ConnectAPI
	bots   []types.LexBotConfig // the Lex V2 bots ListBots gives
	errs   map[string]error
	calls  []string
	inputs []interface{}
}

// call records method and gives its error, if errs has one
func (f *fakeConnect) call(method string) error {
	f.calls = append(f.calls, method)
	return f.errs[method]
}

// change records a restore or rename call and its input
func (f *fakeConnect) change(method string, in interface{}) error {
	if err := f.call(method); err != nil {
		return err
	}
	f.inputs = append(f.inputs, in)
	return nil
}

func (f *fakeConnect) ListInstances(_ context.Context, _ *connect.ListInstancesInput, _ ...func(*connect.Options)) (*connect.ListInstancesOutput, error) {
	if err := f.call("ListInstances"); err != nil {
		return nil, err
	}
	return &connect.ListInstancesOutput{InstanceSummaryList: []types.InstanceSummary{{
		Id: aws.String(testInstanceID), InstanceAlias: aws.String("example-instance"),
	}}}, nil
}

func (f *fakeConnect) DescribeInstance(_ context.Context, in *connect.DescribeInstanceInput, _ ...func(*connect.Options)) (*connect.DescribeInstanceOutput, error) {
	if err := f.call("DescribeInstance"); err != nil {
		return nil, err
	}
	return &connect.DescribeInstanceOutput{Instance: &types.Instance{Id: in.InstanceId,
		Arn: aws.String("arn:aws:connect:us-east-1:000000000000:instance/" + aws.ToString(in.InstanceId))}}, nil
}

func (f *fakeConnect) ListInstanceAttributes(_ context.Context, _ *connect.ListInstanceAttributesInput, _ ...func(*connect.Options)) (*connect.ListInstanceAttributesOutput, error) {
	return &connect.ListInstanceAttributesOutput{}, f.call("ListInstanceAttributes")
}

func (f *fakeConnect) ListLambdaFunctions(_ context.Context, _ *connect.ListLambdaFunctionsInput, _ ...func(*connect.Options)) (*connect.ListLambdaFunctionsOutput, error) {
	return &connect.ListLambdaFunctionsOutput{}, f.call("ListLambdaFunctions")
}

func (f *fakeConnect) ListLexBots(_ context.Context, _ *connect.ListLexBotsInput, _ ...func(*connect.Options)) (*connect.ListLexBotsOutput, error) {
	return &connect.ListLexBotsOutput{}, f.call("ListLexBots")
}

func (f *fakeConnect) ListBots(_ context.Context, _ *connect.ListBotsInput, _ ...func(*connect.Options)) (*connect.ListBotsOutput, error) {
	return &connect.ListBotsOutput{LexBots: f.bots}, f.call("ListBots")
}

func (f *fakeConnect) ListPrompts(_ context.Context, _ *connect.ListPromptsInput, _ ...func(*connect.Options)) (*connect.ListPromptsOutput, error) {
	return &connect.ListPromptsOutput{}, f.call("ListPrompts")
}

func (f *fakeConnect) ListHoursOfOperations(_ context.Context, _ *connect.ListHoursOfOperationsInput, _ ...func(*connect.Options)) (*connect.ListHoursOfOperationsOutput, error) {
	return &connect.ListHoursOfOperationsOutput{HoursOfOperationSummaryList: []types.HoursOfOperationSummary{{
		Id: aws.String(testHoursID), Name: aws.String("example-hours"),
	}}}, f.call("ListHoursOfOperations")
}

func (f *fakeConnect) DescribeHoursOfOperation(_ context.Context, _ *connect.DescribeHoursOfOperationInput, _ ...func(*connect.Options)) (*connect.DescribeHoursOfOperationOutput, error) {
	return &connect.DescribeHoursOfOperationOutput{HoursOfOperation: &types.HoursOfOperation{
		HoursOfOperationId: aws.String(testHoursID), Name: aws.String("example-hours"), TimeZone: aws.String("UTC"),
	}}, f.call("DescribeHoursOfOperation")
}

func (f *fakeConnect) ListHoursOfOperationOverrides(_ context.Context, _ *connect.ListHoursOfOperationOverridesInput, _ ...func(*connect.Options)) (*connect.ListHoursOfOperationOverridesOutput, error) {
	return &connect.ListHoursOfOperationOverridesOutput{}, f.call("ListHoursOfOperationOverrides")
}

func (f *fakeConnect) ListChildHoursOfOperations(_ context.Context, _ *connect.ListChildHoursOfOperationsInput, _ ...func(*connect.Options)) (*connect.ListChildHoursOfOperationsOutput, error) {
	return &connect.ListChildHoursOfOperationsOutput{}, f.call("ListChildHoursOfOperations")
}

func (f *fakeConnect) UpdateHoursOfOperation(_ context.Context, in *connect.UpdateHoursOfOperationInput, _ ...func(*connect.Options)) (*connect.UpdateHoursOfOperationOutput, error) {
	return &connect.UpdateHoursOfOperationOutput{}, f.change("UpdateHoursOfOperation", in)
}

func (f *fakeConnect) CreateHoursOfOperation(_ context.Context, in *connect.CreateHoursOfOperationInput, _ ...func(*connect.Options)) (*connect.CreateHoursOfOperationOutput, error) {
	return &connect.CreateHoursOfOperationOutput{HoursOfOperationId: aws.String(testNewHoursID)}, f.change("CreateHoursOfOperation", in)
}

func (f *fakeConnect) ListQuickConnects(_ context.Context, _ *connect.ListQuickConnectsInput, _ ...func(*connect.Options)) (*connect.ListQuickConnectsOutput, error) {
	return &connect.ListQuickConnectsOutput{}, f.call("ListQuickConnects")
}

// The flows have no aliases and one version, which only a backup of every version lists
func (f *fakeConnect) ListContactFlowAliases(_ context.Context, _ *connect.ListContactFlowAliasesInput, _ ...func(*connect.Options)) (*connect.ListContactFlowAliasesOutput, error) {
	return &connect.ListContactFlowAliasesOutput{}, f.call("ListContactFlowAliases")
}

func (f *fakeConnect) ListContactFlowVersions(_ context.Context, _ *connect.ListContactFlowVersionsInput, _ ...func(*connect.Options)) (*connect.ListContactFlowVersionsOutput, error) {
	return &connect.ListContactFlowVersionsOutput{ContactFlowVersionSummaryList: []types.ContactFlowVersionSummary{
		{Version: aws.Int64(1)}}}, f.call("ListContactFlowVersions")
}

func (f *fakeConnect) ListContactFlowModules(_ context.Context, _ *connect.ListContactFlowModulesInput, _ ...func(*connect.Options)) (*connect.ListContactFlowModulesOutput, error) {
	return &connect.ListContactFlowModulesOutput{}, f.call("ListContactFlowModules")
}

func (f *fakeConnect) ListUserHierarchyGroups(_ context.Context, _ *connect.ListUserHierarchyGroupsInput, _ ...func(*connect.Options)) (*connect.ListUserHierarchyGroupsOutput, error) {
	return &connect.ListUserHierarchyGroupsOutput{}, f.call("ListUserHierarchyGroups")
}

func (f *fakeConnect) DescribeUserHierarchyStructure(_ context.Context, _ *connect.DescribeUserHierarchyStructureInput, _ ...func(*connect.Options)) (*connect.DescribeUserHierarchyStructureOutput, error) {
	return &connect.DescribeUserHierarchyStructureOutput{HierarchyStructure: &types.HierarchyStructure{}},
		f.call("DescribeUserHierarchyStructure")
}

func (f *fakeConnect) ListQueues(_ context.Context, _ *connect.ListQueuesInput, _ ...func(*connect.Options)) (*connect.ListQueuesOutput, error) {
	return &connect.ListQueuesOutput{}, f.call("ListQueues")
}

func (f *fakeConnect) ListSecurityProfiles(_ context.Context, _ *connect.ListSecurityProfilesInput, _ ...func(*connect.Options)) (*connect.ListSecurityProfilesOutput, error) {
	return &connect.ListSecurityProfilesOutput{}, f.call("ListSecurityProfiles")
}

func (f *fakeConnect) ListAgentStatuses(_ context.Context, _ *connect.ListAgentStatusesInput, _ ...func(*connect.Options)) (*connect.ListAgentStatusesOutput, error) {
	return &connect.ListAgentStatusesOutput{}, f.call("ListAgentStatuses")
}

func (f *fakeConnect) ListRules(_ context.Context, _ *connect.ListRulesInput, _ ...func(*connect.Options)) (*connect.ListRulesOutput, error) {
	return &connect.ListRulesOutput{}, f.call("ListRules")
}

func (f *fakeConnect) ListEvaluationForms(_ context.Context, _ *connect.ListEvaluationFormsInput, _ ...func(*connect.Options)) (*connect.ListEvaluationFormsOutput, error) {
	return &connect.ListEvaluationFormsOutput{}, f.call("ListEvaluationForms")
}

func (f *fakeConnect) ListPredefinedAttributes(_ context.Context, _ *connect.ListPredefinedAttributesInput, _ ...func(*connect.Options)) (*connect.ListPredefinedAttributesOutput, error) {
	return &connect.ListPredefinedAttributesOutput{}, f.call("ListPredefinedAttributes")
}

func (f *fakeConnect) ListTaskTemplates(_ context.Context, _ *connect.ListTaskTemplatesInput, _ ...func(*connect.Options)) (*connect.ListTaskTemplatesOutput, error) {
	return &connect.ListTaskTemplatesOutput{}, f.call("ListTaskTemplates")
}

func (f *fakeConnect) SearchEmailAddresses(_ context.Context, _ *connect.SearchEmailAddressesInput, _ ...func(*connect.Options)) (*connect.SearchEmailAddressesOutput, error) {
	return &connect.SearchEmailAddressesOutput{}, f.call("SearchEmailAddresses")
}

func (f *fakeConnect) ListTrafficDistributionGroups(_ context.Context, _ *connect.ListTrafficDistributionGroupsInput, _ ...func(*connect.Options)) (*connect.ListTrafficDistributionGroupsOutput, error) {
	return &connect.ListTrafficDistributionGroupsOutput{}, f.call("ListTrafficDistributionGroups")
}

func (f *fakeConnect) ListDataTables(_ context.Context, _ *connect.ListDataTablesInput, _ ...func(*connect.Options)) (*connect.ListDataTablesOutput, error) {
	return &connect.ListDataTablesOutput{}, f.call("ListDataTables")
}

func (f *fakeConnect) ListMetrics(_ context.Context, _ *connect.ListMetricsInput, _ ...func(*connect.Options)) (*connect.ListMetricsOutput, error) {
	return &connect.ListMetricsOutput{}, f.call("ListMetrics")
}

func (f *fakeConnect) ListNotifications(_ context.Context, _ *connect.ListNotificationsInput, _ ...func(*connect.Options)) (*connect.ListNotificationsOutput, error) {
	return &connect.ListNotificationsOutput{}, f.call("ListNotifications")
}

func (f *fakeConnect) ListWorkspaces(_ context.Context, _ *connect.ListWorkspacesInput, _ ...func(*connect.Options)) (*connect.ListWorkspacesOutput, error) {
	return &connect.ListWorkspacesOutput{}, f.call("ListWorkspaces")
}

func (f *fakeConnect) ListTestCases(_ context.Context, _ *connect.ListTestCasesInput, _ ...func(*connect.Options)) (*connect.ListTestCasesOutput, error) {
	return &connect.ListTestCasesOutput{}, f.call("ListTestCases")
}

func (f *fakeConnect) ListExtractionDefinitions(_ context.Context, _ *connect.ListExtractionDefinitionsInput, _ ...func(*connect.Options)) (*connect.ListExtractionDefinitionsOutput, error) {
	return &connect.ListExtractionDefinitionsOutput{}, f.call("ListExtractionDefinitions")
}

func (f *fakeConnect) ListViews(_ context.Context, _ *connect.ListViewsInput, _ ...func(*connect.Options)) (*connect.ListViewsOutput, error) {
	return &connect.ListViewsOutput{}, f.call("ListViews")
}

func (f *fakeConnect) ListUserProficiencies(_ context.Context, _ *connect.ListUserProficienciesInput, _ ...func(*connect.Options)) (*connect.ListUserProficienciesOutput, error) {
	return &connect.ListUserProficienciesOutput{}, f.call("ListUserProficiencies")
}

func (f *fakeConnect) ListRoutingProfileManualAssignmentQueues(_ context.Context, _ *connect.ListRoutingProfileManualAssignmentQueuesInput, _ ...func(*connect.Options)) (*connect.ListRoutingProfileManualAssignmentQueuesOutput, error) {
	return &connect.ListRoutingProfileManualAssignmentQueuesOutput{}, f.call("ListRoutingProfileManualAssignmentQueues")
}

func (f *fakeConnect) SearchVocabularies(_ context.Context, _ *connect.SearchVocabulariesInput, _ ...func(*connect.Options)) (*connect.SearchVocabulariesOutput, error) {
	return &connect.SearchVocabulariesOutput{}, f.call("SearchVocabularies")
}

func (f *fakeConnect) ListDefaultVocabularies(_ context.Context, _ *connect.ListDefaultVocabulariesInput, _ ...func(*connect.Options)) (*connect.ListDefaultVocabulariesOutput, error) {
	return &connect.ListDefaultVocabulariesOutput{}, f.call("ListDefaultVocabularies")
}

func (f *fakeConnect) ListInstanceStorageConfigs(_ context.Context, _ *connect.ListInstanceStorageConfigsInput, _ ...func(*connect.Options)) (*connect.ListInstanceStorageConfigsOutput, error) {
	return &connect.ListInstanceStorageConfigsOutput{}, f.call("ListInstanceStorageConfigs")
}

func (f *fakeConnect) ListApprovedOrigins(_ context.Context, _ *connect.ListApprovedOriginsInput, _ ...func(*connect.Options)) (*connect.ListApprovedOriginsOutput, error) {
	return &connect.ListApprovedOriginsOutput{}, f.call("ListApprovedOrigins")
}

func (f *fakeConnect) ListSecurityKeys(_ context.Context, _ *connect.ListSecurityKeysInput, _ ...func(*connect.Options)) (*connect.ListSecurityKeysOutput, error) {
	return &connect.ListSecurityKeysOutput{}, f.call("ListSecurityKeys")
}

func (f *fakeConnect) ListIntegrationAssociations(_ context.Context, _ *connect.ListIntegrationAssociationsInput, _ ...func(*connect.Options)) (*connect.ListIntegrationAssociationsOutput, error) {
	return &connect.ListIntegrationAssociationsOutput{}, f.call("ListIntegrationAssociations")
}

func (f *fakeConnect) ListAuthenticationProfiles(_ context.Context, _ *connect.ListAuthenticationProfilesInput, _ ...func(*connect.Options)) (*connect.ListAuthenticationProfilesOutput, error) {
	return &connect.ListAuthenticationProfilesOutput{}, f.call("ListAuthenticationProfiles")
}

func (f *fakeConnect) ListAttachedFilesConfigurations(_ context.Context, _ *connect.ListAttachedFilesConfigurationsInput, _ ...func(*connect.Options)) (*connect.ListAttachedFilesConfigurationsOutput, error) {
	return &connect.ListAttachedFilesConfigurationsOutput{}, f.call("ListAttachedFilesConfigurations")
}

func (f *fakeConnect) ListPhoneNumbersV2(_ context.Context, _ *connect.ListPhoneNumbersV2Input, _ ...func(*connect.Options)) (*connect.ListPhoneNumbersV2Output, error) {
	return &connect.ListPhoneNumbersV2Output{}, f.call("ListPhoneNumbersV2")
}

func (f *fakeConnect) SearchContactFlows(_ context.Context, _ *connect.SearchContactFlowsInput, _ ...func(*connect.Options)) (*connect.SearchContactFlowsOutput, error) {
	return &connect.SearchContactFlowsOutput{}, f.call("SearchContactFlows")
}

func (f *fakeConnect) ListContactFlows(_ context.Context, _ *connect.ListContactFlowsInput, _ ...func(*connect.Options)) (*connect.ListContactFlowsOutput, error) {
	if err := f.call("ListContactFlows"); err != nil {
		return nil, err
	}
	return &connect.ListContactFlowsOutput{ContactFlowSummaryList: []types.ContactFlowSummary{
		{Id: aws.String(testDemoFlowID), Name: aws.String("Default agent hold")},
		{Id: aws.String(testFlowID), Name: aws.String("example-flow")},
	}}, nil
}

func (f *fakeConnect) DescribeContactFlow(_ context.Context, in *connect.DescribeContactFlowInput, _ ...func(*connect.Options)) (*connect.DescribeContactFlowOutput, error) {
	if err := f.call("DescribeContactFlow"); err != nil {
		return nil, err
	}
	name := "example-flow"
	if aws.ToString(in.ContactFlowId) == testDemoFlowID {
		name = "Default agent hold"
	}
	return &connect.DescribeContactFlowOutput{ContactFlow: &types.ContactFlow{
		Arn:     aws.String(testInstanceArn + "/contact-flow/" + aws.ToString(in.ContactFlowId)),
		Content: aws.String(`{"Version":"2019-10-30","Actions":[]}`),
		Id:      in.ContactFlowId,
		Name:    aws.String(name),
		Type:    types.ContactFlowTypeContactFlow,
	}}, nil
}

func (f *fakeConnect) ListUsers(_ context.Context, _ *connect.ListUsersInput, _ ...func(*connect.Options)) (*connect.ListUsersOutput, error) {
	return &connect.ListUsersOutput{UserSummaryList: []types.UserSummary{{
		Id: aws.String(testUserID), Username: aws.String("example.user"),
	}}}, f.call("ListUsers")
}

func (f *fakeConnect) DescribeUser(_ context.Context, _ *connect.DescribeUserInput, _ ...func(*connect.Options)) (*connect.DescribeUserOutput, error) {
	return &connect.DescribeUserOutput{User: &types.User{
		Id:                 aws.String(testUserID),
		Username:           aws.String("example.user"),
		IdentityInfo:       &types.UserIdentityInfo{FirstName: aws.String("Example")},
		PhoneConfig:        &types.UserPhoneConfig{PhoneType: types.PhoneTypeSoftPhone},
		RoutingProfileId:   aws.String(testProfileID),
		SecurityProfileIds: []string{"00000000-0000-0000-0000-00000000000b"},
	}}, f.call("DescribeUser")
}

func (f *fakeConnect) ListRoutingProfiles(_ context.Context, _ *connect.ListRoutingProfilesInput, _ ...func(*connect.Options)) (*connect.ListRoutingProfilesOutput, error) {
	return &connect.ListRoutingProfilesOutput{RoutingProfileSummaryList: []types.RoutingProfileSummary{{
		Id: aws.String(testProfileID), Name: aws.String("example-routing-profile"),
	}}}, f.call("ListRoutingProfiles")
}

func (f *fakeConnect) DescribeRoutingProfile(_ context.Context, _ *connect.DescribeRoutingProfileInput, _ ...func(*connect.Options)) (*connect.DescribeRoutingProfileOutput, error) {
	return &connect.DescribeRoutingProfileOutput{RoutingProfile: &types.RoutingProfile{
		RoutingProfileId:       aws.String(testProfileID),
		Name:                   aws.String("example-routing-profile"),
		DefaultOutboundQueueId: aws.String(testQueueID),
	}}, f.call("DescribeRoutingProfile")
}

func (f *fakeConnect) ListRoutingProfileQueues(_ context.Context, _ *connect.ListRoutingProfileQueuesInput, _ ...func(*connect.Options)) (*connect.ListRoutingProfileQueuesOutput, error) {
	return &connect.ListRoutingProfileQueuesOutput{RoutingProfileQueueConfigSummaryList: []types.RoutingProfileQueueConfigSummary{{
		QueueId: aws.String(testQueueID), QueueName: aws.String("example-queue"), Channel: types.ChannelVoice,
		Priority: aws.Int32(1),
	}}}, f.call("ListRoutingProfileQueues")
}

func (f *fakeConnect) UpdateContactFlowName(_ context.Context, in *connect.UpdateContactFlowNameInput, _ ...func(*connect.Options)) (*connect.UpdateContactFlowNameOutput, error) {
	return &connect.UpdateContactFlowNameOutput{}, f.change("UpdateContactFlowName", in)
}

func (f *fakeConnect) UpdateContactFlowContent(_ context.Context, in *connect.UpdateContactFlowContentInput, _ ...func(*connect.Options)) (*connect.UpdateContactFlowContentOutput, error) {
	return &connect.UpdateContactFlowContentOutput{}, f.change("UpdateContactFlowContent", in)
}

func (f *fakeConnect) CreateContactFlow(_ context.Context, in *connect.CreateContactFlowInput, _ ...func(*connect.Options)) (*connect.CreateContactFlowOutput, error) {
	return &connect.CreateContactFlowOutput{}, f.change("CreateContactFlow", in)
}

func (f *fakeConnect) UpdateUserIdentityInfo(_ context.Context, in *connect.UpdateUserIdentityInfoInput, _ ...func(*connect.Options)) (*connect.UpdateUserIdentityInfoOutput, error) {
	return &connect.UpdateUserIdentityInfoOutput{}, f.change("UpdateUserIdentityInfo", in)
}

func (f *fakeConnect) UpdateUserSecurityProfiles(_ context.Context, in *connect.UpdateUserSecurityProfilesInput, _ ...func(*connect.Options)) (*connect.UpdateUserSecurityProfilesOutput, error) {
	return &connect.UpdateUserSecurityProfilesOutput{}, f.change("UpdateUserSecurityProfiles", in)
}

func (f *fakeConnect) UpdateUserPhoneConfig(_ context.Context, in *connect.UpdateUserPhoneConfigInput, _ ...func(*connect.Options)) (*connect.UpdateUserPhoneConfigOutput, error) {
	return &connect.UpdateUserPhoneConfigOutput{}, f.change("UpdateUserPhoneConfig", in)
}

func (f *fakeConnect) UpdateUserRoutingProfile(_ context.Context, in *connect.UpdateUserRoutingProfileInput, _ ...func(*connect.Options)) (*connect.UpdateUserRoutingProfileOutput, error) {
	return &connect.UpdateUserRoutingProfileOutput{}, f.change("UpdateUserRoutingProfile", in)
}

func (f *fakeConnect) UpdateUserHierarchy(_ context.Context, in *connect.UpdateUserHierarchyInput, _ ...func(*connect.Options)) (*connect.UpdateUserHierarchyOutput, error) {
	return &connect.UpdateUserHierarchyOutput{}, f.change("UpdateUserHierarchy", in)
}

func (f *fakeConnect) UpdateRoutingProfileName(_ context.Context, in *connect.UpdateRoutingProfileNameInput, _ ...func(*connect.Options)) (*connect.UpdateRoutingProfileNameOutput, error) {
	return &connect.UpdateRoutingProfileNameOutput{}, f.change("UpdateRoutingProfileName", in)
}

func (f *fakeConnect) UpdateRoutingProfileConcurrency(_ context.Context, in *connect.UpdateRoutingProfileConcurrencyInput, _ ...func(*connect.Options)) (*connect.UpdateRoutingProfileConcurrencyOutput, error) {
	return &connect.UpdateRoutingProfileConcurrencyOutput{}, f.change("UpdateRoutingProfileConcurrency", in)
}

func (f *fakeConnect) UpdateRoutingProfileDefaultOutboundQueue(_ context.Context, in *connect.UpdateRoutingProfileDefaultOutboundQueueInput, _ ...func(*connect.Options)) (*connect.UpdateRoutingProfileDefaultOutboundQueueOutput, error) {
	return &connect.UpdateRoutingProfileDefaultOutboundQueueOutput{}, f.change("UpdateRoutingProfileDefaultOutboundQueue", in)
}

func (f *fakeConnect) AssociateRoutingProfileQueues(_ context.Context, in *connect.AssociateRoutingProfileQueuesInput, _ ...func(*connect.Options)) (*connect.AssociateRoutingProfileQueuesOutput, error) {
	return &connect.AssociateRoutingProfileQueuesOutput{}, f.change("AssociateRoutingProfileQueues", in)
}

func (f *fakeConnect) UpdateRoutingProfileQueues(_ context.Context, in *connect.UpdateRoutingProfileQueuesInput, _ ...func(*connect.Options)) (*connect.UpdateRoutingProfileQueuesOutput, error) {
	return &connect.UpdateRoutingProfileQueuesOutput{}, f.change("UpdateRoutingProfileQueues", in)
}

// fakeS3 is an in-memory bucket, keyed by bucket and the exact object key
type fakeS3 struct {
	connect_backup.S3API
	objects map[string][]byte
	puts    []*s3.PutObjectInput
}

func newFakeS3() *fakeS3 { return &fakeS3{objects: map[string][]byte{}} }

func (f *fakeS3) PutObject(_ context.Context, in *s3.PutObjectInput, _ ...func(*s3.Options)) (*s3.PutObjectOutput, error) {
	body, err := io.ReadAll(in.Body)
	if err != nil {
		return nil, err
	}
	f.puts = append(f.puts, in)
	f.objects[aws.ToString(in.Bucket)+"\x00"+aws.ToString(in.Key)] = body
	return &s3.PutObjectOutput{}, nil
}

func (f *fakeS3) GetObject(_ context.Context, in *s3.GetObjectInput, _ ...func(*s3.Options)) (*s3.GetObjectOutput, error) {
	body, ok := f.objects[aws.ToString(in.Bucket)+"\x00"+aws.ToString(in.Key)]
	if !ok {
		return nil, &s3types.NoSuchKey{Message: aws.String("no such key: " + aws.ToString(in.Key))}
	}
	return &s3.GetObjectOutput{Body: io.NopCloser(bytes.NewReader(body))}, nil
}

// fakeLex is Lex giving every bot and alias the same names, or failing every call with err. It can't export: exports counts
// the times it was asked to.
type fakeLex struct {
	connect_backup.LexAPI
	err     error
	exports int
	// onExport, when set, has an export made, and is called with the context of the wait for it. deleted counts those deleted.
	onExport func(context.Context)
	deleted  int
}

func (f *fakeLex) CreateExport(_ context.Context, _ *lexmodelsv2.CreateExportInput, _ ...func(*lexmodelsv2.Options)) (*lexmodelsv2.CreateExportOutput, error) {
	f.exports++
	if f.onExport != nil {
		return &lexmodelsv2.CreateExportOutput{ExportId: aws.String("EXPORT")}, nil
	}
	return nil, errBoom
}

func (f *fakeLex) DescribeExport(ctx context.Context, _ *lexmodelsv2.DescribeExportInput, _ ...func(*lexmodelsv2.Options)) (*lexmodelsv2.DescribeExportOutput, error) {
	f.onExport(ctx)
	return nil, errBoom
}

func (f *fakeLex) DeleteExport(_ context.Context, _ *lexmodelsv2.DeleteExportInput, _ ...func(*lexmodelsv2.Options)) (*lexmodelsv2.DeleteExportOutput, error) {
	f.deleted++
	return &lexmodelsv2.DeleteExportOutput{}, nil
}

func (f *fakeLex) DescribeBot(_ context.Context, _ *lexmodelsv2.DescribeBotInput, _ ...func(*lexmodelsv2.Options)) (*lexmodelsv2.DescribeBotOutput, error) {
	return &lexmodelsv2.DescribeBotOutput{BotName: aws.String("ExampleV2Bot")}, f.err
}

func (f *fakeLex) DescribeBotAlias(_ context.Context, _ *lexmodelsv2.DescribeBotAliasInput, _ ...func(*lexmodelsv2.Options)) (*lexmodelsv2.DescribeBotAliasOutput, error) {
	return &lexmodelsv2.DescribeBotAliasOutput{BotAliasName: aws.String("live"), BotVersion: aws.String("3")}, f.err
}

// testRun is one run of the command line against fakes
type testRun struct {
	connect    *fakeConnect
	lex        *fakeLex
	lexRestore connect_backup.LexRestoreAPI
	s3         *fakeS3
	stderr     bytes.Buffer
	stdin      string // the answer to a confirmation
	terminal   func(*os.File) bool
	configErr  error
	loaded     bool   // the AWS configuration was loaded
	profile    string // the profile and region it was loaded with
	region     string
	clientsFor []aws.Config // the configurations the clients were made from
}

func newTestRun() *testRun {
	return &testRun{connect: &fakeConnect{}, lex: &fakeLex{}, s3: newFakeS3()}
}

func (r *testRun) run(args ...string) int {
	return run(context.Background(), args, r.deps())
}

// exitCalled is what testRun's terminate panics with: kingpin asked to exit with this status
type exitCalled int

func (r *testRun) deps() deps {
	return deps{
		loadConfig: func(_ context.Context, profile, region string) (aws.Config, error) {
			r.loaded, r.profile, r.region = true, profile, region
			return aws.Config{Region: "us-east-1"}, r.configErr
		},
		connect: func(cfg aws.Config) connect_backup.ConnectAPI {
			r.clientsFor = append(r.clientsFor, cfg)
			return r.connect
		},
		lex: func(cfg aws.Config) connect_backup.LexAPI {
			r.clientsFor = append(r.clientsFor, cfg)
			return r.lex
		},
		lexRestore: func(aws.Config) connect_backup.LexRestoreAPI { return r.lexRestore },
		s3: func(cfg aws.Config) connect_backup.S3API {
			r.clientsFor = append(r.clientsFor, cfg)
			return r.s3
		},
		stderr:    &r.stderr,
		stdin:     strings.NewReader(r.stdin),
		terminal:  r.terminal,
		terminate: func(code int) { panic(exitCalled(code)) },
	}
}

// TestRunExitsInKingpin checks no command, --help and --version print and exit 0 from inside kingpin, as before,
// without loading any AWS configuration
func TestRunExitsInKingpin(t *testing.T) {
	for _, args := range [][]string{nil, {"--help"}, {"backup", "--help"}, {"--version"}, {"-v"}} {
		r := newTestRun()
		var exited any
		captureStdout(t, func() {
			defer func() { exited = recover() }()
			r.run(args...)
		})
		if exited != exitCalled(0) {
			t.Errorf("%q: ended with %v, want kingpin's exit 0", args, exited)
		}
		if r.loaded {
			t.Errorf("%q: the AWS configuration was loaded", args)
		}
	}
}

// wantFiles checks each of files, slash-separated, exists under dir
func wantFiles(t *testing.T, dir string, files ...string) {
	t.Helper()
	for _, f := range files {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(f))); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
}

// filesIn lists the names in dir, which must exist
func filesIn(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// captureStdout runs fn with os.Stdout going to a pipe, and returns what it wrote
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	rd, wr, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = wr
	out := make(chan string)
	go func() {
		b, _ := io.ReadAll(rd)
		out <- string(b)
	}()
	fn()
	os.Stdout = old
	_ = wr.Close()
	return <-out
}

// TestRunBackupToFile checks backup --file writes the whole instance under the folder, with --profile and --region
// passed to the configuration
func TestRunBackupToFile(t *testing.T) {
	dir := t.TempDir()
	r := newTestRun()
	if code := r.run("--profile", "example", "--region", "us-east-1", "--instance", testInstanceID,
		"backup", "--file", dir); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, r.stderr.String())
	}
	if r.profile != "example" || r.region != "us-east-1" {
		t.Errorf("configuration loaded with profile %q, region %q", r.profile, r.region)
	}
	wantFiles(t, filepath.Join(dir, testInstanceID), "common/instance.json", "flows/example-flow.json",
		"users/example.user.json", "routing-profiles/example-routing-profile.json",
		"routing-profile-queues/"+testProfileID+".json", "hours-of-operation/example-hours.json")
	if files := filesIn(t, filepath.Join(dir, testInstanceID, "flows-raw")); len(files) != 0 {
		t.Errorf("flows-raw holds %q without --flows-raw", files)
	}
}

// TestRunBackupFlowsRaw checks --flows-raw adds the raw flows
func TestRunBackupFlowsRaw(t *testing.T) {
	dir := t.TempDir()
	if code := newTestRun().run("--instance", testInstanceID, "backup", "--file", dir, "--flows-raw"); code != 0 {
		t.Fatalf("exit %d", code)
	}
	wantFiles(t, filepath.Join(dir, testInstanceID), "flows/example-flow.json", "flows-raw/example-flow.json")
}

// TestRunBackupVersions checks --versions adds each flow's versions, which a flow with no alias otherwise has no file of
func TestRunBackupVersions(t *testing.T) {
	for _, versions := range []bool{false, true} {
		dir := t.TempDir()
		args := []string{"--instance", testInstanceID, "backup", "--file", dir}
		if versions {
			args = append(args, "--versions")
		}
		if code := newTestRun().run(args...); code != 0 {
			t.Fatalf("exit %d", code)
		}
		if files := filesIn(t, filepath.Join(dir, testInstanceID, "flow-versions")); (len(files) > 0) != versions {
			t.Errorf("--versions %v: flow-versions holds %q", versions, files)
		}
	}
}

// TestRunBackupToS3 checks backup --s3 puts every object under the URL's bucket and prefix, with the ACL only when
// --bucket-owner-full-control asks for it, through a client made from the loaded configuration
func TestRunBackupToS3(t *testing.T) {
	for _, owner := range []bool{false, true} {
		r := newTestRun()
		args := []string{"--instance", testInstanceID, "backup", "--s3", "s3://" + testBucket + "/prefix"}
		if owner {
			args = append(args, "--bucket-owner-full-control")
		}
		if code := r.run(args...); code != 0 {
			t.Fatalf("owner %v: exit %d, stderr %q", owner, code, r.stderr.String())
		}
		if len(r.s3.puts) == 0 {
			t.Fatalf("owner %v: nothing put", owner)
		}
		wantACL := s3types.ObjectCannedACL("")
		if owner {
			wantACL = s3types.ObjectCannedACLBucketOwnerFullControl
		}
		for _, p := range r.s3.puts {
			key := aws.ToString(p.Key)
			if aws.ToString(p.Bucket) != testBucket || !strings.HasPrefix(key, "prefix/"+testInstanceID+"/") {
				t.Errorf("owner %v: put s3://%s/%s, want it under s3://%s/prefix/%s/", owner,
					aws.ToString(p.Bucket), key, testBucket, testInstanceID)
			}
			if p.ACL != wantACL {
				t.Errorf("owner %v: %s put with ACL %q, want %q", owner, key, p.ACL, wantACL)
			}
		}
		if len(r.clientsFor) != 3 {
			t.Errorf("owner %v: %d clients made, want Connect, Lex and S3", owner, len(r.clientsFor))
		}
		for _, cfg := range r.clientsFor {
			if cfg.Region != "us-east-1" {
				t.Errorf("owner %v: a client made from region %q, not the loaded configuration's", owner, cfg.Region)
			}
		}
	}
}

// TestRunBackupToStdout checks backup with neither --file nor --s3 writes to stdout
func TestRunBackupToStdout(t *testing.T) {
	r := newTestRun()
	var code int
	out := captureStdout(t, func() { code = r.run("--instance", testInstanceID, "backup") })
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	for _, want := range []string{`"example-flow"`, `"example.user"`, `"example-routing-profile"`} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout has no %s", want)
		}
	}
	if len(r.s3.puts) != 0 {
		t.Errorf("%d objects put for a backup to stdout", len(r.s3.puts))
	}
}

// TestRunBackupNDJSON checks backup --ndjson writes one object per line to stdout, for the whole instance and for one
// flow, and that --file refuses it before anything is read
func TestRunBackupNDJSON(t *testing.T) {
	for _, tt := range []struct {
		name  string
		args  []string
		files []string // among the lines' files
		only  bool     // and no others
	}{
		{name: "instance", files: []string{"common/instance.json", "flows/example-flow.json", "users/example.user.json"}},
		{name: "flow", args: []string{"--flow-name", "example-flow"}, files: []string{"flows/example-flow.json"}, only: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := newTestRun()
			var code int
			out := captureStdout(t, func() {
				code = r.run(append([]string{"--instance", testInstanceID, "backup", "--ndjson"}, tt.args...)...)
			})
			if code != 0 {
				t.Fatalf("exit %d, stderr %q", code, r.stderr.String())
			}
			var files []string
			for line := range strings.Lines(out) {
				var l struct {
					Instance, Type, File string
					Item                 json.RawMessage
				}
				if err := json.Unmarshal([]byte(line), &l); err != nil {
					t.Fatalf("line %q: %v", line, err)
				}
				if l.Instance != testInstanceID || l.Type == "" || len(l.Item) == 0 {
					t.Errorf("line %q: want the instance, a type and an item", line)
				}
				files = append(files, l.File)
			}
			for _, want := range tt.files {
				if !slices.Contains(files, want) {
					t.Errorf("no line for %s in %q", want, files)
				}
			}
			if tt.only && len(files) != len(tt.files) {
				t.Errorf("lines for %q, want only %q", files, tt.files)
			}
		})
	}

	r := newTestRun()
	if code := r.run("--instance", testInstanceID, "backup", "--ndjson", "--file", t.TempDir()); code != 1 {
		t.Errorf("--ndjson with --file: exit %d, want 1", code)
	}
	if r.loaded || !strings.Contains(r.stderr.String(), "--ndjson applies only to a backup to stdout") {
		t.Errorf("--ndjson with --file: AWS configuration loaded %v, stderr %q", r.loaded, r.stderr.String())
	}
}

// TestRunBackupStdoutFails checks a backup whose stdout can't be written to exits 1, in every form that prints there
func TestRunBackupStdoutFails(t *testing.T) {
	closed, err := os.Create(filepath.Join(t.TempDir(), "stdout"))
	if err != nil {
		t.Fatal(err)
	}
	if err := closed.Close(); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{nil, {"--flows-raw"}, {"--flow-name", "example-flow"}, {"--ndjson"}} {
		var logged bytes.Buffer
		log.SetOutput(&logged)
		old := os.Stdout
		os.Stdout = closed
		code := newTestRun().run(append([]string{"--instance", testInstanceID, "backup"}, args...)...)
		os.Stdout = old
		log.SetOutput(os.Stderr)
		if code != 1 || !strings.Contains(logged.String(), os.ErrClosed.Error()) {
			t.Errorf("backup %q: exit %d, want 1 and %q in the log %q", args, code, os.ErrClosed, logged.String())
		}
	}
}

// TestRunOutputModes checks what each mode puts on stderr for a backup and a rename, where one flow fails, and that a
// backup's stdout is the same JSON in all of them. The progress line needs stderr to be a terminal, and the JSON
// not to go to stdout.
func TestRunOutputModes(t *testing.T) {
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	onlyStderr := func(f *os.File) bool { return f == os.Stderr }
	var plain string // the default's stdout
	for _, tt := range []struct {
		name         string
		args         []string // before the command
		file         bool
		terminal     func(*os.File) bool
		stderr       string // in what the reporter wrote to stderr itself; "" for nothing written
		plain        bool   // the progress is in the log
		wantProgress bool   // a line is rewritten in place
	}{
		{name: "default, no terminal", plain: true},
		{name: "default, in a terminal", file: true, terminal: onlyStderr, stderr: "Summary: ", wantProgress: true},
		{name: "default, in a terminal, to stdout", terminal: onlyStderr, plain: true},
		{name: "default, to a file, no terminal", file: true, plain: true},
		{name: "quiet", args: []string{"--quiet"}, terminal: onlyStderr},
		{name: "verbose", args: []string{"--verbose"}, terminal: onlyStderr, stderr: `level=DEBUG msg="Wrote flow \"example-flow\"" type=flows outcome=written`},
		{name: "verbose, to a file", file: true, args: []string{"--verbose"}, terminal: onlyStderr, stderr: "level=INFO msg=Summary written="},
	} {
		t.Run(tt.name, func(t *testing.T) {
			logged.Reset()
			r := newTestRun()
			r.terminal = tt.terminal
			r.connect.errs = map[string]error{"ListQueues": errBoom}
			args := append(slices.Clone(tt.args), "--instance", testInstanceID, "backup")
			if tt.file {
				args = append(args, "--file", t.TempDir())
			}
			var code int
			out := captureStdout(t, func() { code = r.run(args...) })
			if code != 1 {
				t.Errorf("exit %d, want 1", code)
			}
			stderr := r.stderr.String()
			if !strings.Contains(stderr, tt.stderr) || (tt.stderr == "" && stderr != "") {
				t.Errorf("stderr %q, want %q in it", stderr, tt.stderr)
			}
			if got := strings.Contains(stderr, "\rBacking up Flows"); got != tt.wantProgress {
				t.Errorf("a progress line: %v, want %v", got, tt.wantProgress)
			}
			if got := strings.Contains(logged.String(), "Backing up Flows\n"); got != tt.plain {
				t.Errorf("plain progress: %v, want %v, in %q", got, tt.plain, logged.String())
			}
			if !strings.Contains(logged.String(), errBoom.Error()) {
				t.Errorf("the failure isn't in %q", logged.String())
			}
			if tt.file {
				return
			}
			if plain == "" {
				plain = out
			}
			if out == "" || out != plain {
				t.Errorf("stdout differs from the default's:\n%s", out)
			}
		})
	}

	for _, quiet := range []bool{false, true} {
		logged.Reset()
		args := []string{"--instance", testInstanceID, "rename-flows", "--yes"}
		if quiet {
			args = append([]string{"--quiet"}, args...)
		}
		if code := newTestRun().run(args...); code != 0 {
			t.Fatalf("rename-flows: exit %d", code)
		}
		if got := strings.Contains(logged.String(), "Renamed from "); got == quiet {
			t.Errorf("rename-flows, quiet %v: logged %q", quiet, logged.String())
		}
	}
}

// TestIsTerminal checks a file and a pipe aren't taken for a terminal
func TestIsTerminal(t *testing.T) {
	f, err := os.Create(filepath.Join(t.TempDir(), "file"))
	if err != nil {
		t.Fatal(err)
	}
	rd, wr, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []*os.File{f, rd, wr} {
		if isTerminal(f) {
			t.Errorf("%s is taken for a terminal", f.Name())
		}
		_ = f.Close()
	}
}

// TestRunBackupFlowName checks --flow-name backs up that flow alone, and that a name the instance hasn't got fails
func TestRunBackupFlowName(t *testing.T) {
	dir := t.TempDir()
	r := newTestRun()
	if code := r.run("--instance", testInstanceID, "backup", "--file", dir, "--flow-name", "example-flow"); code != 0 {
		t.Fatalf("exit %d", code)
	}
	wantFiles(t, filepath.Join(dir, testInstanceID), "flows/example-flow.json")
	// FileWriter makes every type's folder up front: the others must stay empty
	for _, other := range []string{"users", "routing-profiles", "common"} {
		if files := filesIn(t, filepath.Join(dir, testInstanceID, other)); len(files) != 0 {
			t.Errorf("%s holds %q for one flow", other, files)
		}
	}
	if slices.Contains(r.connect.calls, "ListInstances") {
		t.Error("--flow-name listed the instances: it ran a full backup")
	}

	if code := newTestRun().run("--instance", testInstanceID, "backup", "--file", t.TempDir(),
		"--flow-name", "no-such-flow"); code != 1 {
		t.Errorf("an unknown flow: exit %d, want 1", code)
	}
}

// TestRunRestore restores each type from a backup run made, from a file and from S3, and checks the calls it made
func TestRunRestore(t *testing.T) {
	dir := t.TempDir()
	setup := newTestRun()
	if code := setup.run("--instance", testInstanceID, "backup", "--file", dir); code != 0 {
		t.Fatalf("backup: exit %d", code)
	}
	if code := setup.run("--instance", testInstanceID, "backup", "--s3", "s3://"+testBucket+"/prefix"); code != 0 {
		t.Fatalf("backup to S3: exit %d", code)
	}
	sources := map[string]func(element, name string) string{
		"file": func(element, name string) string {
			return filepath.Join(dir, testInstanceID, element, name+".json")
		},
		"s3": func(element, name string) string {
			return "s3://" + testBucket + "/prefix/" + testInstanceID + "/" + element + "/" + name + ".json"
		},
	}

	tests := []struct {
		typ, name string
		create    string
		want      []string
	}{
		{"flows", "example-flow", "", []string{"UpdateContactFlowContent"}},
		{"flows", "example-flow", "copy-of-flow", []string{"CreateContactFlow"}},
		{"users", "example.user", "", []string{"UpdateUserIdentityInfo", "UpdateUserSecurityProfiles",
			"UpdateUserPhoneConfig", "UpdateUserRoutingProfile", "UpdateUserHierarchy"}},
		{"routing-profiles", "example-routing-profile", "", []string{"ListRoutingProfileQueues", "UpdateRoutingProfileName",
			"UpdateRoutingProfileConcurrency", "UpdateRoutingProfileDefaultOutboundQueue",
			"UpdateRoutingProfileQueues"}},
		// The hours have no overrides, parents or children, here or in the backup: only the reads are called
		{"hours-of-operation", "example-hours", "", []string{"UpdateHoursOfOperation", "ListHoursOfOperationOverrides",
			"DescribeHoursOfOperation", "ListChildHoursOfOperations"}},
		{"hours-of-operation", "example-hours", "copy-of-hours", []string{"CreateHoursOfOperation"}},
		// The instance has no functions, bots or attributes, here or in the backup: only the lists are called
		{"lambdas", "lambdas", "", []string{"ListLambdaFunctions"}},
		{"lex-bots", "lex-bots", "", []string{"ListLexBots"}},
		{"lex-v2-bots", "lex-v2-bots", "", []string{"ListBots"}},
		{"attributes", "attributes", "", []string{"ListInstanceAttributes"}},
		// Nor any integration config: only the lists are called, none for an empty storage configs file
		{"instance-storage-configs", "instance-storage-configs", "", nil},
		{"approved-origins", "approved-origins", "", []string{"ListApprovedOrigins"}},
		{"security-keys", "security-keys", "", []string{"ListSecurityKeys"}},
		{"integration-associations", "integration-associations", "", []string{"ListIntegrationAssociations"}},
		{"authentication-profiles", "authentication-profiles", "", []string{"ListAuthenticationProfiles"}},
		{"attached-files-configurations", "attached-files-configurations", "", []string{"ListAttachedFilesConfigurations"}},
		// The instance has no default vocabularies, so the backed-up list is empty: nothing to set
		{"default-vocabularies", "default-vocabularies", "", nil},
	}
	// The instance-wide types are one file each in common/
	common := []string{"lambdas", "lex-bots", "lex-v2-bots", "attributes", "instance-storage-configs",
		"approved-origins", "security-keys", "integration-associations", "authentication-profiles",
		"attached-files-configurations", "default-vocabularies"}
	if !slices.Equal(connect_backup.RestoreTypeNames(), []string{"flows", "flows-module", "queues", "quick-connects",
		"routing-profiles", "users", "hours-of-operation", "user-hierarchy-structures", "user-hierarchy-groups",
		"phone-numbers", "lambdas", "lex-bots", "lex-v2-bots", "attributes", "prompts", "security-profiles",
		"agent-statuses", "predefined-attributes", "task-templates", "views", "instance-storage-configs",
		"approved-origins", "security-keys", "integration-associations", "authentication-profiles",
		"attached-files-configurations", "evaluation-forms", "rules", "vocabularies", "default-vocabularies",
		"flow-versions", "flow-module-versions", "email-addresses", "traffic-distribution-groups", "metrics",
		"test-cases", "extraction-definitions", "workspaces", "data-tables", "notifications",
		"lex-v2-bot-definitions"}) {
		t.Errorf("RestoreTypeNames() = %q: add the new type to this test", connect_backup.RestoreTypeNames())
	}
	for _, tt := range tests {
		for where, source := range sources {
			t.Run(tt.typ+" "+tt.create+" from "+where, func(t *testing.T) {
				r := newTestRun()
				r.s3 = setup.s3
				args := []string{"--instance", testInstanceID, "restore", "--type", tt.typ}
				if tt.create != "" {
					args = append(args, "--create", tt.create)
				}
				folder := tt.typ
				if slices.Contains(common, tt.typ) {
					folder = "common"
				}
				if code := r.run(append(args, source(folder, tt.name))...); code != 0 {
					t.Fatalf("exit %d, stderr %q", code, r.stderr.String())
				}
				if !slices.Equal(r.connect.calls, tt.want) {
					t.Errorf("calls %q, want %q", r.connect.calls, tt.want)
				}
				for _, in := range r.connect.inputs {
					if in, ok := in.(*connect.CreateContactFlowInput); ok && aws.ToString(in.Name) != tt.create {
						t.Errorf("created flow %q, want %q", aws.ToString(in.Name), tt.create)
					}
				}
			})
		}
	}
}

// TestRunRestoreIntoAnotherInstance checks --into-another-instance reaches the restore: without it, one into another
// instance is refused before Connect is called; with it, --create makes the flow there
func TestRunRestoreIntoAnotherInstance(t *testing.T) {
	source := filepath.Join(t.TempDir(), "flow.json")
	if err := os.WriteFile(source, []byte(`{"Arn":"arn:aws:connect:us-east-1:000000000000:instance/`+testInstanceID+
		`/contact-flow/`+testFlowID+`","Id":"`+testFlowID+`","Name":"example-flow","Type":"CONTACT_FLOW","Content":"{}"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	args := []string{"--instance", "11111111-1111-1111-1111-111111111111", "restore", "--type", "flows", "--create", "copy"}
	r := newTestRun()
	if code := r.run(append(args, source)...); code != 1 || len(r.connect.calls) > 0 {
		t.Errorf("without the flag: exit %d with calls %q, want 1 and none", code, r.connect.calls)
	}
	r = newTestRun()
	if code := r.run(append(args, "--into-another-instance", source)...); code != 0 || len(r.connect.inputs) == 0 {
		t.Errorf("with the flag: exit %d with calls %q, want 0 and the flow made", code, r.connect.calls)
	}
}

// TestRunPermissionHint checks a backup Connect denies a call ends by saying where the IAM actions are listed, and one
// that fails some other way doesn't
func TestRunPermissionHint(t *testing.T) {
	for _, tt := range []struct {
		err  error
		want bool
	}{{&types.AccessDeniedException{}, true}, {errBoom, false}} {
		var logs bytes.Buffer
		log.SetOutput(&logs)
		t.Cleanup(func() { log.SetOutput(os.Stderr) })
		r := newTestRun()
		r.connect.errs = map[string]error{"ListQueues": tt.err}
		if code := r.run("--instance", testInstanceID, "backup", "--file", t.TempDir()); code != 1 {
			t.Errorf("%v: exit %d, want 1", tt.err, code)
		}
		if got := strings.Contains(logs.String(), "README.md#upgrading"); got != tt.want {
			t.Errorf("%v: hint %v, want %v, in the log %q", tt.err, got, tt.want, logs.String())
		}
	}
}

// testLexBots is one Lex V2 bot, as ListBots gives it
var testLexBots = []types.LexBotConfig{{LexV2Bot: &types.LexV2Bot{
	AliasArn: aws.String("arn:aws:lex:us-east-1:000000000000:bot-alias/EXAMPLEBOT/EXAMPLEALIAS")}}}

// TestRunLexNames checks a backup asks Lex for the names of the instance's V2 bots, and one Lex denies fails with the
// permission hint
func TestRunLexNames(t *testing.T) {
	r := newTestRun()
	r.connect.bots = testLexBots
	out := t.TempDir()
	if code := r.run("--instance", testInstanceID, "backup", "--file", out); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, r.stderr.String())
	}
	got, err := os.ReadFile(filepath.Join(out, testInstanceID, "common", "lex-v2-bots.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), `"AliasName":"live","BotName":"ExampleV2Bot"`) {
		t.Errorf("lex-v2-bots.json has no names: %s", got)
	}
	if r.lex.exports != 0 {
		t.Errorf("%d exports asked for without --lex-bots, want none", r.lex.exports)
	}

	var logs bytes.Buffer
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	r = newTestRun()
	r.connect.bots = testLexBots
	if code := r.run("--instance", testInstanceID, "backup", "--file", t.TempDir(), "--lex-bots"); code != 1 || r.lex.exports != 1 {
		t.Errorf("--lex-bots: exit %d, %d exports asked for, want 1 (the fake can't export) and 1", code, r.lex.exports)
	}
	r = newTestRun()
	r.connect.bots = testLexBots
	r.lex.err = &smithy.GenericAPIError{Code: "AccessDeniedException"}
	if code := r.run("--instance", testInstanceID, "backup", "--file", t.TempDir()); code != 1 {
		t.Errorf("denied by Lex: exit %d, want 1", code)
	}
	if !strings.Contains(logs.String(), "README.md#upgrading") {
		t.Errorf("denied by Lex: no hint in the log %q", logs.String())
	}
}

// TestRunRenameFlows checks rename-flows renames the demo flows, or every flow with --all-flows, with the prefix
func TestRunRenameFlows(t *testing.T) {
	tests := []struct {
		args []string
		want []string
	}{
		{nil, []string{"~Default agent hold"}},
		{[]string{"--prefix", "old-", "--all-flows"}, []string{"old-Default agent hold", "old-example-flow"}},
	}
	for _, tt := range tests {
		r := newTestRun()
		if code := r.run(append([]string{"--instance", testInstanceID, "rename-flows", "--yes"}, tt.args...)...); code != 0 {
			t.Fatalf("%q: exit %d", tt.args, code)
		}
		var got []string
		for _, in := range r.connect.inputs {
			got = append(got, aws.ToString(in.(*connect.UpdateContactFlowNameInput).Name))
		}
		if !slices.Equal(got, tt.want) {
			t.Errorf("%q: renamed %q, want %q", tt.args, got, tt.want)
		}
	}
}

// TestRunRenameFlowsAsks checks rename-flows prints the renames and makes them only once confirmed, and that --dry-run
// makes none, --yes given or not
func TestRunRenameFlowsAsks(t *testing.T) {
	const line = "\"Default agent hold\" → \"~Default agent hold\"\n"
	const question = "Flows to rename in instance " + testInstanceID + ": 1. Rename them?" // the fake has no alias
	for _, tt := range []struct {
		name, stdin string
		args        []string
		code        int
		renamed     bool
		stderr      string // in stderr: the question, asked or (empty) not
		logged      string // the error logged
	}{
		{"yes", "y\n", nil, 0, true, question, ""},
		{"yes, no newline", "YES", nil, 0, true, question, ""},
		{"no", "n\n", nil, 1, false, question, "nothing renamed: not confirmed"},
		{"just enter", "\n", nil, 1, false, question, "nothing renamed: not confirmed"},
		{"no answer", "", nil, 1, false, question, "give --yes"},
		{"dry run", "y\n", []string{"--dry-run"}, 0, false, "", ""},
		{"dry run with --yes", "", []string{"--dry-run", "--yes"}, 0, false, "", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var logs bytes.Buffer
			log.SetOutput(&logs)
			t.Cleanup(func() { log.SetOutput(os.Stderr) })
			r := newTestRun()
			r.stdin = tt.stdin
			var code int
			out := captureStdout(t, func() {
				code = r.run(append([]string{"--instance", testInstanceID, "rename-flows"}, tt.args...)...)
			})
			if code != tt.code {
				t.Errorf("exit %d, want %d", code, tt.code)
			}
			if string(out) != line {
				t.Errorf("stdout %q, want %q", out, line)
			}
			if got := len(r.connect.inputs) > 0; got != tt.renamed {
				t.Errorf("renamed %v, want %v", got, tt.renamed)
			}
			if stderr := r.stderr.String(); !strings.Contains(stderr, tt.stderr) || (tt.stderr == "" && stderr != "") {
				t.Errorf("stderr %q, want %q in it", stderr, tt.stderr)
			}
			if !strings.Contains(logs.String(), tt.logged) {
				t.Errorf("log %q, want %q in it", logs.String(), tt.logged)
			}
		})
	}
}

// TestInstanceName checks an instance is named by its alias and ID, and by its ID alone with no alias
func TestInstanceName(t *testing.T) {
	id := aws.String(testInstanceID)
	for _, tt := range []struct {
		alias *string
		want  string
	}{
		{aws.String("example-instance"), "example-instance (" + testInstanceID + ")"},
		{aws.String(""), testInstanceID},
		{nil, testInstanceID},
	} {
		if got := instanceName(&types.Instance{Id: id, InstanceAlias: tt.alias}); got != tt.want {
			t.Errorf("alias %q: %q, want %q", aws.ToString(tt.alias), got, tt.want)
		}
	}
}

// noFlows is a fake whose instance has no flows
type noFlows struct{ *fakeConnect }

func (noFlows) ListContactFlows(context.Context, *connect.ListContactFlowsInput, ...func(*connect.Options)) (*connect.ListContactFlowsOutput, error) {
	return &connect.ListContactFlowsOutput{}, nil
}

// TestRenameFlowsAsksOnlyWhenNeeded checks nothing is asked when there's nothing to rename, and that a mode that
// neither asks nor says not to renames nothing
func TestRenameFlowsAsksOnlyWhenNeeded(t *testing.T) {
	id := aws.String(testInstanceID)
	asked := false
	mode := renameMode{confirm: func(string) (bool, error) { asked = true; return true, nil }}
	if err := renameFlows(context.Background(), noFlows{&fakeConnect{}}, id, "~", true, mode); err != nil || asked {
		t.Errorf("no flows: %v, asked %v, want no error and no question", err, asked)
	}
	fake := &fakeConnect{}
	captureStdout(t, func() {
		if err := renameFlows(context.Background(), fake, id, "~", true, renameMode{}); err == nil || len(fake.inputs) > 0 {
			t.Errorf("no confirm: %v with %d renames, want an error and none", err, len(fake.inputs))
		}
	})
}

// TestRunUsageErrors checks a bad command line exits 1 with kingpin's error, before any AWS configuration is loaded
func TestRunUsageErrors(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing")
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"unknown command", []string{"frobnicate"}, "expected command"},
		{"unknown flag", []string{"backup", "--frobnicate"}, "unknown long flag"},
		{"--quiet with --verbose", []string{"--quiet", "--verbose", "backup"}, "--quiet and --verbose can't be used together"},
		{"restore without --type", []string{"restore", "backup.json"}, "--type not provided"},
		{"restore with --type and --all", []string{"restore", "--type", "flows", "--all", "backup"}, "can't be used together"},
		{"restore --all with --create", []string{"restore", "--all", "--create", "x", "backup"}, "--create names one object"},
		{"restore --type with --create-missing", []string{"restore", "--type", "flows", "--create-missing", "backup.json"},
			"--create-missing applies to a whole backup"},
		{"restore --type with --include-older-files", []string{"restore", "--type", "flows", "--include-older-files", "backup.json"},
			"--include-older-files applies to a whole backup"},
		{"restore of a queue with --republish-versions", []string{"restore", "--type", "queues", "--republish-versions", "backup.json"},
			"--republish-versions applies to flow versions"},
		{"restore of a queue with --data-table-values", []string{"restore", "--type", "queues", "--data-table-values", "backup.json"},
			"--data-table-values applies to data tables"},
		{"restore without a source", []string{"restore", "--type", "flows"}, "required argument 'json' not provided"},
		{"restore of a type it can't restore", []string{"restore", "--type", "routing-profile-queues", "backup.json"}, "enum value must be one of"},
		{"backup to a folder that isn't there", []string{"backup", "--file", missing}, "does not exist"},
		{"backup to a bad URL", []string{"backup", "--s3", "s3://bad host/"}, "invalid URL"},
		{"the ACL without --s3", []string{"backup", "--bucket-owner-full-control"}, "applies only to a backup to S3"},
		{"--lex-bots with one flow", []string{"backup", "--lex-bots", "--flow-name", "example-flow"}, "--lex-bots applies to a whole backup"},
		{"the ACL with --file", []string{"backup", "--file", t.TempDir(), "--s3", "s3://" + testBucket,
			"--bucket-owner-full-control"}, "--file and --s3 can't be used together"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newTestRun()
			if code := r.run(tt.args...); code != 1 {
				t.Errorf("exit %d, want 1", code)
			}
			if stderr := r.stderr.String(); !strings.Contains(stderr, "connect-backup: error: ") ||
				!strings.Contains(stderr, tt.want) {
				t.Errorf("stderr %q, want a connect-backup error with %q", stderr, tt.want)
			}
			if r.loaded {
				t.Error("the AWS configuration was loaded for a bad command line")
			}
		})
	}
}

// TestRunFailures checks every failure past the command line exits 1, a partial one included
func TestRunFailures(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.json")
	tests := []struct {
		name   string
		args   []string
		config error
		errs   map[string]error
	}{
		{"no AWS configuration", []string{"backup"}, errBoom, nil},
		{"list instances fails", []string{"backup"}, nil, map[string]error{"ListInstances": errBoom}},
		{"one resource type fails", []string{"--instance", testInstanceID, "backup"}, nil,
			map[string]error{"ListQueues": errBoom}},
		{"flow by name fails", []string{"--instance", testInstanceID, "backup", "--flow-name", "example-flow"}, nil,
			map[string]error{"DescribeContactFlow": errBoom}},
		{"restore source missing", []string{"restore", "--type", "flows", missing}, nil, nil},
		{"rename on an unknown instance", []string{"rename-flows"}, nil, map[string]error{"DescribeInstance": errBoom}},
		{"a rename fails", []string{"rename-flows", "--yes"}, nil, map[string]error{"UpdateContactFlowName": errBoom}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newTestRun()
			r.configErr = tt.config
			r.connect.errs = tt.errs
			var code int
			captureStdout(t, func() { code = r.run(tt.args...) })
			if code != 1 {
				t.Errorf("exit %d, want 1", code)
			}
		})
	}
}

// TestRenameFlows checks rename-flows returns its failures, so main exits non-zero: a failed rename used to exit 0
// (https://github.com/sethkor/connect-backup/issues/60)
func TestRenameFlows(t *testing.T) {
	id := aws.String(testInstanceID)

	fake := &fakeConnect{}
	if err := renameFlows(context.Background(), fake, id, "~", false, renameMode{yes: true}); err != nil {
		t.Fatalf("renameFlows() = %v", err)
	}
	if len(fake.inputs) != 1 || aws.ToString(fake.inputs[0].(*connect.UpdateContactFlowNameInput).Name) != "~Default agent hold" {
		t.Errorf("renamed %v, want only the demo flow", fake.inputs)
	}

	renameFails := &fakeConnect{errs: map[string]error{"UpdateContactFlowName": errBoom}}
	if err := renameFlows(context.Background(), renameFails, id, "~", true, renameMode{yes: true}); !errors.Is(err, errBoom) {
		t.Errorf("a failed rename: renameFlows() = %v, want it to wrap %v", err, errBoom)
	}
	unknown := &fakeConnect{errs: map[string]error{"DescribeInstance": errBoom}}
	if err := renameFlows(context.Background(), unknown, id, "~", true, renameMode{yes: true}); !errors.Is(err, errBoom) {
		t.Errorf("an unknown instance: renameFlows() = %v, want it to wrap %v", err, errBoom)
	}
}

// TestRestoreTypeEnum checks restore --type takes exactly the types Restore handles, and refuses others
// (https://github.com/sethkor/connect-backup/issues/106): names that are never restore types, so the check holds as
// types are added
func TestRestoreTypeEnum(t *testing.T) {
	for _, name := range connect_backup.RestoreTypeNames() {
		if cmd, err := newCLI().app.Parse([]string{"restore", "--type", name, "backup.json"}); err != nil || cmd != "restore" {
			t.Errorf("restore --type %s: Parse() = %q, %v, want restore", name, cmd, err)
		}
	}
	for _, name := range []string{"flow", string(connect_backup.RoutingProfileQueues), "not-a-type"} {
		if _, err := newCLI().app.Parse([]string{"restore", "--type", name, "backup.json"}); err == nil {
			t.Errorf("restore --type %s: Parse() gave no error", name)
		}
	}
}

// TestRunLexBotsInterrupted checks Ctrl-C stops a backup with --lex-bots through its context, so the export Lex is
// making is deleted, rather than ending the program there
func TestRunLexBotsInterrupted(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a process can't send itself an interrupt on Windows")
	}
	r := newTestRun()
	r.connect.bots = testLexBots
	stopped := false
	r.lex.onExport = func(ctx context.Context) {
		self, err := os.FindProcess(os.Getpid())
		if err == nil {
			err = self.Signal(os.Interrupt)
		}
		if err != nil {
			t.Error(err)
			return
		}
		select {
		case <-ctx.Done():
			stopped = true
		case <-time.After(10 * time.Second):
		}
	}
	if code := r.run("--instance", testInstanceID, "backup", "--file", t.TempDir(), "--lex-bots"); code != 1 || !stopped || r.lex.deleted != 1 {
		t.Errorf("exit %d, context stopped: %v, %d exports deleted, want 1, true and 1", code, stopped, r.lex.deleted)
	}
}

// TestCheckBackupFlags checks --bucket-owner-full-control is refused unless the backup goes to S3
// (https://github.com/sethkor/connect-backup/issues/105), and --ndjson unless it goes to stdout
func TestCheckBackupFlags(t *testing.T) {
	dest := &url.URL{Scheme: "s3", Host: "example-bucket"}
	tests := []struct {
		name    string
		file    string
		s3      *url.URL
		owner   bool
		ndjson  bool
		wantErr bool
	}{
		{"stdout", "", nil, false, false, false},
		{"s3", "", dest, false, false, false},
		{"s3 with the ACL", "", dest, true, false, false},
		{"stdout with the ACL", "", nil, true, false, true},
		{"file with the ACL", "backup", nil, true, false, true},
		{"file and s3 with the ACL", "backup", dest, true, false, true},
		{"stdout as NDJSON", "", nil, false, true, false},
		{"file as NDJSON", "backup", nil, false, true, true},
		{"s3 as NDJSON", "", dest, false, true, true},
		{"file and s3", "backup", dest, false, false, true},
		{"s3 without its scheme", "", &url.URL{Path: "example-bucket/prefix"}, false, false, true},
		{"s3 of another scheme", "", &url.URL{Scheme: "https", Host: "example-bucket"}, false, false, true},
		{"s3 with no bucket", "", &url.URL{Scheme: "s3", Path: "/prefix"}, false, false, true},
	}
	for _, tt := range tests {
		if err := checkBackupFlags(tt.file, tt.s3, tt.owner, tt.ndjson); (err != nil) != tt.wantErr {
			t.Errorf("%s: checkBackupFlags() = %v, want error %v", tt.name, err, tt.wantErr)
		}
	}
}

// fakeLexNames has one bot, and no other answers
type fakeLexNames struct {
	connect_backup.LexRestoreAPI
	name string
}

func (f fakeLexNames) ListBots(context.Context, *lexmodelsv2.ListBotsInput, ...func(*lexmodelsv2.Options)) (*lexmodelsv2.ListBotsOutput, error) {
	return &lexmodelsv2.ListBotsOutput{BotSummaries: []lextypes.BotSummary{{BotId: aws.String("THEIRBOT"), BotName: aws.String(f.name)}}}, nil
}

// TestRunRestoreLexDefinition checks the command reaches the restore of a bot's definition, with its role and new name, and
// refuses --lex-role for any other restore
func TestRunRestoreLexDefinition(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "lex-v2-bot-definitions")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	var export bytes.Buffer
	z := zip.NewWriter(&export)
	_, err := z.Create("ExampleV2Bot/BotLocales/en_US/BotLocale.json")
	// From another account: without --lex-role it's refused
	definition := `{"Aliases":[{"AliasArn":"arn:aws:lex:us-east-1:222222222222:bot-alias/BOTA/ONE","BotAliasId":"ONE",` +
		`"BotAliasName":"live","BotVersion":"3"}],"BotId":"BOTA","BotName":"ExampleV2Bot","DataPrivacy":{"ChildDirected":false},"Region":"us-east-1"}`
	source := filepath.Join(folder, "ExampleV2Bot-BOTA-us-east-1.json")
	if err := errors.Join(err, z.Close(), os.WriteFile(source, []byte(definition), 0o600),
		os.WriteFile(filepath.Join(folder, "ExampleV2Bot-BOTA-us-east-1-3.zip"), export.Bytes(), 0o600)); err != nil {
		t.Fatal(err)
	}
	const role = "arn:aws:iam::000000000000:role/example-role"
	for name, tt := range map[string]struct {
		args []string
		code int
		want string
	}{
		"a name that's taken": {[]string{"--type", "lex-v2-bot-definitions", "--lex-role", role, "--create", "Taken", source}, 1, `bot "Taken"`},
		"another name":        {[]string{"--type", "lex-v2-bot-definitions", "--lex-role", role, "--dry-run", source}, 0, ""},
		"no role":             {[]string{"--type", "lex-v2-bot-definitions", source}, 1, "--lex-role"},
		"another type":        {[]string{"--type", "lex-v2-bots", "--lex-role", role, source}, 1, "--lex-role applies to"},
		"--all":               {[]string{"--all", "--lex-role", role, folder}, 1, "--lex-role applies to"},
	} {
		t.Run(name, func(t *testing.T) {
			var logs bytes.Buffer
			log.SetOutput(&logs)
			defer log.SetOutput(os.Stderr)
			r := newTestRun()
			r.lexRestore = fakeLexNames{name: "Taken"}
			code := r.run(append([]string{"--instance", testInstanceID, "restore"}, tt.args...)...)
			if said := logs.String() + r.stderr.String(); code != tt.code || !strings.Contains(said, tt.want) {
				t.Errorf("exit %d, want %d, saying %q: %s", code, tt.code, tt.want, said)
			}
		})
	}
}
