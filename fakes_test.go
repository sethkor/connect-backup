package connect_backup

import (
	"bytes"
	"fmt"
	"io"

	"github.com/aws/aws-sdk-go/aws"
	"github.com/aws/aws-sdk-go/aws/awserr"
	"github.com/aws/aws-sdk-go/service/connect"
	"github.com/aws/aws-sdk-go/service/connect/connectiface"
	"github.com/aws/aws-sdk-go/service/s3"
	"github.com/aws/aws-sdk-go/service/s3/s3iface"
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

func testFlow() connect.ContactFlow {
	return connect.ContactFlow{
		Arn:     aws.String(testInstanceArn + "/contact-flow/" + testFlowID),
		Content: aws.String(testFlowContent),
		Id:      aws.String(testFlowID),
		Name:    aws.String("example-flow"),
		Type:    aws.String(connect.ContactFlowTypeContactFlow),
	}
}

func testUser() connect.User {
	return connect.User{
		Id: aws.String(testUserID),
		IdentityInfo: &connect.UserIdentityInfo{
			FirstName: aws.String("Example"),
			LastName:  aws.String("User"),
		},
		RoutingProfileId:   aws.String(testProfileID),
		SecurityProfileIds: []*string{aws.String(testSecProfileID)},
		Username:           aws.String("example.user"),
	}
}

// fakeConnect is a Connect client holding one of each backed-up resource. It embeds the interface, so a call it
// doesn't implement panics: a test fails loudly when the code under test calls something unexpected.
// The restore calls record their inputs in calls, in order.
type fakeConnect struct {
	connectiface.ConnectAPI
	calls []interface{}
	// listBotsErr, when set, is ListBotsPages's answer (a role without connect:ListBots, say)
	listBotsErr error
	// routingProfile, when set, is DescribeRoutingProfile's answer in place of the default profile
	routingProfile *connect.RoutingProfile
}

func (f *fakeConnect) ListInstancesPages(_ *connect.ListInstancesInput, fn func(*connect.ListInstancesOutput, bool) bool) error {
	fn(&connect.ListInstancesOutput{InstanceSummaryList: []*connect.InstanceSummary{{
		Id:            aws.String(testInstanceID),
		InstanceAlias: aws.String("example-instance"),
	}}}, true)
	return nil
}

func (f *fakeConnect) DescribeInstance(_ *connect.DescribeInstanceInput) (*connect.DescribeInstanceOutput, error) {
	return &connect.DescribeInstanceOutput{Instance: &connect.Instance{
		Arn:                 aws.String(testInstanceArn),
		Id:                  aws.String(testInstanceID),
		InboundCallsEnabled: aws.Bool(true),
		InstanceAlias:       aws.String("example-instance"),
	}}, nil
}

func (f *fakeConnect) ListInstanceAttributesPages(_ *connect.ListInstanceAttributesInput, fn func(*connect.ListInstanceAttributesOutput, bool) bool) error {
	fn(&connect.ListInstanceAttributesOutput{Attributes: []*connect.Attribute{{
		AttributeType: aws.String(connect.InstanceAttributeTypeContactflowLogs),
		Value:         aws.String("true"),
	}}}, true)
	return nil
}

func (f *fakeConnect) ListLambdaFunctionsPages(_ *connect.ListLambdaFunctionsInput, fn func(*connect.ListLambdaFunctionsOutput, bool) bool) error {
	fn(&connect.ListLambdaFunctionsOutput{LambdaFunctions: []*string{
		aws.String("arn:aws:lambda:us-east-1:000000000000:function:example-function"),
	}}, true)
	return nil
}

func (f *fakeConnect) ListLexBotsPages(_ *connect.ListLexBotsInput, fn func(*connect.ListLexBotsOutput, bool) bool) error {
	fn(&connect.ListLexBotsOutput{LexBots: []*connect.LexBot{{
		LexRegion: aws.String("us-east-1"),
		Name:      aws.String("ExampleBot"),
	}}}, true)
	return nil
}

// ListBotsPages answers for Lex V2 only, the one version backupLex asks it for: V1 bots come from ListLexBotsPages
func (f *fakeConnect) ListBotsPages(in *connect.ListBotsInput, fn func(*connect.ListBotsOutput, bool) bool) error {
	if f.listBotsErr != nil {
		return f.listBotsErr
	}
	if aws.StringValue(in.LexVersion) != connect.LexVersionV2 {
		return fmt.Errorf("fake ListBots: LexVersion %q, want %q", aws.StringValue(in.LexVersion), connect.LexVersionV2)
	}
	fn(&connect.ListBotsOutput{LexBots: []*connect.LexBotConfig{{
		LexV2Bot: &connect.LexV2Bot{AliasArn: aws.String(testLexV2AliasArn)},
	}}}, true)
	return nil
}

func (f *fakeConnect) ListPrompts(_ *connect.ListPromptsInput) (*connect.ListPromptsOutput, error) {
	return &connect.ListPromptsOutput{PromptSummaryList: []*connect.PromptSummary{{
		Id:   aws.String(testPromptID),
		Name: aws.String("example-prompt"),
	}}}, nil
}

func (f *fakeConnect) ListHoursOfOperationsPages(_ *connect.ListHoursOfOperationsInput, fn func(*connect.ListHoursOfOperationsOutput, bool) bool) error {
	fn(&connect.ListHoursOfOperationsOutput{HoursOfOperationSummaryList: []*connect.HoursOfOperationSummary{{
		Id: aws.String(testHoursID),
	}}}, true)
	return nil
}

func (f *fakeConnect) DescribeHoursOfOperation(_ *connect.DescribeHoursOfOperationInput) (*connect.DescribeHoursOfOperationOutput, error) {
	return &connect.DescribeHoursOfOperationOutput{HoursOfOperation: &connect.HoursOfOperation{
		HoursOfOperationId: aws.String(testHoursID),
		Name:               aws.String("example-hours"),
		TimeZone:           aws.String("UTC"),
	}}, nil
}

func (f *fakeConnect) ListQuickConnectsPages(_ *connect.ListQuickConnectsInput, fn func(*connect.ListQuickConnectsOutput, bool) bool) error {
	fn(&connect.ListQuickConnectsOutput{QuickConnectSummaryList: []*connect.QuickConnectSummary{{
		Id:               aws.String(testQuickID),
		Name:             aws.String("example-quick-connect"),
		QuickConnectType: aws.String(connect.QuickConnectTypeUser),
	}}}, true)
	return nil
}

func (f *fakeConnect) ListContactFlowsPages(_ *connect.ListContactFlowsInput, fn func(*connect.ListContactFlowsOutput, bool) bool) error {
	fn(&connect.ListContactFlowsOutput{ContactFlowSummaryList: []*connect.ContactFlowSummary{{
		Id:   aws.String(testFlowID),
		Name: aws.String("example-flow"),
	}}}, true)
	return nil
}

func (f *fakeConnect) DescribeContactFlow(_ *connect.DescribeContactFlowInput) (*connect.DescribeContactFlowOutput, error) {
	flow := testFlow()
	return &connect.DescribeContactFlowOutput{ContactFlow: &flow}, nil
}

func (f *fakeConnect) ListContactFlowModulesPages(_ *connect.ListContactFlowModulesInput, fn func(*connect.ListContactFlowModulesOutput, bool) bool) error {
	fn(&connect.ListContactFlowModulesOutput{ContactFlowModulesSummaryList: []*connect.ContactFlowModuleSummary{{
		Id:   aws.String(testModuleID),
		Name: aws.String("example-module"),
	}}}, true)
	return nil
}

func (f *fakeConnect) DescribeContactFlowModule(_ *connect.DescribeContactFlowModuleInput) (*connect.DescribeContactFlowModuleOutput, error) {
	return &connect.DescribeContactFlowModuleOutput{ContactFlowModule: &connect.ContactFlowModule{
		Content: aws.String(testFlowContent),
		Id:      aws.String(testModuleID),
		Name:    aws.String("example-module"),
		State:   aws.String(connect.ContactFlowModuleStateActive),
	}}, nil
}

func (f *fakeConnect) ListUsersPages(_ *connect.ListUsersInput, fn func(*connect.ListUsersOutput, bool) bool) error {
	fn(&connect.ListUsersOutput{UserSummaryList: []*connect.UserSummary{{
		Id:       aws.String(testUserID),
		Username: aws.String("example.user"),
	}}}, true)
	return nil
}

func (f *fakeConnect) DescribeUser(_ *connect.DescribeUserInput) (*connect.DescribeUserOutput, error) {
	user := testUser()
	return &connect.DescribeUserOutput{User: &user}, nil
}

func (f *fakeConnect) ListRoutingProfilesPages(_ *connect.ListRoutingProfilesInput, fn func(*connect.ListRoutingProfilesOutput, bool) bool) error {
	fn(&connect.ListRoutingProfilesOutput{RoutingProfileSummaryList: []*connect.RoutingProfileSummary{{
		Id:   aws.String(testProfileID),
		Name: aws.String("example-routing-profile"),
	}}}, true)
	return nil
}

func (f *fakeConnect) DescribeRoutingProfile(_ *connect.DescribeRoutingProfileInput) (*connect.DescribeRoutingProfileOutput, error) {
	if f.routingProfile != nil {
		return &connect.DescribeRoutingProfileOutput{RoutingProfile: f.routingProfile}, nil
	}
	return &connect.DescribeRoutingProfileOutput{RoutingProfile: &connect.RoutingProfile{
		DefaultOutboundQueueId: aws.String(testQueueID),
		Name:                   aws.String("example-routing-profile"),
		RoutingProfileId:       aws.String(testProfileID),
	}}, nil
}

func (f *fakeConnect) ListRoutingProfileQueuesPages(_ *connect.ListRoutingProfileQueuesInput, fn func(*connect.ListRoutingProfileQueuesOutput, bool) bool) error {
	fn(&connect.ListRoutingProfileQueuesOutput{RoutingProfileQueueConfigSummaryList: []*connect.RoutingProfileQueueConfigSummary{{
		Channel:   aws.String(connect.ChannelVoice),
		Delay:     aws.Int64(0),
		Priority:  aws.Int64(1),
		QueueId:   aws.String(testQueueID),
		QueueName: aws.String("example-queue"),
	}}}, true)
	return nil
}

func (f *fakeConnect) ListUserHierarchyGroupsPages(_ *connect.ListUserHierarchyGroupsInput, fn func(*connect.ListUserHierarchyGroupsOutput, bool) bool) error {
	fn(&connect.ListUserHierarchyGroupsOutput{UserHierarchyGroupSummaryList: []*connect.HierarchyGroupSummary{{
		Id: aws.String(testGroupID),
	}}}, true)
	return nil
}

func (f *fakeConnect) DescribeUserHierarchyGroup(_ *connect.DescribeUserHierarchyGroupInput) (*connect.DescribeUserHierarchyGroupOutput, error) {
	return &connect.DescribeUserHierarchyGroupOutput{HierarchyGroup: &connect.HierarchyGroup{
		Id:      aws.String(testGroupID),
		LevelId: aws.String("1"),
		Name:    aws.String("example-group"),
	}}, nil
}

func (f *fakeConnect) DescribeUserHierarchyStructure(_ *connect.DescribeUserHierarchyStructureInput) (*connect.DescribeUserHierarchyStructureOutput, error) {
	return &connect.DescribeUserHierarchyStructureOutput{HierarchyStructure: &connect.HierarchyStructure{
		LevelOne: &connect.HierarchyLevel{
			Id:   aws.String(testLevelID),
			Name: aws.String("example-level"),
		},
	}}, nil
}

func (f *fakeConnect) ListQueuesPages(_ *connect.ListQueuesInput, fn func(*connect.ListQueuesOutput, bool) bool) error {
	fn(&connect.ListQueuesOutput{QueueSummaryList: []*connect.QueueSummary{
		{Id: aws.String(testQueueID), Name: aws.String("example-queue"), QueueType: aws.String(connect.QueueTypeStandard)},
		// Agent queues are skipped: DescribeQueue below would return the standard queue for it
		{Id: aws.String(testAgentQueueID), Name: aws.String("agent-queue"), QueueType: aws.String(connect.QueueTypeAgent)},
	}}, true)
	return nil
}

func (f *fakeConnect) DescribeQueue(_ *connect.DescribeQueueInput) (*connect.DescribeQueueOutput, error) {
	return &connect.DescribeQueueOutput{Queue: &connect.Queue{
		Name:    aws.String("example-queue"),
		QueueId: aws.String(testQueueID),
		Status:  aws.String(connect.QueueStatusEnabled),
	}}, nil
}

// Restore calls: each records its input

func (f *fakeConnect) UpdateContactFlowContent(in *connect.UpdateContactFlowContentInput) (*connect.UpdateContactFlowContentOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.UpdateContactFlowContentOutput{}, nil
}

func (f *fakeConnect) CreateContactFlow(in *connect.CreateContactFlowInput) (*connect.CreateContactFlowOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.CreateContactFlowOutput{}, nil
}

func (f *fakeConnect) UpdateUserIdentityInfo(in *connect.UpdateUserIdentityInfoInput) (*connect.UpdateUserIdentityInfoOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.UpdateUserIdentityInfoOutput{}, nil
}

func (f *fakeConnect) UpdateUserSecurityProfiles(in *connect.UpdateUserSecurityProfilesInput) (*connect.UpdateUserSecurityProfilesOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.UpdateUserSecurityProfilesOutput{}, nil
}

func (f *fakeConnect) UpdateUserPhoneConfig(in *connect.UpdateUserPhoneConfigInput) (*connect.UpdateUserPhoneConfigOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.UpdateUserPhoneConfigOutput{}, nil
}

func (f *fakeConnect) UpdateUserRoutingProfile(in *connect.UpdateUserRoutingProfileInput) (*connect.UpdateUserRoutingProfileOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.UpdateUserRoutingProfileOutput{}, nil
}

func (f *fakeConnect) CreateRoutingProfile(in *connect.CreateRoutingProfileInput) (*connect.CreateRoutingProfileOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.CreateRoutingProfileOutput{RoutingProfileId: aws.String(testNewProfileID)}, nil
}

func (f *fakeConnect) UpdateRoutingProfileName(in *connect.UpdateRoutingProfileNameInput) (*connect.UpdateRoutingProfileNameOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.UpdateRoutingProfileNameOutput{}, nil
}

func (f *fakeConnect) UpdateRoutingProfileConcurrency(in *connect.UpdateRoutingProfileConcurrencyInput) (*connect.UpdateRoutingProfileConcurrencyOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.UpdateRoutingProfileConcurrencyOutput{}, nil
}

func (f *fakeConnect) UpdateRoutingProfileDefaultOutboundQueue(in *connect.UpdateRoutingProfileDefaultOutboundQueueInput) (*connect.UpdateRoutingProfileDefaultOutboundQueueOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.UpdateRoutingProfileDefaultOutboundQueueOutput{}, nil
}

func (f *fakeConnect) AssociateRoutingProfileQueues(in *connect.AssociateRoutingProfileQueuesInput) (*connect.AssociateRoutingProfileQueuesOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.AssociateRoutingProfileQueuesOutput{}, nil
}

func (f *fakeConnect) UpdateRoutingProfileQueues(in *connect.UpdateRoutingProfileQueuesInput) (*connect.UpdateRoutingProfileQueuesOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.UpdateRoutingProfileQueuesOutput{}, nil
}

// fakeS3 is an in-memory bucket store keyed by bucket and the exact object key, so a test sees the keys as written.
type fakeS3 struct {
	s3iface.S3API
	objects map[string][]byte
	puts    []*s3.PutObjectInput
}

func newFakeS3() *fakeS3 {
	return &fakeS3{objects: map[string][]byte{}}
}

func (f *fakeS3) PutObject(in *s3.PutObjectInput) (*s3.PutObjectOutput, error) {
	body, err := io.ReadAll(in.Body)
	if err != nil {
		return nil, err
	}
	f.puts = append(f.puts, in)
	f.objects[aws.StringValue(in.Bucket)+"\x00"+aws.StringValue(in.Key)] = body
	return &s3.PutObjectOutput{}, nil
}

func (f *fakeS3) GetObject(in *s3.GetObjectInput) (*s3.GetObjectOutput, error) {
	body, ok := f.objects[aws.StringValue(in.Bucket)+"\x00"+aws.StringValue(in.Key)]
	if !ok {
		return nil, awserr.New(s3.ErrCodeNoSuchKey, "no such key: "+aws.StringValue(in.Key), nil)
	}
	return &s3.GetObjectOutput{Body: io.NopCloser(bytes.NewReader(body))}, nil
}

// keys lists the object keys written, in order
func (f *fakeS3) keys() []string {
	var keys []string
	for _, p := range f.puts {
		keys = append(keys, aws.StringValue(p.Key))
	}
	return keys
}
