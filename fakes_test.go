package connect_backup

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strconv"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
)

// Fixture IDs: obviously fake, so nothing here looks like a real instance or account.
const (
	testInstanceID    = "00000000-0000-0000-0000-000000000000"
	testFlowID        = "00000000-0000-0000-0000-000000000001"
	testModuleID      = "00000000-0000-0000-0000-000000000002"
	testUserID        = "00000000-0000-0000-0000-000000000003"
	testGroupID       = "00000000-0000-0000-0000-000000000004"
	testHoursID       = "00000000-0000-0000-0000-000000000005"
	testQueueID       = "00000000-0000-0000-0000-000000000006"
	testProfileID     = "00000000-0000-0000-0000-000000000007"
	testPromptID      = "00000000-0000-0000-0000-000000000008"
	testQuickID       = "00000000-0000-0000-0000-000000000009"
	testLevelID       = "00000000-0000-0000-0000-00000000000a"
	testSecProfileID  = "00000000-0000-0000-0000-00000000000b"
	testAgentQueueID  = "00000000-0000-0000-0000-00000000000c"
	testNewProfileID  = "00000000-0000-0000-0000-00000000000d"
	testBucket        = "example-bucket"
	testInstanceArn   = "arn:aws:connect:us-east-1:000000000000:instance/" + testInstanceID
	testFlowContent   = `{"Version":"2019-10-30","Actions":[]}`
	testLexV2AliasArn = "arn:aws:lex:us-east-1:000000000000:bot-alias/EXAMPLEBOT/EXAMPLEALIAS"
)

func testFlow() types.ContactFlow {
	return types.ContactFlow{
		Arn:     aws.String(testInstanceArn + "/contact-flow/" + testFlowID),
		Content: aws.String(testFlowContent),
		Id:      aws.String(testFlowID),
		Name:    aws.String("example-flow"),
		Type:    types.ContactFlowTypeContactFlow,
	}
}

func testUser() types.User {
	return types.User{
		Id: aws.String(testUserID),
		IdentityInfo: &types.UserIdentityInfo{
			FirstName: aws.String("Example"),
			LastName:  aws.String("User"),
		},
		RoutingProfileId:   aws.String(testProfileID),
		SecurityProfileIds: []string{testSecProfileID},
		Username:           aws.String("example.user"),
	}
}

// fakeConnect is a Connect client holding one of each backed-up resource. It embeds the interface, so a call it
// doesn't implement panics: a test fails loudly when the code under test calls something unexpected.
// The restore calls record their inputs in calls, in order.
type fakeConnect struct {
	ConnectAPI
	calls []interface{}
	// listBotsErr, when set, is ListBots's answer (a role without connect:ListBots, say)
	listBotsErr error
	// routingProfile, flow and user, when set, are DescribeRoutingProfile's, DescribeContactFlow's and DescribeUser's
	// answers in place of the defaults
	routingProfile *types.RoutingProfile
	flow           *types.ContactFlow
	user           *types.User
	// errs makes a call fail: the error under the method's name (as "DescribeRoutingProfile") is its answer
	errs map[string]error
	// promptPages and profileQueuePages, when set, replace the one page ListPrompts and ListRoutingProfileQueues
	// answer with
	promptPages       [][]types.PromptSummary
	profileQueuePages [][]types.RoutingProfileQueueConfigSummary
}

// failing returns a fakeConnect whose method fails with err
func failing(method string, err error) *fakeConnect {
	return &fakeConnect{errs: map[string]error{method: err}}
}

func (f *fakeConnect) ListInstances(_ context.Context, _ *connect.ListInstancesInput, _ ...func(*connect.Options)) (*connect.ListInstancesOutput, error) {
	if err := f.errs["ListInstances"]; err != nil {
		return nil, err
	}
	return &connect.ListInstancesOutput{InstanceSummaryList: []types.InstanceSummary{{
		Id:            aws.String(testInstanceID),
		InstanceAlias: aws.String("example-instance"),
	}}}, nil
}

func (f *fakeConnect) DescribeInstance(_ context.Context, _ *connect.DescribeInstanceInput, _ ...func(*connect.Options)) (*connect.DescribeInstanceOutput, error) {
	if err := f.errs["DescribeInstance"]; err != nil {
		return nil, err
	}
	return &connect.DescribeInstanceOutput{Instance: &types.Instance{
		Arn:                 aws.String(testInstanceArn),
		Id:                  aws.String(testInstanceID),
		InboundCallsEnabled: aws.Bool(true),
		InstanceAlias:       aws.String("example-instance"),
	}}, nil
}

func (f *fakeConnect) ListInstanceAttributes(_ context.Context, _ *connect.ListInstanceAttributesInput, _ ...func(*connect.Options)) (*connect.ListInstanceAttributesOutput, error) {
	if err := f.errs["ListInstanceAttributes"]; err != nil {
		return nil, err
	}
	return &connect.ListInstanceAttributesOutput{Attributes: []types.Attribute{{
		AttributeType: types.InstanceAttributeTypeContactflowLogs,
		Value:         aws.String("true"),
	}}}, nil
}

func (f *fakeConnect) ListLambdaFunctions(_ context.Context, _ *connect.ListLambdaFunctionsInput, _ ...func(*connect.Options)) (*connect.ListLambdaFunctionsOutput, error) {
	if err := f.errs["ListLambdaFunctions"]; err != nil {
		return nil, err
	}
	return &connect.ListLambdaFunctionsOutput{LambdaFunctions: []string{
		"arn:aws:lambda:us-east-1:000000000000:function:example-function",
	}}, nil
}

func (f *fakeConnect) ListLexBots(_ context.Context, _ *connect.ListLexBotsInput, _ ...func(*connect.Options)) (*connect.ListLexBotsOutput, error) {
	if err := f.errs["ListLexBots"]; err != nil {
		return nil, err
	}
	return &connect.ListLexBotsOutput{LexBots: []types.LexBot{{
		LexRegion: aws.String("us-east-1"),
		Name:      aws.String("ExampleBot"),
	}}}, nil
}

// ListBots answers for Lex V2 only, the one version backupLex asks it for: V1 bots come from ListLexBots
func (f *fakeConnect) ListBots(_ context.Context, in *connect.ListBotsInput, _ ...func(*connect.Options)) (*connect.ListBotsOutput, error) {
	if err := f.errs["ListBots"]; err != nil {
		return nil, err
	}
	if f.listBotsErr != nil {
		return nil, f.listBotsErr
	}
	if in.LexVersion != types.LexVersionV2 {
		return nil, fmt.Errorf("fake ListBots: LexVersion %q, want %q", in.LexVersion, types.LexVersionV2)
	}
	return &connect.ListBotsOutput{LexBots: []types.LexBotConfig{{
		LexV2Bot: &types.LexV2Bot{AliasArn: aws.String(testLexV2AliasArn)},
	}}}, nil
}

func (f *fakeConnect) ListPrompts(_ context.Context, in *connect.ListPromptsInput, _ ...func(*connect.Options)) (*connect.ListPromptsOutput, error) {
	if err := f.errs["ListPrompts"]; err != nil {
		return nil, err
	}
	pages := f.promptPages
	if pages == nil {
		pages = [][]types.PromptSummary{{{
			Id:   aws.String(testPromptID),
			Name: aws.String("example-prompt"),
		}}}
	}
	page, next, err := pageOf(pages, in.NextToken)
	if err != nil {
		return nil, err
	}
	return &connect.ListPromptsOutput{PromptSummaryList: page, NextToken: next}, nil
}

func (f *fakeConnect) ListHoursOfOperations(_ context.Context, _ *connect.ListHoursOfOperationsInput, _ ...func(*connect.Options)) (*connect.ListHoursOfOperationsOutput, error) {
	if err := f.errs["ListHoursOfOperations"]; err != nil {
		return nil, err
	}
	return &connect.ListHoursOfOperationsOutput{HoursOfOperationSummaryList: []types.HoursOfOperationSummary{{
		Id: aws.String(testHoursID),
	}}}, nil
}

func (f *fakeConnect) DescribeHoursOfOperation(_ context.Context, _ *connect.DescribeHoursOfOperationInput, _ ...func(*connect.Options)) (*connect.DescribeHoursOfOperationOutput, error) {
	if err := f.errs["DescribeHoursOfOperation"]; err != nil {
		return nil, err
	}
	return &connect.DescribeHoursOfOperationOutput{HoursOfOperation: &types.HoursOfOperation{
		HoursOfOperationId: aws.String(testHoursID),
		Name:               aws.String("example-hours"),
		TimeZone:           aws.String("UTC"),
	}}, nil
}

func (f *fakeConnect) ListQuickConnects(_ context.Context, _ *connect.ListQuickConnectsInput, _ ...func(*connect.Options)) (*connect.ListQuickConnectsOutput, error) {
	if err := f.errs["ListQuickConnects"]; err != nil {
		return nil, err
	}
	return &connect.ListQuickConnectsOutput{QuickConnectSummaryList: []types.QuickConnectSummary{{
		Id:               aws.String(testQuickID),
		Name:             aws.String("example-quick-connect"),
		QuickConnectType: types.QuickConnectTypeUser,
	}}}, nil
}

func (f *fakeConnect) ListContactFlows(_ context.Context, _ *connect.ListContactFlowsInput, _ ...func(*connect.Options)) (*connect.ListContactFlowsOutput, error) {
	if err := f.errs["ListContactFlows"]; err != nil {
		return nil, err
	}
	return &connect.ListContactFlowsOutput{ContactFlowSummaryList: []types.ContactFlowSummary{{
		Id:   aws.String(testFlowID),
		Name: aws.String("example-flow"),
	}}}, nil
}

func (f *fakeConnect) DescribeContactFlow(_ context.Context, _ *connect.DescribeContactFlowInput, _ ...func(*connect.Options)) (*connect.DescribeContactFlowOutput, error) {
	if err := f.errs["DescribeContactFlow"]; err != nil {
		return nil, err
	}
	if f.flow != nil {
		return &connect.DescribeContactFlowOutput{ContactFlow: f.flow}, nil
	}
	flow := testFlow()
	return &connect.DescribeContactFlowOutput{ContactFlow: &flow}, nil
}

func (f *fakeConnect) ListContactFlowModules(_ context.Context, _ *connect.ListContactFlowModulesInput, _ ...func(*connect.Options)) (*connect.ListContactFlowModulesOutput, error) {
	if err := f.errs["ListContactFlowModules"]; err != nil {
		return nil, err
	}
	return &connect.ListContactFlowModulesOutput{ContactFlowModulesSummaryList: []types.ContactFlowModuleSummary{{
		Id:   aws.String(testModuleID),
		Name: aws.String("example-module"),
	}}}, nil
}

func (f *fakeConnect) DescribeContactFlowModule(_ context.Context, _ *connect.DescribeContactFlowModuleInput, _ ...func(*connect.Options)) (*connect.DescribeContactFlowModuleOutput, error) {
	if err := f.errs["DescribeContactFlowModule"]; err != nil {
		return nil, err
	}
	return &connect.DescribeContactFlowModuleOutput{ContactFlowModule: &types.ContactFlowModule{
		Content: aws.String(testFlowContent),
		Id:      aws.String(testModuleID),
		Name:    aws.String("example-module"),
		State:   types.ContactFlowModuleStateActive,
	}}, nil
}

func (f *fakeConnect) ListUsers(_ context.Context, _ *connect.ListUsersInput, _ ...func(*connect.Options)) (*connect.ListUsersOutput, error) {
	if err := f.errs["ListUsers"]; err != nil {
		return nil, err
	}
	return &connect.ListUsersOutput{UserSummaryList: []types.UserSummary{{
		Id:       aws.String(testUserID),
		Username: aws.String("example.user"),
	}}}, nil
}

func (f *fakeConnect) DescribeUser(_ context.Context, _ *connect.DescribeUserInput, _ ...func(*connect.Options)) (*connect.DescribeUserOutput, error) {
	if err := f.errs["DescribeUser"]; err != nil {
		return nil, err
	}
	if f.user != nil {
		return &connect.DescribeUserOutput{User: f.user}, nil
	}
	user := testUser()
	return &connect.DescribeUserOutput{User: &user}, nil
}

func (f *fakeConnect) ListRoutingProfiles(_ context.Context, _ *connect.ListRoutingProfilesInput, _ ...func(*connect.Options)) (*connect.ListRoutingProfilesOutput, error) {
	if err := f.errs["ListRoutingProfiles"]; err != nil {
		return nil, err
	}
	return &connect.ListRoutingProfilesOutput{RoutingProfileSummaryList: []types.RoutingProfileSummary{{
		Id:   aws.String(testProfileID),
		Name: aws.String("example-routing-profile"),
	}}}, nil
}

func (f *fakeConnect) DescribeRoutingProfile(_ context.Context, _ *connect.DescribeRoutingProfileInput, _ ...func(*connect.Options)) (*connect.DescribeRoutingProfileOutput, error) {
	if err := f.errs["DescribeRoutingProfile"]; err != nil {
		return nil, err
	}
	if f.routingProfile != nil {
		return &connect.DescribeRoutingProfileOutput{RoutingProfile: f.routingProfile}, nil
	}
	return &connect.DescribeRoutingProfileOutput{RoutingProfile: &types.RoutingProfile{
		DefaultOutboundQueueId: aws.String(testQueueID),
		Name:                   aws.String("example-routing-profile"),
		RoutingProfileId:       aws.String(testProfileID),
	}}, nil
}

func (f *fakeConnect) ListRoutingProfileQueues(_ context.Context, in *connect.ListRoutingProfileQueuesInput, _ ...func(*connect.Options)) (*connect.ListRoutingProfileQueuesOutput, error) {
	if err := f.errs["ListRoutingProfileQueues"]; err != nil {
		return nil, err
	}
	pages := f.profileQueuePages
	if pages == nil {
		pages = [][]types.RoutingProfileQueueConfigSummary{{{
			Channel:   types.ChannelVoice,
			Delay:     0,
			Priority:  aws.Int32(1),
			QueueId:   aws.String(testQueueID),
			QueueName: aws.String("example-queue"),
		}}}
	}
	page, next, err := pageOf(pages, in.NextToken)
	if err != nil {
		return nil, err
	}
	return &connect.ListRoutingProfileQueuesOutput{RoutingProfileQueueConfigSummaryList: page, NextToken: next}, nil
}

// pageOf returns the page of pages that token names (nil for the first) and the token of the page after it, nil
// after the last, as a Connect list call pages its answer
func pageOf[T any](pages [][]T, token *string) ([]T, *string, error) {
	i := 0
	if token != nil {
		var err error
		if i, err = strconv.Atoi(*token); err != nil || i < 1 || i >= len(pages) {
			return nil, nil, fmt.Errorf("fake: bad NextToken %q", *token)
		}
	}
	var next *string
	if i+1 < len(pages) {
		next = aws.String(strconv.Itoa(i + 1))
	}
	return pages[i], next, nil
}

func (f *fakeConnect) ListUserHierarchyGroups(_ context.Context, _ *connect.ListUserHierarchyGroupsInput, _ ...func(*connect.Options)) (*connect.ListUserHierarchyGroupsOutput, error) {
	if err := f.errs["ListUserHierarchyGroups"]; err != nil {
		return nil, err
	}
	return &connect.ListUserHierarchyGroupsOutput{UserHierarchyGroupSummaryList: []types.HierarchyGroupSummary{{
		Id: aws.String(testGroupID),
	}}}, nil
}

func (f *fakeConnect) DescribeUserHierarchyGroup(_ context.Context, _ *connect.DescribeUserHierarchyGroupInput, _ ...func(*connect.Options)) (*connect.DescribeUserHierarchyGroupOutput, error) {
	if err := f.errs["DescribeUserHierarchyGroup"]; err != nil {
		return nil, err
	}
	return &connect.DescribeUserHierarchyGroupOutput{HierarchyGroup: &types.HierarchyGroup{
		Id:      aws.String(testGroupID),
		LevelId: aws.String("1"),
		Name:    aws.String("example-group"),
	}}, nil
}

func (f *fakeConnect) DescribeUserHierarchyStructure(_ context.Context, _ *connect.DescribeUserHierarchyStructureInput, _ ...func(*connect.Options)) (*connect.DescribeUserHierarchyStructureOutput, error) {
	if err := f.errs["DescribeUserHierarchyStructure"]; err != nil {
		return nil, err
	}
	return &connect.DescribeUserHierarchyStructureOutput{HierarchyStructure: &types.HierarchyStructure{
		LevelOne: &types.HierarchyLevel{
			Id:   aws.String(testLevelID),
			Name: aws.String("example-level"),
		},
	}}, nil
}

func (f *fakeConnect) ListQueues(_ context.Context, _ *connect.ListQueuesInput, _ ...func(*connect.Options)) (*connect.ListQueuesOutput, error) {
	if err := f.errs["ListQueues"]; err != nil {
		return nil, err
	}
	return &connect.ListQueuesOutput{QueueSummaryList: []types.QueueSummary{
		{Id: aws.String(testQueueID), Name: aws.String("example-queue"), QueueType: types.QueueTypeStandard},
		// Agent queues are skipped: DescribeQueue below would return the standard queue for it
		{Id: aws.String(testAgentQueueID), Name: aws.String("agent-queue"), QueueType: types.QueueTypeAgent},
	}}, nil
}

func (f *fakeConnect) DescribeQueue(_ context.Context, _ *connect.DescribeQueueInput, _ ...func(*connect.Options)) (*connect.DescribeQueueOutput, error) {
	if err := f.errs["DescribeQueue"]; err != nil {
		return nil, err
	}
	return &connect.DescribeQueueOutput{Queue: &types.Queue{
		Name:    aws.String("example-queue"),
		QueueId: aws.String(testQueueID),
		Status:  types.QueueStatusEnabled,
	}}, nil
}

// Restore calls: each records its input

func (f *fakeConnect) UpdateContactFlowContent(_ context.Context, in *connect.UpdateContactFlowContentInput, _ ...func(*connect.Options)) (*connect.UpdateContactFlowContentOutput, error) {
	if err := f.errs["UpdateContactFlowContent"]; err != nil {
		return nil, err
	}
	f.calls = append(f.calls, in)
	return &connect.UpdateContactFlowContentOutput{}, nil
}

func (f *fakeConnect) CreateContactFlow(_ context.Context, in *connect.CreateContactFlowInput, _ ...func(*connect.Options)) (*connect.CreateContactFlowOutput, error) {
	if err := f.errs["CreateContactFlow"]; err != nil {
		return nil, err
	}
	f.calls = append(f.calls, in)
	return &connect.CreateContactFlowOutput{}, nil
}

func (f *fakeConnect) UpdateUserIdentityInfo(_ context.Context, in *connect.UpdateUserIdentityInfoInput, _ ...func(*connect.Options)) (*connect.UpdateUserIdentityInfoOutput, error) {
	if err := f.errs["UpdateUserIdentityInfo"]; err != nil {
		return nil, err
	}
	f.calls = append(f.calls, in)
	return &connect.UpdateUserIdentityInfoOutput{}, nil
}

func (f *fakeConnect) UpdateUserSecurityProfiles(_ context.Context, in *connect.UpdateUserSecurityProfilesInput, _ ...func(*connect.Options)) (*connect.UpdateUserSecurityProfilesOutput, error) {
	if err := f.errs["UpdateUserSecurityProfiles"]; err != nil {
		return nil, err
	}
	f.calls = append(f.calls, in)
	return &connect.UpdateUserSecurityProfilesOutput{}, nil
}

func (f *fakeConnect) UpdateUserPhoneConfig(_ context.Context, in *connect.UpdateUserPhoneConfigInput, _ ...func(*connect.Options)) (*connect.UpdateUserPhoneConfigOutput, error) {
	if err := f.errs["UpdateUserPhoneConfig"]; err != nil {
		return nil, err
	}
	f.calls = append(f.calls, in)
	return &connect.UpdateUserPhoneConfigOutput{}, nil
}

func (f *fakeConnect) UpdateUserRoutingProfile(_ context.Context, in *connect.UpdateUserRoutingProfileInput, _ ...func(*connect.Options)) (*connect.UpdateUserRoutingProfileOutput, error) {
	if err := f.errs["UpdateUserRoutingProfile"]; err != nil {
		return nil, err
	}
	f.calls = append(f.calls, in)
	return &connect.UpdateUserRoutingProfileOutput{}, nil
}

func (f *fakeConnect) CreateUser(_ context.Context, in *connect.CreateUserInput, _ ...func(*connect.Options)) (*connect.CreateUserOutput, error) {
	if err := f.errs["CreateUser"]; err != nil {
		return nil, err
	}
	f.calls = append(f.calls, in)
	return &connect.CreateUserOutput{}, nil
}

func (f *fakeConnect) UpdateUserHierarchy(_ context.Context, in *connect.UpdateUserHierarchyInput, _ ...func(*connect.Options)) (*connect.UpdateUserHierarchyOutput, error) {
	if err := f.errs["UpdateUserHierarchy"]; err != nil {
		return nil, err
	}
	f.calls = append(f.calls, in)
	return &connect.UpdateUserHierarchyOutput{}, nil
}

func (f *fakeConnect) CreateRoutingProfile(_ context.Context, in *connect.CreateRoutingProfileInput, _ ...func(*connect.Options)) (*connect.CreateRoutingProfileOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.CreateRoutingProfileOutput{RoutingProfileId: aws.String(testNewProfileID)}, nil
}

func (f *fakeConnect) UpdateRoutingProfileName(_ context.Context, in *connect.UpdateRoutingProfileNameInput, _ ...func(*connect.Options)) (*connect.UpdateRoutingProfileNameOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.UpdateRoutingProfileNameOutput{}, nil
}

func (f *fakeConnect) UpdateRoutingProfileConcurrency(_ context.Context, in *connect.UpdateRoutingProfileConcurrencyInput, _ ...func(*connect.Options)) (*connect.UpdateRoutingProfileConcurrencyOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.UpdateRoutingProfileConcurrencyOutput{}, nil
}

func (f *fakeConnect) UpdateRoutingProfileDefaultOutboundQueue(_ context.Context, in *connect.UpdateRoutingProfileDefaultOutboundQueueInput, _ ...func(*connect.Options)) (*connect.UpdateRoutingProfileDefaultOutboundQueueOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.UpdateRoutingProfileDefaultOutboundQueueOutput{}, nil
}

func (f *fakeConnect) AssociateRoutingProfileQueues(_ context.Context, in *connect.AssociateRoutingProfileQueuesInput, _ ...func(*connect.Options)) (*connect.AssociateRoutingProfileQueuesOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.AssociateRoutingProfileQueuesOutput{}, nil
}

func (f *fakeConnect) UpdateRoutingProfileQueues(_ context.Context, in *connect.UpdateRoutingProfileQueuesInput, _ ...func(*connect.Options)) (*connect.UpdateRoutingProfileQueuesOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.UpdateRoutingProfileQueuesOutput{}, nil
}

// fakeS3 is an in-memory bucket store keyed by bucket and the exact object key, so a test sees the keys as written.
type fakeS3 struct {
	S3API
	objects map[string][]byte
	puts    []*s3.PutObjectInput
	gets    []string // the keys GetObject was asked for, in order
}

func newFakeS3() *fakeS3 {
	return &fakeS3{objects: map[string][]byte{}}
}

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
	f.gets = append(f.gets, aws.ToString(in.Key))
	body, ok := f.objects[aws.ToString(in.Bucket)+"\x00"+aws.ToString(in.Key)]
	if !ok {
		return nil, &s3types.NoSuchKey{Message: aws.String("no such key: " + aws.ToString(in.Key))}
	}
	return &s3.GetObjectOutput{Body: io.NopCloser(bytes.NewReader(body))}, nil
}

// keys lists the object keys written, in order
func (f *fakeS3) keys() []string {
	var keys []string
	for _, p := range f.puts {
		keys = append(keys, aws.ToString(p.Key))
	}
	return keys
}

// UpdateContactFlowName is RenameFlows's call; it records its input
func (f *fakeConnect) UpdateContactFlowName(_ context.Context, in *connect.UpdateContactFlowNameInput, _ ...func(*connect.Options)) (*connect.UpdateContactFlowNameOutput, error) {
	if err := f.errs["UpdateContactFlowName"]; err != nil {
		return nil, err
	}
	f.calls = append(f.calls, in)
	return &connect.UpdateContactFlowNameOutput{}, nil
}
