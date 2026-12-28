package connect_backup

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
)

// Fixture IDs: obviously fake, so nothing here looks like a real instance or account.
const (
	testInstanceID        = "00000000-0000-0000-0000-000000000000"
	testFlowID            = "00000000-0000-0000-0000-000000000001"
	testModuleID          = "00000000-0000-0000-0000-000000000002"
	testUserID            = "00000000-0000-0000-0000-000000000003"
	testGroupID           = "00000000-0000-0000-0000-000000000004"
	testHoursID           = "00000000-0000-0000-0000-000000000005"
	testQueueID           = "00000000-0000-0000-0000-000000000006"
	testProfileID         = "00000000-0000-0000-0000-000000000007"
	testPromptID          = "00000000-0000-0000-0000-000000000008"
	testQuickID           = "00000000-0000-0000-0000-000000000009"
	testLevelID           = "00000000-0000-0000-0000-00000000000a"
	testSecProfileID      = "00000000-0000-0000-0000-00000000000b"
	testAgentQueueID      = "00000000-0000-0000-0000-00000000000c"
	testNewProfileID      = "00000000-0000-0000-0000-00000000000d"
	testQueueQuickID      = "00000000-0000-0000-0000-00000000000e"
	testPhoneQuickID      = "00000000-0000-0000-0000-00000000000f"
	testOverrideID        = "00000000-0000-0000-0000-000000000020"
	testOverride2ID       = "00000000-0000-0000-0000-000000000021"
	testChildHoursID      = "00000000-0000-0000-0000-000000000022"
	testPhoneID           = "00000000-0000-0000-0000-000000000010"
	testOtherPhoneID      = "00000000-0000-0000-0000-000000000011"
	testAvailableStatusID = "00000000-0000-0000-0000-000000000012"
	testOfflineStatusID   = "00000000-0000-0000-0000-000000000013"
	testCustomStatusID    = "00000000-0000-0000-0000-000000000014"
	testBucket            = "example-bucket"
	testInstanceArn       = "arn:aws:connect:us-east-1:000000000000:instance/" + testInstanceID
	testPlainContent      = `{"Version":"2019-10-30","Actions":[]}` // names nothing
	testLexV2AliasArn     = "arn:aws:lex:us-east-1:000000000000:bot-alias/EXAMPLEBOT/EXAMPLEALIAS"
)

// testFlowContent is the flow's content, which names other objects of the instance by ARN
var testFlowContent = flowNaming(testInstanceArn, testPhoneArn, func(id string) string { return id })

// flowNaming is flow content naming the fixtures' queue, flow module, prompt and phone number, each ID passed through
// id, in the instance of ARN instance
func flowNaming(instance, phone string, id func(string) string) string {
	return `{"Version":"2019-10-30","Actions":[{"Parameters":{"QueueId":"` + instance + "/queue/" + id(testQueueID) +
		`","FlowModuleId":"` + instance + "/flow-module/" + id(testModuleID) + `","PromptId":"` + instance + "/prompt/" +
		id(testPromptID) + `","CallerId":"` + phone + `"}}]}`
}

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
	// identity is DescribeInstance's IdentityManagementType: CONNECT_MANAGED when not set
	identity types.DirectoryType
	// listBotsErr, when set, is ListBots's answer (a role without connect:ListBots, say)
	listBotsErr error
	// routingProfile, flow and user, when set, are DescribeRoutingProfile's, DescribeContactFlow's and DescribeUser's
	// answers in place of the defaults
	routingProfile *types.RoutingProfile
	flow           *types.ContactFlow
	user           *types.User
	// flowModule, when set, is DescribeContactFlowModule's answer in place of the default
	flowModule *types.ContactFlowModule
	// flowArchived and moduleArchived make the flow and the module archived ones, as Connect treats them: a list leaves
	// them out unless asked for that state, and nothing of them can be changed but to make them active
	flowArchived, moduleArchived bool
	// noFlowAliases leaves the flow and the module without aliases, and aliasLists counts the ListContactFlowAliases
	// calls (fakes_flow_versions_test.go)
	noFlowAliases bool
	aliasLists    int
	// hoursFake, when set, holds the hours of operation, overrides and child hours to answer with (fakes_hours_test.go)
	hoursFake *fakeHours
	// commonFake, when set, holds the Lambda functions, Lex bots and attributes to list (fakes_instance_test.go)
	commonFake *fakeCommon
	// integrationsFake, when set, holds the integration config to list (fakes_instance_integrations_test.go)
	integrationsFake *fakeIntegrations
	// noSecurityProfile makes DescribeSecurityProfile answer without a profile
	noSecurityProfile bool
	// securityProfile, when set, is the security profile and lists to answer with in place of the defaults
	// (fakes_security_profiles_test.go)
	securityProfile *fakeSecurityProfile
	// noQuickConnect, noQueue and noHours make DescribeQuickConnect, DescribeQueue and DescribeHoursOfOperation
	// answer without one
	noQuickConnect bool
	noQueue        bool
	noHours        bool
	// noAgentStatus makes DescribeAgentStatus answer without one, and noAgentStatusName with one that has no name
	noAgentStatus, noAgentStatusName bool
	// noPredefinedAttribute makes DescribePredefinedAttribute answer without one, and predefinedAttributeValues, when
	// set, are the values it gives every attribute (fakes_predefined_attributes_test.go)
	noPredefinedAttribute     bool
	predefinedAttributeValues types.PredefinedAttributeValues
	// noTaskTemplate and noView make GetTaskTemplate and DescribeView answer without one (fakes_task_templates_test.go,
	// fakes_views_test.go)
	noTaskTemplate, noView bool
	// editVocabulary, when set, changes each answer DescribeVocabulary gives (fakes_vocabularies_test.go)
	editVocabulary func(*connect.DescribeVocabularyOutput)
	// noEmailAddresses makes SearchEmailAddresses answer with none, and noEmailAddressInAnswer DescribeEmailAddress
	// answer without one (fakes_email_addresses_test.go)
	noEmailAddresses, noEmailAddressInAnswer bool
	// traffic is how the Global Resiliency calls differ from their defaults (fakes_traffic_distribution_test.go)
	traffic fakeTraffic
	// noNewerTypeInAnswer makes the describe calls of the newer types (newer_types_test.go) answer without an item, and
	// metricMadeBy, when set, is who DescribeMetric says made and last changed every metric (fakes_metrics_test.go)
	noNewerTypeInAnswer bool
	metricMadeBy        types.CreatedByInfo
	// workspaceMedia, when set, is example-workspace's images in place of the defaults, and workspaceSearches counts the
	// SearchWorkspaceAssociations calls (fakes_workspaces_test.go)
	workspaceMedia    []types.MediaItem
	workspaceSearches int
	// noWorkspaceInAssociation has the search give an association without its workspace
	noWorkspaceInAssociation bool
	// described are the items described so far (describedAgain)
	described map[string]bool
	// userProficiencyPages, when set, replaces testUserProficiencyPages as ListUserProficiencies's answer
	userProficiencyPages [][]types.UserProficiency
	// noRule and noEvaluationForm make DescribeRule and DescribeEvaluationForm answer without one, and
	// evaluationFormItems, when set, are the items DescribeEvaluationForm gives every form; describedFormVersions
	// records the version each DescribeEvaluationForm asked for, 0 for none (fakes_rules_test.go,
	// fakes_evaluation_forms_test.go)
	noRule, noEvaluationForm bool
	evaluationFormItems      []types.EvaluationFormItem
	describedFormVersions    []int32
	// noPhoneNumbers makes ListPhoneNumbersV2 answer with none, and noFlowAssociations ListFlowAssociations
	noPhoneNumbers, noFlowAssociations bool
	// groupNumbers is the numbers claimed to each traffic distribution group, by its ARN, and groupNumbersErr the error of
	// listing them; numberTargets records the groups asked for
	groupNumbers    map[string][]types.ListPhoneNumbersSummary
	groupNumbersErr error
	numberTargets   []string
	// noPhoneNumberInAnswer makes DescribePhoneNumber answer without a number
	noPhoneNumberInAnswer bool
	// flowAssociationPages, when set, replaces testFlowAssociationPages as ListFlowAssociations's answer
	flowAssociationPages [][]types.FlowAssociationSummary
	// queue and queueQuickConnectPages, when set, are DescribeQueue's and ListQueueQuickConnects's answers in place of
	// the defaults
	queue                  *types.Queue
	queueQuickConnectPages [][]types.QuickConnectSummary
	// quickConnects, when set, replaces testQuickConnects as the quick connects listed and described
	quickConnects []types.QuickConnect
	// hierarchyGroup, when set, is DescribeUserHierarchyGroup's answer in place of the default
	hierarchyGroup *types.HierarchyGroup
	// errs makes a call fail: the error under the method's name (as "DescribeRoutingProfile") is its answer
	errs map[string]error
	// promptPages and profileQueuePages, when set, replace the one page ListPrompts and ListRoutingProfileQueues
	// answer with
	promptPages       [][]types.PromptSummary
	profileQueuePages [][]types.RoutingProfileQueueConfigSummary
	// promptDescription and promptTags, when set, are the description and tags DescribePrompt gives every prompt, and
	// promptAudioPath the path on testAudioHost GetPromptFile's URL names (fakeAudioServer), in place of the defaults
	promptDescription *string
	promptTags        map[string]string
	promptAudioPath   string
}

// failing returns a fakeConnect whose method fails with err
func failing(method string, err error) *fakeConnect {
	return &fakeConnect{errs: map[string]error{method: err}}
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

// fakeS3 is an in-memory bucket store keyed by bucket and the exact object key, so a test sees the keys as written.
type fakeS3 struct {
	S3API
	objects map[string][]byte
	puts    []*s3.PutObjectInput
	gets    []string // the keys GetObject was asked for, in order
	// checksums holds the ChecksumSHA256 each object was put with, which HeadObject gives back
	checksums map[string]string
	// modified is when each object was put, as ListObjectsV2 gives it, by key: none for one not in it
	modified map[string]time.Time
}

func newFakeS3() *fakeS3 {
	return &fakeS3{objects: map[string][]byte{}, checksums: map[string]string{}}
}

func (f *fakeS3) PutObject(_ context.Context, in *s3.PutObjectInput, _ ...func(*s3.Options)) (*s3.PutObjectOutput, error) {
	body, err := io.ReadAll(in.Body)
	if err != nil {
		return nil, err
	}
	if _, ok := f.objects[aws.ToString(in.Bucket)+"\x00"+aws.ToString(in.Key)]; ok && aws.ToString(in.IfNoneMatch) == "*" {
		return nil, &smithy.GenericAPIError{Code: "PreconditionFailed", Message: "At least one of the pre-conditions you specified did not hold"}
	}
	f.puts = append(f.puts, in)
	f.objects[aws.ToString(in.Bucket)+"\x00"+aws.ToString(in.Key)] = body
	f.checksums[aws.ToString(in.Bucket)+"\x00"+aws.ToString(in.Key)] = aws.ToString(in.ChecksumSHA256)
	return &s3.PutObjectOutput{}, nil
}

// HeadObject gives an object's checksum when asked for it, as S3 does for one put with a checksum
func (f *fakeS3) HeadObject(_ context.Context, in *s3.HeadObjectInput, _ ...func(*s3.Options)) (*s3.HeadObjectOutput, error) {
	k := aws.ToString(in.Bucket) + "\x00" + aws.ToString(in.Key)
	if _, ok := f.objects[k]; !ok {
		return nil, &s3types.NotFound{Message: aws.String("no such key: " + aws.ToString(in.Key))}
	}
	out := &s3.HeadObjectOutput{}
	if in.ChecksumMode == s3types.ChecksumModeEnabled && f.checksums[k] != "" {
		out.ChecksumSHA256 = aws.String(f.checksums[k])
	}
	return out, nil
}

func (f *fakeS3) GetObject(_ context.Context, in *s3.GetObjectInput, _ ...func(*s3.Options)) (*s3.GetObjectOutput, error) {
	f.gets = append(f.gets, aws.ToString(in.Key))
	body, ok := f.objects[aws.ToString(in.Bucket)+"\x00"+aws.ToString(in.Key)]
	if !ok {
		return nil, &s3types.NoSuchKey{Message: aws.String("no such key: " + aws.ToString(in.Key))}
	}
	return &s3.GetObjectOutput{Body: io.NopCloser(bytes.NewReader(body))}, nil
}

// ListObjectsV2 lists the bucket's keys under the prefix, in one page, those with a "/" past it left out (a delimiter
// of "/", the only one restore uses)
func (f *fakeS3) ListObjectsV2(_ context.Context, in *s3.ListObjectsV2Input, _ ...func(*s3.Options)) (*s3.ListObjectsV2Output, error) {
	var out []s3types.Object
	for k := range f.objects {
		bucket, key, _ := strings.Cut(k, "\x00")
		rest, ok := strings.CutPrefix(key, aws.ToString(in.Prefix))
		if bucket != aws.ToString(in.Bucket) || !ok || strings.Contains(rest, "/") {
			continue
		}
		o := s3types.Object{Key: aws.String(key)}
		if at, ok := f.modified[key]; ok {
			o.LastModified = aws.Time(at)
		}
		out = append(out, o)
	}
	return &s3.ListObjectsV2Output{Contents: out}, nil
}

// keys lists the object keys written, in order
func (f *fakeS3) keys() []string {
	var keys []string
	for _, p := range f.puts {
		keys = append(keys, aws.ToString(p.Key))
	}
	return keys
}
