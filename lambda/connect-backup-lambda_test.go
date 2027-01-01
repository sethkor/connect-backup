package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
	"github.com/aws/aws-sdk-go-v2/service/lexmodelsv2"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/sethkor/connect-backup"
)

// Fixture IDs: obviously fake, so nothing here looks like a real instance or account.
const (
	testInstanceID  = "00000000-0000-0000-0000-000000000000"
	testOtherID     = "00000000-0000-0000-0000-0000000000ff"
	testFlowID      = "00000000-0000-0000-0000-000000000002"
	testBucket      = "example-bucket"
	testInstanceArn = "arn:aws:connect:us-east-1:000000000000:instance/" + testInstanceID
)

var errBoom = errors.New("boom: the Connect call failed")

// fakeConnect is an account with one instance holding one flow; every other list is empty. errs makes a call fail:
// the error under the method's name is its answer. calls records the methods called, in order. A call it doesn't
// implement panics through the nil embedded interface. (The root package's fakes are in its _test files, which other
// packages can't import.)
type fakeConnect struct {
	connect_backup.ConnectAPI
	bots  []types.LexBotConfig // the Lex V2 bots ListBots gives
	errs  map[string]error
	calls []string
}

func (f *fakeConnect) call(method string) error {
	f.calls = append(f.calls, method)
	return f.errs[method]
}

func (f *fakeConnect) ListInstances(_ context.Context, _ *connect.ListInstancesInput, _ ...func(*connect.Options)) (*connect.ListInstancesOutput, error) {
	if err := f.call("ListInstances"); err != nil {
		return nil, err
	}
	return &connect.ListInstancesOutput{InstanceSummaryList: []types.InstanceSummary{{
		Id:            aws.String(testInstanceID),
		InstanceAlias: aws.String("example-instance"),
	}}}, nil
}

func (f *fakeConnect) DescribeInstance(_ context.Context, _ *connect.DescribeInstanceInput, _ ...func(*connect.Options)) (*connect.DescribeInstanceOutput, error) {
	return &connect.DescribeInstanceOutput{Instance: &types.Instance{Id: aws.String(testInstanceID)}},
		f.call("DescribeInstance")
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
	return &connect.ListHoursOfOperationsOutput{}, f.call("ListHoursOfOperations")
}

func (f *fakeConnect) ListQuickConnects(_ context.Context, _ *connect.ListQuickConnectsInput, _ ...func(*connect.Options)) (*connect.ListQuickConnectsOutput, error) {
	return &connect.ListQuickConnectsOutput{}, f.call("ListQuickConnects")
}

func (f *fakeConnect) SearchContactFlows(_ context.Context, _ *connect.SearchContactFlowsInput, _ ...func(*connect.Options)) (*connect.SearchContactFlowsOutput, error) {
	return &connect.SearchContactFlowsOutput{}, f.call("SearchContactFlows")
}

func (f *fakeConnect) ListContactFlows(_ context.Context, _ *connect.ListContactFlowsInput, _ ...func(*connect.Options)) (*connect.ListContactFlowsOutput, error) {
	return &connect.ListContactFlowsOutput{ContactFlowSummaryList: []types.ContactFlowSummary{{
		Id: aws.String(testFlowID), Name: aws.String("example-flow"),
	}}}, f.call("ListContactFlows")
}

func (f *fakeConnect) DescribeContactFlow(_ context.Context, _ *connect.DescribeContactFlowInput, _ ...func(*connect.Options)) (*connect.DescribeContactFlowOutput, error) {
	return &connect.DescribeContactFlowOutput{ContactFlow: &types.ContactFlow{
		Arn:     aws.String(testInstanceArn + "/contact-flow/" + testFlowID),
		Content: aws.String(`{"Version":"2019-10-30","Actions":[]}`),
		Id:      aws.String(testFlowID),
		Name:    aws.String("example-flow"),
		Type:    types.ContactFlowTypeContactFlow,
	}}, f.call("DescribeContactFlow")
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

func (f *fakeConnect) ListUsers(_ context.Context, _ *connect.ListUsersInput, _ ...func(*connect.Options)) (*connect.ListUsersOutput, error) {
	return &connect.ListUsersOutput{}, f.call("ListUsers")
}

func (f *fakeConnect) ListRoutingProfiles(_ context.Context, _ *connect.ListRoutingProfilesInput, _ ...func(*connect.Options)) (*connect.ListRoutingProfilesOutput, error) {
	return &connect.ListRoutingProfilesOutput{}, f.call("ListRoutingProfiles")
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

// fakeS3 records the objects put
type fakeS3 struct {
	connect_backup.S3API
	puts []*s3.PutObjectInput
}

func (f *fakeS3) PutObject(_ context.Context, in *s3.PutObjectInput, _ ...func(*s3.Options)) (*s3.PutObjectOutput, error) {
	if _, err := io.ReadAll(in.Body); err != nil {
		return nil, err
	}
	f.puts = append(f.puts, in)
	return &s3.PutObjectOutput{}, nil
}

// fakeLex is Lex giving every bot and alias the same names, or failing every call with err. It can't export: exports counts
// the times it was asked to.
type fakeLex struct {
	connect_backup.LexAPI
	err     error
	exports int
}

func (f *fakeLex) CreateExport(_ context.Context, _ *lexmodelsv2.CreateExportInput, _ ...func(*lexmodelsv2.Options)) (*lexmodelsv2.CreateExportOutput, error) {
	f.exports++
	return nil, errBoom
}

func (f *fakeLex) DescribeBot(_ context.Context, _ *lexmodelsv2.DescribeBotInput, _ ...func(*lexmodelsv2.Options)) (*lexmodelsv2.DescribeBotOutput, error) {
	return &lexmodelsv2.DescribeBotOutput{BotName: aws.String("ExampleV2Bot")}, f.err
}

func (f *fakeLex) DescribeBotAlias(_ context.Context, _ *lexmodelsv2.DescribeBotAliasInput, _ ...func(*lexmodelsv2.Options)) (*lexmodelsv2.DescribeBotAliasOutput, error) {
	return &lexmodelsv2.DescribeBotAliasOutput{BotAliasName: aws.String("live"), BotVersion: aws.String("3")}, f.err
}

// testHandler is a handler on fakes, recording what it was asked for
type testHandler struct {
	connect   *fakeConnect
	lex       *fakeLex
	s3        *fakeS3
	configErr error
	loaded    bool
}

func newTestHandler() *testHandler {
	return &testHandler{connect: &fakeConnect{}, lex: &fakeLex{}, s3: &fakeS3{}}
}

func (th *testHandler) handle(req Request) (Response, error) {
	return handler{
		loadConfig: func(context.Context, string, string) (aws.Config, error) {
			th.loaded = true
			return aws.Config{}, th.configErr
		},
		connect: func(aws.Config) connect_backup.ConnectAPI { return th.connect },
		lex:     func(aws.Config) connect_backup.LexAPI { return th.lex },
		s3:      func(aws.Config) connect_backup.S3API { return th.s3 },
	}.handle(context.Background(), req)
}

// clearEnv unsets the handler's environment variables for the test
func clearEnv(t *testing.T) {
	for _, env := range []string{"CONNECT_INSTANCE_ID", "S3_DEST_URL", "FLOWS_RAW", "VERSIONS", "LEX_BOTS", "BUCKET_OWNER_FULL_CONTROL"} {
		t.Setenv(env, "")
	}
}

// TestHandleSettings checks where the instance, destination and switches come from: the event first, then the
// environment variables, and every object goes where they say with the ACL they say
func TestHandleSettings(t *testing.T) {
	yes, no := true, false
	tests := []struct {
		name      string
		req       Request
		env       map[string]string
		wantKey   string // the prefix every key has
		wantACL   s3types.ObjectCannedACL
		wantRaw   bool
		wantVers  bool // every flow version backed up
		wantOther bool // the instance asked for isn't the account's: the backup fails
	}{
		{name: "all from the event",
			req:     Request{ConnectInstanceId: testInstanceID, S3DestURL: "s3://" + testBucket + "/event", BucketOwnerFullControl: &yes, FlowsRaw: &yes, Versions: &yes},
			wantKey: "event/" + testInstanceID + "/", wantACL: s3types.ObjectCannedACLBucketOwnerFullControl, wantRaw: true, wantVers: true},
		{name: "all from the environment",
			env: map[string]string{"CONNECT_INSTANCE_ID": testInstanceID, "S3_DEST_URL": "s3://" + testBucket + "/env",
				"BUCKET_OWNER_FULL_CONTROL": "true", "FLOWS_RAW": "true", "VERSIONS": "true"},
			wantKey: "env/" + testInstanceID + "/", wantACL: s3types.ObjectCannedACLBucketOwnerFullControl, wantRaw: true, wantVers: true},
		{name: "the event over the environment",
			req: Request{ConnectInstanceId: testInstanceID, S3DestURL: "s3://" + testBucket + "/event", BucketOwnerFullControl: &no, FlowsRaw: &no, Versions: &no},
			env: map[string]string{"CONNECT_INSTANCE_ID": testOtherID, "S3_DEST_URL": "s3://" + testBucket + "/env",
				"BUCKET_OWNER_FULL_CONTROL": "true", "FLOWS_RAW": "true", "VERSIONS": "true"},
			wantKey: "event/" + testInstanceID + "/"},
		{name: "no instance: every instance",
			env:     map[string]string{"S3_DEST_URL": "s3://" + testBucket},
			wantKey: testInstanceID + "/"},
		{name: "an instance the account hasn't got",
			req:       Request{ConnectInstanceId: testOtherID, S3DestURL: "s3://" + testBucket},
			wantOther: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clearEnv(t)
			for k, v := range tt.env {
				t.Setenv(k, v)
			}
			th := newTestHandler()
			resp, err := th.handle(tt.req)
			if tt.wantOther {
				if err == nil || resp.Answer == "Processing Successful" {
					t.Errorf("handle() = %q, %v, want a failure", resp.Answer, err)
				}
				return
			}
			if err != nil || resp.Answer != "Processing Successful" {
				t.Fatalf("handle() = %q, %v", resp.Answer, err)
			}
			if len(th.s3.puts) == 0 {
				t.Fatal("nothing put")
			}
			raw, vers := false, false
			for _, p := range th.s3.puts {
				key := aws.ToString(p.Key)
				if aws.ToString(p.Bucket) != testBucket || !strings.HasPrefix(key, tt.wantKey) {
					t.Errorf("put s3://%s/%s, want it under s3://%s/%s", aws.ToString(p.Bucket), key, testBucket, tt.wantKey)
				}
				if p.ACL != tt.wantACL {
					t.Errorf("%s put with ACL %q, want %q", key, p.ACL, tt.wantACL)
				}
				raw = raw || strings.Contains(key, "/flows-raw/")
				vers = vers || strings.Contains(key, "/flow-versions/")
			}
			if vers != tt.wantVers {
				t.Errorf("flow versions written: %v, want %v", vers, tt.wantVers)
			}
			if raw != tt.wantRaw {
				t.Errorf("raw flows written: %v, want %v", raw, tt.wantRaw)
			}
		})
	}
}

// TestHandleErrors checks each failure fails the invocation with its answer, and that a missing or bad destination is
// refused before Connect is called
func TestHandleErrors(t *testing.T) {
	tests := []struct {
		name       string
		req        Request
		configErr  error
		errs       map[string]error
		wantAnswer string
		noConnect  bool
	}{
		{name: "no AWS configuration", req: Request{S3DestURL: "s3://" + testBucket}, configErr: errBoom,
			wantAnswer: "Could not load the AWS configuration", noConnect: true},
		{name: "no destination", wantAnswer: "No S3DestURL", noConnect: true},
		{name: "a malformed destination", req: Request{S3DestURL: "s3://bad host/"},
			wantAnswer: "was malformed", noConnect: true},
		{name: "a destination with no bucket", req: Request{S3DestURL: "s3:///prefix"},
			wantAnswer: "was malformed", noConnect: true},
		{name: "a destination that isn't S3", req: Request{S3DestURL: "https://" + testBucket + "/prefix"},
			wantAnswer: "was malformed", noConnect: true},
		{name: "the backup fails", req: Request{S3DestURL: "s3://" + testBucket},
			errs: map[string]error{"ListQueues": errBoom}, wantAnswer: "There was an error performing the backup"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clearEnv(t)
			th := newTestHandler()
			th.configErr = tt.configErr
			th.connect.errs = tt.errs
			resp, err := th.handle(tt.req)
			if err == nil {
				t.Fatal("handle() gave no error")
			}
			if !strings.Contains(resp.Answer, tt.wantAnswer) {
				t.Errorf("answer %q, want %q", resp.Answer, tt.wantAnswer)
			}
			if tt.noConnect && len(th.connect.calls) != 0 {
				t.Errorf("Connect called: %q", th.connect.calls)
			}
			if tt.errs != nil && !errors.Is(err, errBoom) {
				t.Errorf("handle() = %v, want it to wrap %v", err, errBoom)
			}
		})
	}
}

// TestHandlePermissionHint checks a backup Connect denies a call logs where the IAM actions are listed, and one that fails
// some other way doesn't
func TestHandlePermissionHint(t *testing.T) {
	old := logger
	t.Cleanup(func() { logger = old })
	for _, tt := range []struct {
		err  error
		want bool
	}{{&types.AccessDeniedException{}, true}, {errBoom, false}} {
		clearEnv(t)
		var out bytes.Buffer
		logger = slog.New(slog.NewJSONHandler(&out, nil))
		th := newTestHandler()
		th.connect.errs = map[string]error{"ListQueues": tt.err}
		if _, err := th.handle(Request{S3DestURL: "s3://" + testBucket}); !errors.Is(err, tt.err) {
			t.Errorf("handle() = %v, want it to wrap %v", err, tt.err)
		}
		if got := strings.Contains(out.String(), "README.md#upgrading"); got != tt.want {
			t.Errorf("%v: hint %v, want %v, in the log %s", tt.err, got, tt.want, out.String())
		}
	}
}

// TestHandleLexNames checks an invocation asks Lex for the names of the instance's V2 bots
func TestHandleLexNames(t *testing.T) {
	clearEnv(t)
	th := newTestHandler()
	th.connect.bots = []types.LexBotConfig{{LexV2Bot: &types.LexV2Bot{
		AliasArn: aws.String("arn:aws:lex:us-east-1:000000000000:bot-alias/EXAMPLEBOT/EXAMPLEALIAS")}}}
	th.lex.err = errBoom
	if _, err := th.handle(Request{S3DestURL: "s3://" + testBucket}); !errors.Is(err, errBoom) {
		t.Errorf("handle() = %v, want Lex's %v", err, errBoom)
	}
}

// TestHandleLexBots checks LexBots, in the event or else the environment, has the bots exported, and that it's off without
func TestHandleLexBots(t *testing.T) {
	yes, no := true, false
	for _, tt := range []struct {
		event *bool
		env   string
		want  int
	}{{nil, "", 0}, {&yes, "", 1}, {nil, "true", 1}, {&no, "true", 0}} {
		clearEnv(t)
		t.Setenv("LEX_BOTS", tt.env)
		th := newTestHandler()
		th.connect.bots = []types.LexBotConfig{{LexV2Bot: &types.LexV2Bot{
			AliasArn: aws.String("arn:aws:lex:us-east-1:000000000000:bot-alias/EXAMPLEBOT/EXAMPLEALIAS")}}}
		// The fake can't export, so an invocation that asks it to fails
		_, err := th.handle(Request{S3DestURL: "s3://" + testBucket, LexBots: tt.event})
		if th.lex.exports != tt.want || (err != nil) != (tt.want > 0) {
			t.Errorf("event %v, environment %q: %d exports, error %v, want %d", tt.event, tt.env, th.lex.exports, err, tt.want)
		}
	}
}

// TestHandleLogsJSON checks an invocation logs JSON lines alone: a failure at error level, one summary with its counts,
// and no line for each item written
func TestHandleLogsJSON(t *testing.T) {
	clearEnv(t)
	var out bytes.Buffer
	old := logger
	logger = slog.New(slog.NewJSONHandler(&out, nil))
	t.Cleanup(func() { logger = old })

	th := newTestHandler()
	th.connect.errs = map[string]error{"ListQueues": errBoom}
	if _, err := th.handle(Request{S3DestURL: "s3://" + testBucket}); !errors.Is(err, errBoom) {
		t.Fatalf("handle() = %v, want it to wrap %v", err, errBoom)
	}
	var failures, summaries int
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var r struct {
			Level, Msg, Type, Outcome string
			Failed                    int
			Types                     map[string]map[string]int
		}
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("line %q isn't JSON of the shape wanted: %v", line, err)
		}
		switch {
		case r.Outcome == "written":
			t.Errorf("a written item is logged: %s", line)
		case r.Outcome == "failed":
			failures++
			if r.Level != "ERROR" || r.Type != "queues" || !strings.Contains(r.Msg, errBoom.Error()) {
				t.Errorf("failure logged as %s", line)
			}
		case r.Msg == "Summary":
			summaries++
			if r.Failed != 1 || r.Types["queues"]["failed"] != 1 || r.Types["flows"]["written"] != 1 {
				t.Errorf("summary %s, want 1 queues failure and 1 flow written", line)
			}
		}
	}
	if failures != 1 || summaries != 1 {
		t.Errorf("%d failures and %d summaries logged, want 1 of each:\n%s", failures, summaries, out.String())
	}
}

// TestRunBackupFails checks a failed backup fails the invocation: it used to answer "Processing Successful"
// (https://github.com/sethkor/connect-backup/issues/60)
func TestRunBackupFails(t *testing.T) {
	tests := []struct {
		name string
		svc  *fakeConnect
		id   string
	}{
		{"list instances fails", &fakeConnect{errs: map[string]error{"ListInstances": errBoom}}, ""},
		{"instance not found", &fakeConnect{}, testOtherID},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp, err := runBackup(context.Background(), connect_backup.ConnectBackup{
				Svc:             tt.svc,
				TheWriter:       &connect_backup.StdoutWriter{},
				ConnectInstance: types.Instance{Id: aws.String(tt.id)},
			})
			if err == nil {
				t.Fatal("runBackup() gave no error")
			}
			if listErr := tt.svc.errs["ListInstances"]; listErr != nil && !errors.Is(err, listErr) {
				t.Errorf("runBackup() = %v, want it to wrap %v", err, listErr)
			}
			if resp.Answer == "Processing Successful" {
				t.Errorf("answer %q after a failure", resp.Answer)
			}
			if !slices.Equal(tt.svc.calls, []string{"ListInstances"}) {
				t.Errorf("calls %q, want only ListInstances", tt.svc.calls)
			}
		})
	}
}

// TestBoolSetting checks the event's value wins, then the environment variable, and false is the default
// (https://github.com/sethkor/connect-backup/issues/78)
func TestBoolSetting(t *testing.T) {
	yes, no := true, false
	tests := []struct {
		name  string
		event *bool
		env   string
		want  bool
	}{
		{"neither set", nil, "", false},
		{"env true", nil, "true", true},
		{"env false", nil, "false", false},
		{"env not a bool", nil, "yes please", false},
		{"event true over env false", &yes, "false", true},
		{"event false over env true", &no, "true", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("BUCKET_OWNER_FULL_CONTROL", tt.env)
			if got := boolSetting("BucketOwnerFullControl", tt.event, "BUCKET_OWNER_FULL_CONTROL"); got != tt.want {
				t.Errorf("boolSetting() = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestHandleNoInstanceLog checks an invocation with no instance ID anywhere says it backs up every instance, and not that it
// uses the environment's
func TestHandleNoInstanceLog(t *testing.T) {
	old := logger
	t.Cleanup(func() { logger = old })
	const every, env = "backing up every instance", "using the environment var CONNECT_INSTANCE_ID"
	for _, id := range []string{"", testInstanceID} {
		clearEnv(t)
		t.Setenv("CONNECT_INSTANCE_ID", id)
		var out bytes.Buffer
		logger = slog.New(slog.NewJSONHandler(&out, nil))
		if _, err := newTestHandler().handle(Request{S3DestURL: "s3://" + testBucket}); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out.String(), every) != (id == "") || strings.Contains(out.String(), env) != (id != "") {
			t.Errorf("with CONNECT_INSTANCE_ID %q, logged:\n%s", id, out.String())
		}
	}
}
