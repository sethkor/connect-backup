package connect_backup

// The fake instance a restore maps into (remap_test.go): it lists the objects it's given and records every change

import (
	"context"
	"fmt"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// The fake target instance: another account and Region than the fixtures' source instance
const (
	targetInstanceID  = "11111111-1111-1111-1111-111111111111"
	targetInstanceArn = "arn:aws:connect:eu-west-1:111111111111:instance/" + targetInstanceID
)

// targetID is the fake target's ID for the object of the same name as the backed-up object id
func targetID(id string) string { return "11111111" + id[8:] }

// fakeTarget is an instance holding objects (by type: ID and name, a group's own name) and nothing else: each change
// is recorded in writes, and each object a create makes gets an ID from made. It embeds the interface, so any other
// call panics.
type fakeTarget struct {
	ConnectAPI
	searchFlowsErr error // the search for archived flows
	objects        map[ConnectElement][]objectRef
	// groupNumbers are the numbers claimed to the instance's one traffic distribution group: it has none without them
	groupNumbers []types.ListPhoneNumbersSummary
	// groupsErr, when set, is ListTrafficDistributionGroups's answer
	groupsErr error
	// parents is each hierarchy group's parent group, by ID
	parents map[string]string
	lambdas []string
	// lexAliases are the ARNs of the Lex V2 bot aliases associated with the instance
	lexAliases []string
	writes     []any
	// identity is DescribeInstance's IdentityManagementType: CONNECT_MANAGED when not set
	identity types.DirectoryType
	n        int
	// flows is each flow's and module's content, versions and aliases, by ID (fakes_flow_versions_test.go)
	flows map[string]*fakeVersions
	// versionErr, when set, is asked for each call that publishes a flow or module or makes a version of one
	versionErr func(call any) error
	// staleReads is how many reads after each publish still give the content before it
	staleReads int
	// promptAudioPath, when set, is the path on testAudioHost every prompt's audio is served from (fakeAudioServer),
	// in place of the golden backup's audio
	promptAudioPath string
	// authProfileErr, when set, is UpdateAuthenticationProfile's answer
	authProfileErr error
	// editVocabulary, when set, changes each answer DescribeVocabulary gives; createVocabularyErr, when set, is
	// CreateVocabulary's answer; defaultVocabularies are the target's defaults; madeVocabularies those it was asked to make
	editVocabulary      func(*types.Vocabulary)
	createVocabularyErr error
	defaultVocabularies []types.DefaultVocabulary
	madeVocabularies    []objectRef
	// aliases is each email address's alias and queueEmail every queue's email addresses, by ID; emailErrs makes an
	// email address call fail, by the method's name (fakes_email_addresses_test.go)
	aliases    map[string]string
	queueEmail []string
	// queueDefault, when set, is every queue's default outbound address, which leaves queueEmail when another replaces it
	queueDefault string
	emailErrs    map[string]error
	// workspace is what the target's workspaces hold, and how its calls fail (fakes_workspaces_restore_test.go)
	workspace fakeTargetWorkspace
	// saved holds the flows that are only saved, by ID: a quick connect naming one is refused, as Connect does
	saved map[string]bool
}

// checkQuickConnectFlow refuses a quick connect naming a flow that's only saved with the error Connect gives (seen
// 2026-12-23, https://github.com/sethkor/connect-backup/issues/175)
func (f *fakeTarget) checkQuickConnectFlow(c *types.QuickConnectConfig) error {
	var flow *string
	switch {
	case c.UserConfig != nil:
		flow = c.UserConfig.ContactFlowId
	case c.QueueConfig != nil:
		flow = c.QueueConfig.ContactFlowId
	case c.FlowConfig != nil:
		flow = c.FlowConfig.ContactFlowId
	}
	if f.saved[aws.ToString(flow)] {
		return &types.ResourceNotFoundException{Message: aws.String("Resource not found")}
	}
	return nil
}

func (f *fakeTarget) made() *string {
	f.n++
	return aws.String(fmt.Sprintf("22222222-2222-2222-2222-%012d", f.n))
}

// names lists the fake's objects of element as summaries
func summaries[T any](f *fakeTarget, element ConnectElement, mk func(id, arn, name *string) T) []T {
	var out []T
	for _, r := range f.objects[element] {
		out = append(out, mk(aws.String(r.id), aws.String(targetInstanceArn+"/x/"+r.id), aws.String(r.own)))
	}
	return out
}

func (f *fakeTarget) DescribeInstance(context.Context, *connect.DescribeInstanceInput, ...func(*connect.Options)) (*connect.DescribeInstanceOutput, error) {
	identity := f.identity
	if identity == "" {
		identity = types.DirectoryTypeConnectManaged
	}
	return &connect.DescribeInstanceOutput{Instance: &types.Instance{Id: aws.String(targetInstanceID), Arn: aws.String(targetInstanceArn),
		IdentityManagementType: identity}}, nil
}

func (f *fakeTarget) ListLambdaFunctions(context.Context, *connect.ListLambdaFunctionsInput, ...func(*connect.Options)) (*connect.ListLambdaFunctionsOutput, error) {
	return &connect.ListLambdaFunctionsOutput{LambdaFunctions: f.lambdas}, nil
}

func (f *fakeTarget) ListBots(context.Context, *connect.ListBotsInput, ...func(*connect.Options)) (*connect.ListBotsOutput, error) {
	out := &connect.ListBotsOutput{}
	for _, a := range f.lexAliases {
		out.LexBots = append(out.LexBots, types.LexBotConfig{LexV2Bot: &types.LexV2Bot{AliasArn: aws.String(a)}})
	}
	return out, nil
}

func (f *fakeTarget) ListHoursOfOperations(context.Context, *connect.ListHoursOfOperationsInput, ...func(*connect.Options)) (*connect.ListHoursOfOperationsOutput, error) {
	return &connect.ListHoursOfOperationsOutput{HoursOfOperationSummaryList: summaries(f, HoursOfOperation, func(id, arn, name *string) types.HoursOfOperationSummary {
		return types.HoursOfOperationSummary{Id: id, Arn: arn, Name: name}
	})}, nil
}

func (f *fakeTarget) ListQueues(_ context.Context, in *connect.ListQueuesInput, _ ...func(*connect.Options)) (*connect.ListQueuesOutput, error) {
	return &connect.ListQueuesOutput{QueueSummaryList: summaries(f, Queues, func(id, arn, name *string) types.QueueSummary {
		return types.QueueSummary{Id: id, Arn: arn, Name: name, QueueType: types.QueueTypeStandard}
	})}, nil
}

func (f *fakeTarget) ListContactFlows(context.Context, *connect.ListContactFlowsInput, ...func(*connect.Options)) (*connect.ListContactFlowsOutput, error) {
	return &connect.ListContactFlowsOutput{ContactFlowSummaryList: summaries(f, Flows, func(id, arn, name *string) types.ContactFlowSummary {
		status := types.ContactFlowStatusPublished
		if f.saved[*id] {
			status = types.ContactFlowStatusSaved
		}
		return types.ContactFlowSummary{Id: id, Arn: arn, Name: name, ContactFlowStatus: status}
	})}, nil
}

func (f *fakeTarget) SearchContactFlows(context.Context, *connect.SearchContactFlowsInput, ...func(*connect.Options)) (*connect.SearchContactFlowsOutput, error) {
	return &connect.SearchContactFlowsOutput{}, f.searchFlowsErr
}

func (f *fakeTarget) UpdateContactFlowMetadata(_ context.Context, in *connect.UpdateContactFlowMetadataInput, _ ...func(*connect.Options)) (*connect.UpdateContactFlowMetadataOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.UpdateContactFlowMetadataOutput{}, nil
}

func (f *fakeTarget) ListContactFlowModules(_ context.Context, in *connect.ListContactFlowModulesInput, _ ...func(*connect.Options)) (*connect.ListContactFlowModulesOutput, error) {
	if in.ContactFlowModuleState == types.ContactFlowModuleStateArchived {
		return &connect.ListContactFlowModulesOutput{}, nil
	}
	return &connect.ListContactFlowModulesOutput{ContactFlowModulesSummaryList: summaries(f, FlowModules, func(id, arn, name *string) types.ContactFlowModuleSummary {
		return types.ContactFlowModuleSummary{Id: id, Arn: arn, Name: name}
	})}, nil
}

func (f *fakeTarget) ListRoutingProfiles(context.Context, *connect.ListRoutingProfilesInput, ...func(*connect.Options)) (*connect.ListRoutingProfilesOutput, error) {
	return &connect.ListRoutingProfilesOutput{RoutingProfileSummaryList: summaries(f, RoutingProfiles, func(id, arn, name *string) types.RoutingProfileSummary {
		return types.RoutingProfileSummary{Id: id, Arn: arn, Name: name}
	})}, nil
}

func (f *fakeTarget) ListSecurityProfiles(context.Context, *connect.ListSecurityProfilesInput, ...func(*connect.Options)) (*connect.ListSecurityProfilesOutput, error) {
	return &connect.ListSecurityProfilesOutput{SecurityProfileSummaryList: summaries(f, SecurityProfiles, func(id, arn, name *string) types.SecurityProfileSummary {
		return types.SecurityProfileSummary{Id: id, Arn: arn, Name: name}
	})}, nil
}

func (f *fakeTarget) ListPrompts(context.Context, *connect.ListPromptsInput, ...func(*connect.Options)) (*connect.ListPromptsOutput, error) {
	return &connect.ListPromptsOutput{PromptSummaryList: summaries(f, Prompts, func(id, arn, name *string) types.PromptSummary {
		return types.PromptSummary{Id: id, Arn: arn, Name: name}
	})}, nil
}

func (f *fakeTarget) ListQuickConnects(context.Context, *connect.ListQuickConnectsInput, ...func(*connect.Options)) (*connect.ListQuickConnectsOutput, error) {
	return &connect.ListQuickConnectsOutput{QuickConnectSummaryList: summaries(f, QuickConnects, func(id, arn, name *string) types.QuickConnectSummary {
		return types.QuickConnectSummary{Id: id, Arn: arn, Name: name}
	})}, nil
}

func (f *fakeTarget) ListUsers(context.Context, *connect.ListUsersInput, ...func(*connect.Options)) (*connect.ListUsersOutput, error) {
	return &connect.ListUsersOutput{UserSummaryList: summaries(f, Users, func(id, arn, name *string) types.UserSummary {
		return types.UserSummary{Id: id, Arn: arn, Username: name}
	})}, nil
}

func (f *fakeTarget) ListAgentStatuses(context.Context, *connect.ListAgentStatusesInput, ...func(*connect.Options)) (*connect.ListAgentStatusesOutput, error) {
	return &connect.ListAgentStatusesOutput{AgentStatusSummaryList: summaries(f, AgentStatuses, func(id, arn, name *string) types.AgentStatusSummary {
		return types.AgentStatusSummary{Id: id, Arn: arn, Name: name}
	})}, nil
}

func (f *fakeTarget) ListTrafficDistributionGroups(context.Context, *connect.ListTrafficDistributionGroupsInput, ...func(*connect.Options)) (*connect.ListTrafficDistributionGroupsOutput, error) {
	if f.groupsErr != nil {
		return nil, f.groupsErr
	}
	var groups []types.TrafficDistributionGroupSummary
	if f.groupNumbers != nil {
		groups = append(groups, types.TrafficDistributionGroupSummary{Id: aws.String(testTDGID), Arn: aws.String(testTDGArnPrefix + testTDGID)})
	}
	return &connect.ListTrafficDistributionGroupsOutput{TrafficDistributionGroupSummaryList: groups}, nil
}

func (f *fakeTarget) ListPhoneNumbersV2(_ context.Context, in *connect.ListPhoneNumbersV2Input, _ ...func(*connect.Options)) (*connect.ListPhoneNumbersV2Output, error) {
	if in.TargetArn != nil {
		return &connect.ListPhoneNumbersV2Output{ListPhoneNumbersSummaryList: f.groupNumbers}, nil
	}
	var out []types.ListPhoneNumbersSummary
	for _, r := range f.objects[PhoneNumbers] {
		out = append(out, types.ListPhoneNumbersSummary{PhoneNumberId: aws.String(r.id), PhoneNumber: aws.String(r.own),
			PhoneNumberArn: aws.String("arn:aws:connect:eu-west-1:111111111111:phone-number/" + r.id)})
	}
	return &connect.ListPhoneNumbersV2Output{ListPhoneNumbersSummaryList: out}, nil
}

func (f *fakeTarget) ListUserHierarchyGroups(context.Context, *connect.ListUserHierarchyGroupsInput, ...func(*connect.Options)) (*connect.ListUserHierarchyGroupsOutput, error) {
	return &connect.ListUserHierarchyGroupsOutput{UserHierarchyGroupSummaryList: summaries(f, UserHierarchyGroups, func(id, arn, name *string) types.HierarchyGroupSummary {
		return types.HierarchyGroupSummary{Id: id, Arn: arn, Name: name}
	})}, nil
}

// DescribeUserHierarchyGroup answers with the group's path, built from parents
func (f *fakeTarget) DescribeUserHierarchyGroup(_ context.Context, in *connect.DescribeUserHierarchyGroupInput, _ ...func(*connect.Options)) (*connect.DescribeUserHierarchyGroupOutput, error) {
	names := map[string]string{}
	for _, r := range f.objects[UserHierarchyGroups] {
		names[r.id] = r.own
	}
	id := aws.ToString(in.HierarchyGroupId)
	var chain []*types.HierarchyGroupSummary
	for g := id; g != ""; g = f.parents[g] {
		chain = append([]*types.HierarchyGroupSummary{{Id: aws.String(g), Name: aws.String(names[g])}}, chain...)
	}
	path := &types.HierarchyPath{}
	for i, s := range chain {
		*[]**types.HierarchyGroupSummary{&path.LevelOne, &path.LevelTwo, &path.LevelThree, &path.LevelFour, &path.LevelFive}[i] = s
	}
	return &connect.DescribeUserHierarchyGroupOutput{HierarchyGroup: &types.HierarchyGroup{
		Id: aws.String(id), Name: aws.String(names[id]), HierarchyPath: path,
	}}, nil
}

// The reads a restore makes of the object it restores: each has nothing yet

func (f *fakeTarget) ListQueueQuickConnects(context.Context, *connect.ListQueueQuickConnectsInput, ...func(*connect.Options)) (*connect.ListQueueQuickConnectsOutput, error) {
	return &connect.ListQueueQuickConnectsOutput{}, nil
}

func (f *fakeTarget) ListRoutingProfileQueues(context.Context, *connect.ListRoutingProfileQueuesInput, ...func(*connect.Options)) (*connect.ListRoutingProfileQueuesOutput, error) {
	return &connect.ListRoutingProfileQueuesOutput{}, nil
}

func (f *fakeTarget) ListHoursOfOperationOverrides(context.Context, *connect.ListHoursOfOperationOverridesInput, ...func(*connect.Options)) (*connect.ListHoursOfOperationOverridesOutput, error) {
	return &connect.ListHoursOfOperationOverridesOutput{}, nil
}

func (f *fakeTarget) ListChildHoursOfOperations(context.Context, *connect.ListChildHoursOfOperationsInput, ...func(*connect.Options)) (*connect.ListChildHoursOfOperationsOutput, error) {
	return &connect.ListChildHoursOfOperationsOutput{}, nil
}

func (f *fakeTarget) DescribeHoursOfOperation(_ context.Context, in *connect.DescribeHoursOfOperationInput, _ ...func(*connect.Options)) (*connect.DescribeHoursOfOperationOutput, error) {
	return &connect.DescribeHoursOfOperationOutput{HoursOfOperation: &types.HoursOfOperation{HoursOfOperationId: in.HoursOfOperationId}}, nil
}

// DescribePrompt describes the target's prompt of the ID asked for, with a description of the target's own
func (f *fakeTarget) DescribePrompt(_ context.Context, in *connect.DescribePromptInput, _ ...func(*connect.Options)) (*connect.DescribePromptOutput, error) {
	for _, r := range f.objects[Prompts] {
		if r.id == aws.ToString(in.PromptId) {
			return &connect.DescribePromptOutput{Prompt: &types.Prompt{PromptId: in.PromptId, Name: aws.String(r.own),
				Description: aws.String("the target's prompt description")}}, nil
		}
	}
	return nil, &types.ResourceNotFoundException{Message: aws.String("fake: no such prompt")}
}

// GetPromptFile gives every prompt the golden backup's audio, so a restore from it leaves the audio alone, unless
// promptAudioPath names other audio
func (f *fakeTarget) GetPromptFile(context.Context, *connect.GetPromptFileInput, ...func(*connect.Options)) (*connect.GetPromptFileOutput, error) {
	audio := testGoldenAudioPath
	if f.promptAudioPath != "" {
		audio = f.promptAudioPath
	}
	return &connect.GetPromptFileOutput{PromptPresignedUrl: aws.String("https://" + testAudioHost + audio +
		"?X-Amz-Signature=" + testSignature)}, nil
}

func (f *fakeTarget) CreatePrompt(_ context.Context, in *connect.CreatePromptInput, _ ...func(*connect.Options)) (*connect.CreatePromptOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.CreatePromptOutput{PromptId: f.made()}, nil
}

func (f *fakeTarget) UpdatePrompt(_ context.Context, in *connect.UpdatePromptInput, _ ...func(*connect.Options)) (*connect.UpdatePromptOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.UpdatePromptOutput{}, nil
}

// writeNames is the name of each recorded change's call, from its input's type
func (f *fakeTarget) writeNames() []string {
	var out []string
	for _, w := range f.writes {
		out = append(out, strings.TrimSuffix(strings.TrimPrefix(fmt.Sprintf("%T", w), "*connect."), "Input"))
	}
	return out
}

func (f *fakeTarget) UpdateContactFlowName(_ context.Context, in *connect.UpdateContactFlowNameInput, _ ...func(*connect.Options)) (*connect.UpdateContactFlowNameOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.UpdateContactFlowNameOutput{}, nil
}

func (f *fakeTarget) UpdateContactFlowContent(_ context.Context, in *connect.UpdateContactFlowContentInput, _ ...func(*connect.Options)) (*connect.UpdateContactFlowContentOutput, error) {
	f.writes = append(f.writes, in)
	delete(f.saved, aws.ToString(in.ContactFlowId))
	return &connect.UpdateContactFlowContentOutput{}, f.publish(in, in.ContactFlowId, versionContent{content: in.Content})
}

func (f *fakeTarget) CreateContactFlow(_ context.Context, in *connect.CreateContactFlowInput, _ ...func(*connect.Options)) (*connect.CreateContactFlowOutput, error) {
	f.writes = append(f.writes, in)
	id := f.made()
	if in.Status == types.ContactFlowStatusSaved {
		if f.saved == nil {
			f.saved = map[string]bool{}
		}
		f.saved[*id] = true
	}
	return &connect.CreateContactFlowOutput{ContactFlowId: id}, f.publish(in, id, versionContent{content: in.Content})
}

func (f *fakeTarget) UpdateContactFlowModuleContent(_ context.Context, in *connect.UpdateContactFlowModuleContentInput, _ ...func(*connect.Options)) (*connect.UpdateContactFlowModuleContentOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.UpdateContactFlowModuleContentOutput{}, f.publish(in, in.ContactFlowModuleId,
		versionContent{content: in.Content, settings: in.Settings})
}

func (f *fakeTarget) UpdateContactFlowModuleMetadata(_ context.Context, in *connect.UpdateContactFlowModuleMetadataInput, _ ...func(*connect.Options)) (*connect.UpdateContactFlowModuleMetadataOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.UpdateContactFlowModuleMetadataOutput{}, nil
}

func (f *fakeTarget) CreateContactFlowModule(_ context.Context, in *connect.CreateContactFlowModuleInput, _ ...func(*connect.Options)) (*connect.CreateContactFlowModuleOutput, error) {
	f.writes = append(f.writes, in)
	id := f.made()
	return &connect.CreateContactFlowModuleOutput{Id: id}, f.publish(in, id,
		versionContent{content: in.Content, settings: in.Settings})
}

func (f *fakeTarget) CreateUser(_ context.Context, in *connect.CreateUserInput, _ ...func(*connect.Options)) (*connect.CreateUserOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.CreateUserOutput{UserId: f.made()}, nil
}

func (f *fakeTarget) UpdateUserIdentityInfo(_ context.Context, in *connect.UpdateUserIdentityInfoInput, _ ...func(*connect.Options)) (*connect.UpdateUserIdentityInfoOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.UpdateUserIdentityInfoOutput{}, nil
}

func (f *fakeTarget) UpdateUserSecurityProfiles(_ context.Context, in *connect.UpdateUserSecurityProfilesInput, _ ...func(*connect.Options)) (*connect.UpdateUserSecurityProfilesOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.UpdateUserSecurityProfilesOutput{}, nil
}

func (f *fakeTarget) UpdateUserPhoneConfig(_ context.Context, in *connect.UpdateUserPhoneConfigInput, _ ...func(*connect.Options)) (*connect.UpdateUserPhoneConfigOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.UpdateUserPhoneConfigOutput{}, nil
}

func (f *fakeTarget) UpdateUserRoutingProfile(_ context.Context, in *connect.UpdateUserRoutingProfileInput, _ ...func(*connect.Options)) (*connect.UpdateUserRoutingProfileOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.UpdateUserRoutingProfileOutput{}, nil
}

func (f *fakeTarget) UpdateUserHierarchy(_ context.Context, in *connect.UpdateUserHierarchyInput, _ ...func(*connect.Options)) (*connect.UpdateUserHierarchyOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.UpdateUserHierarchyOutput{}, nil
}

func (f *fakeTarget) UpdateUserHierarchyStructure(_ context.Context, in *connect.UpdateUserHierarchyStructureInput, _ ...func(*connect.Options)) (*connect.UpdateUserHierarchyStructureOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.UpdateUserHierarchyStructureOutput{}, nil
}

func (f *fakeTarget) UpdateUserHierarchyGroupName(_ context.Context, in *connect.UpdateUserHierarchyGroupNameInput, _ ...func(*connect.Options)) (*connect.UpdateUserHierarchyGroupNameOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.UpdateUserHierarchyGroupNameOutput{}, nil
}

func (f *fakeTarget) CreateUserHierarchyGroup(_ context.Context, in *connect.CreateUserHierarchyGroupInput, _ ...func(*connect.Options)) (*connect.CreateUserHierarchyGroupOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.CreateUserHierarchyGroupOutput{HierarchyGroupId: f.made()}, nil
}

func (f *fakeTarget) CreateRoutingProfile(_ context.Context, in *connect.CreateRoutingProfileInput, _ ...func(*connect.Options)) (*connect.CreateRoutingProfileOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.CreateRoutingProfileOutput{RoutingProfileId: f.made()}, nil
}

func (f *fakeTarget) UpdateRoutingProfileName(_ context.Context, in *connect.UpdateRoutingProfileNameInput, _ ...func(*connect.Options)) (*connect.UpdateRoutingProfileNameOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.UpdateRoutingProfileNameOutput{}, nil
}

func (f *fakeTarget) UpdateRoutingProfileConcurrency(_ context.Context, in *connect.UpdateRoutingProfileConcurrencyInput, _ ...func(*connect.Options)) (*connect.UpdateRoutingProfileConcurrencyOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.UpdateRoutingProfileConcurrencyOutput{}, nil
}

func (f *fakeTarget) UpdateRoutingProfileDefaultOutboundQueue(_ context.Context, in *connect.UpdateRoutingProfileDefaultOutboundQueueInput, _ ...func(*connect.Options)) (*connect.UpdateRoutingProfileDefaultOutboundQueueOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.UpdateRoutingProfileDefaultOutboundQueueOutput{}, nil
}

func (f *fakeTarget) AssociateRoutingProfileQueues(_ context.Context, in *connect.AssociateRoutingProfileQueuesInput, _ ...func(*connect.Options)) (*connect.AssociateRoutingProfileQueuesOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.AssociateRoutingProfileQueuesOutput{}, nil
}

func (f *fakeTarget) UpdateRoutingProfileQueues(_ context.Context, in *connect.UpdateRoutingProfileQueuesInput, _ ...func(*connect.Options)) (*connect.UpdateRoutingProfileQueuesOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.UpdateRoutingProfileQueuesOutput{}, nil
}

func (f *fakeTarget) CreateQueue(_ context.Context, in *connect.CreateQueueInput, _ ...func(*connect.Options)) (*connect.CreateQueueOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.CreateQueueOutput{QueueId: f.made()}, nil
}

func (f *fakeTarget) UpdateQueueName(_ context.Context, in *connect.UpdateQueueNameInput, _ ...func(*connect.Options)) (*connect.UpdateQueueNameOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.UpdateQueueNameOutput{}, nil
}

func (f *fakeTarget) UpdateQueueHoursOfOperation(_ context.Context, in *connect.UpdateQueueHoursOfOperationInput, _ ...func(*connect.Options)) (*connect.UpdateQueueHoursOfOperationOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.UpdateQueueHoursOfOperationOutput{}, nil
}

func (f *fakeTarget) UpdateQueueMaxContacts(_ context.Context, in *connect.UpdateQueueMaxContactsInput, _ ...func(*connect.Options)) (*connect.UpdateQueueMaxContactsOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.UpdateQueueMaxContactsOutput{}, nil
}

func (f *fakeTarget) UpdateQueueOutboundCallerConfig(_ context.Context, in *connect.UpdateQueueOutboundCallerConfigInput, _ ...func(*connect.Options)) (*connect.UpdateQueueOutboundCallerConfigOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.UpdateQueueOutboundCallerConfigOutput{}, nil
}

func (f *fakeTarget) UpdateQueueStatus(_ context.Context, in *connect.UpdateQueueStatusInput, _ ...func(*connect.Options)) (*connect.UpdateQueueStatusOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.UpdateQueueStatusOutput{}, nil
}

func (f *fakeTarget) AssociateQueueQuickConnects(_ context.Context, in *connect.AssociateQueueQuickConnectsInput, _ ...func(*connect.Options)) (*connect.AssociateQueueQuickConnectsOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.AssociateQueueQuickConnectsOutput{}, nil
}

func (f *fakeTarget) DisassociateQueueQuickConnects(_ context.Context, in *connect.DisassociateQueueQuickConnectsInput, _ ...func(*connect.Options)) (*connect.DisassociateQueueQuickConnectsOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.DisassociateQueueQuickConnectsOutput{}, nil
}

func (f *fakeTarget) UpdatePhoneNumberMetadata(_ context.Context, in *connect.UpdatePhoneNumberMetadataInput, _ ...func(*connect.Options)) (*connect.UpdatePhoneNumberMetadataOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.UpdatePhoneNumberMetadataOutput{}, nil
}

func (f *fakeTarget) AssociatePhoneNumberContactFlow(_ context.Context, in *connect.AssociatePhoneNumberContactFlowInput, _ ...func(*connect.Options)) (*connect.AssociatePhoneNumberContactFlowOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.AssociatePhoneNumberContactFlowOutput{}, nil
}

func (f *fakeTarget) CreateQuickConnect(_ context.Context, in *connect.CreateQuickConnectInput, _ ...func(*connect.Options)) (*connect.CreateQuickConnectOutput, error) {
	if err := f.checkQuickConnectFlow(in.QuickConnectConfig); err != nil {
		return nil, err
	}
	f.writes = append(f.writes, in)
	return &connect.CreateQuickConnectOutput{QuickConnectId: f.made()}, nil
}

func (f *fakeTarget) UpdateQuickConnectName(_ context.Context, in *connect.UpdateQuickConnectNameInput, _ ...func(*connect.Options)) (*connect.UpdateQuickConnectNameOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.UpdateQuickConnectNameOutput{}, nil
}

func (f *fakeTarget) UpdateQuickConnectConfig(_ context.Context, in *connect.UpdateQuickConnectConfigInput, _ ...func(*connect.Options)) (*connect.UpdateQuickConnectConfigOutput, error) {
	if err := f.checkQuickConnectFlow(in.QuickConnectConfig); err != nil {
		return nil, err
	}
	f.writes = append(f.writes, in)
	return &connect.UpdateQuickConnectConfigOutput{}, nil
}

func (f *fakeTarget) CreateHoursOfOperation(_ context.Context, in *connect.CreateHoursOfOperationInput, _ ...func(*connect.Options)) (*connect.CreateHoursOfOperationOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.CreateHoursOfOperationOutput{HoursOfOperationId: f.made()}, nil
}

func (f *fakeTarget) UpdateHoursOfOperation(_ context.Context, in *connect.UpdateHoursOfOperationInput, _ ...func(*connect.Options)) (*connect.UpdateHoursOfOperationOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.UpdateHoursOfOperationOutput{}, nil
}

func (f *fakeTarget) CreateHoursOfOperationOverride(_ context.Context, in *connect.CreateHoursOfOperationOverrideInput, _ ...func(*connect.Options)) (*connect.CreateHoursOfOperationOverrideOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.CreateHoursOfOperationOverrideOutput{HoursOfOperationOverrideId: f.made()}, nil
}

func (f *fakeTarget) UpdateHoursOfOperationOverride(_ context.Context, in *connect.UpdateHoursOfOperationOverrideInput, _ ...func(*connect.Options)) (*connect.UpdateHoursOfOperationOverrideOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.UpdateHoursOfOperationOverrideOutput{}, nil
}

func (f *fakeTarget) DeleteHoursOfOperationOverride(_ context.Context, in *connect.DeleteHoursOfOperationOverrideInput, _ ...func(*connect.Options)) (*connect.DeleteHoursOfOperationOverrideOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.DeleteHoursOfOperationOverrideOutput{}, nil
}

func (f *fakeTarget) AssociateHoursOfOperations(_ context.Context, in *connect.AssociateHoursOfOperationsInput, _ ...func(*connect.Options)) (*connect.AssociateHoursOfOperationsOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.AssociateHoursOfOperationsOutput{}, nil
}

func (f *fakeTarget) DisassociateHoursOfOperations(_ context.Context, in *connect.DisassociateHoursOfOperationsInput, _ ...func(*connect.Options)) (*connect.DisassociateHoursOfOperationsOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.DisassociateHoursOfOperationsOutput{}, nil
}

func (f *fakeTarget) TagResource(_ context.Context, in *connect.TagResourceInput, _ ...func(*connect.Options)) (*connect.TagResourceOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.TagResourceOutput{}, f.emailErrs["TagResource"]
}

// DescribeSecurityProfile describes the profile id as one that allows nothing, as do the four lists below: restoring
// a backed-up profile over it sends what the backup holds
func (f *fakeTarget) DescribeSecurityProfile(_ context.Context, in *connect.DescribeSecurityProfileInput, _ ...func(*connect.Options)) (*connect.DescribeSecurityProfileOutput, error) {
	name := ""
	for _, r := range f.objects[SecurityProfiles] {
		if r.id == aws.ToString(in.SecurityProfileId) {
			name = r.name
		}
	}
	return &connect.DescribeSecurityProfileOutput{SecurityProfile: &types.SecurityProfile{
		Id: in.SecurityProfileId, SecurityProfileName: aws.String(name),
	}}, nil
}

func (f *fakeTarget) ListSecurityProfilePermissions(context.Context, *connect.ListSecurityProfilePermissionsInput, ...func(*connect.Options)) (*connect.ListSecurityProfilePermissionsOutput, error) {
	return &connect.ListSecurityProfilePermissionsOutput{}, nil
}

func (f *fakeTarget) ListSecurityProfileApplications(context.Context, *connect.ListSecurityProfileApplicationsInput, ...func(*connect.Options)) (*connect.ListSecurityProfileApplicationsOutput, error) {
	return &connect.ListSecurityProfileApplicationsOutput{}, nil
}

func (f *fakeTarget) ListSecurityProfileFlowModules(context.Context, *connect.ListSecurityProfileFlowModulesInput, ...func(*connect.Options)) (*connect.ListSecurityProfileFlowModulesOutput, error) {
	return &connect.ListSecurityProfileFlowModulesOutput{}, nil
}

func (f *fakeTarget) ListSecurityProfileAIAgents(context.Context, *connect.ListSecurityProfileAIAgentsInput, ...func(*connect.Options)) (*connect.ListSecurityProfileAIAgentsOutput, error) {
	return &connect.ListSecurityProfileAIAgentsOutput{}, nil
}

func (f *fakeTarget) CreateSecurityProfile(_ context.Context, in *connect.CreateSecurityProfileInput, _ ...func(*connect.Options)) (*connect.CreateSecurityProfileOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.CreateSecurityProfileOutput{SecurityProfileId: f.made()}, nil
}

func (f *fakeTarget) UpdateSecurityProfile(_ context.Context, in *connect.UpdateSecurityProfileInput, _ ...func(*connect.Options)) (*connect.UpdateSecurityProfileOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.UpdateSecurityProfileOutput{}, nil
}

func (f *fakeTarget) CreateAgentStatus(_ context.Context, in *connect.CreateAgentStatusInput, _ ...func(*connect.Options)) (*connect.CreateAgentStatusOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.CreateAgentStatusOutput{AgentStatusId: f.made()}, nil
}

func (f *fakeTarget) UpdateAgentStatus(_ context.Context, in *connect.UpdateAgentStatusInput, _ ...func(*connect.Options)) (*connect.UpdateAgentStatusOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.UpdateAgentStatusOutput{}, nil
}

// A predefined attribute is named, with no ID: the target lists its own by name
func (f *fakeTarget) ListPredefinedAttributes(context.Context, *connect.ListPredefinedAttributesInput, ...func(*connect.Options)) (*connect.ListPredefinedAttributesOutput, error) {
	var out []types.PredefinedAttributeSummary
	for _, r := range f.objects[PredefinedAttributes] {
		out = append(out, types.PredefinedAttributeSummary{Name: aws.String(r.own)})
	}
	return &connect.ListPredefinedAttributesOutput{PredefinedAttributeSummaryList: out}, nil
}

// CreatePredefinedAttribute takes a number from made, as every create does, though the attribute has no ID: the
// tests number what the target makes in order
func (f *fakeTarget) CreatePredefinedAttribute(_ context.Context, in *connect.CreatePredefinedAttributeInput, _ ...func(*connect.Options)) (*connect.CreatePredefinedAttributeOutput, error) {
	f.writes = append(f.writes, in)
	f.made()
	return &connect.CreatePredefinedAttributeOutput{}, nil
}

func (f *fakeTarget) UpdatePredefinedAttribute(_ context.Context, in *connect.UpdatePredefinedAttributeInput, _ ...func(*connect.Options)) (*connect.UpdatePredefinedAttributeOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.UpdatePredefinedAttributeOutput{}, nil
}

// The target's users have no proficiencies, and its routing profiles no manual assignment queues
func (f *fakeTarget) ListUserProficiencies(context.Context, *connect.ListUserProficienciesInput, ...func(*connect.Options)) (*connect.ListUserProficienciesOutput, error) {
	return &connect.ListUserProficienciesOutput{}, nil
}

func (f *fakeTarget) ListRoutingProfileManualAssignmentQueues(context.Context, *connect.ListRoutingProfileManualAssignmentQueuesInput, ...func(*connect.Options)) (*connect.ListRoutingProfileManualAssignmentQueuesOutput, error) {
	return &connect.ListRoutingProfileManualAssignmentQueuesOutput{}, nil
}

func (f *fakeTarget) AssociateUserProficiencies(_ context.Context, in *connect.AssociateUserProficienciesInput, _ ...func(*connect.Options)) (*connect.AssociateUserProficienciesOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.AssociateUserProficienciesOutput{}, nil
}

func (f *fakeTarget) UpdateUserProficiencies(_ context.Context, in *connect.UpdateUserProficienciesInput, _ ...func(*connect.Options)) (*connect.UpdateUserProficienciesOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.UpdateUserProficienciesOutput{}, nil
}

func (f *fakeTarget) UpdateRoutingProfileAgentAvailabilityTimer(_ context.Context, in *connect.UpdateRoutingProfileAgentAvailabilityTimerInput, _ ...func(*connect.Options)) (*connect.UpdateRoutingProfileAgentAvailabilityTimerOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.UpdateRoutingProfileAgentAvailabilityTimerOutput{}, nil
}

// The target's integration config: the golden backup's origins, keys, integration association (its own ID) and
// attached files configurations, so restoring them changes nothing, and its own default authentication profile
// (another ID than the backup's, so it's matched by name, and other settings, so it's updated); every change is
// recorded in writes

// targetAuthProfileID is the target's default authentication profile's ID
const targetAuthProfileID = "11111111-0000-0000-0000-000000000036"

func (f *fakeTarget) ListInstanceStorageConfigs(context.Context, *connect.ListInstanceStorageConfigsInput, ...func(*connect.Options)) (*connect.ListInstanceStorageConfigsOutput, error) {
	return &connect.ListInstanceStorageConfigsOutput{}, nil
}

func (f *fakeTarget) ListApprovedOrigins(context.Context, *connect.ListApprovedOriginsInput, ...func(*connect.Options)) (*connect.ListApprovedOriginsOutput, error) {
	return &connect.ListApprovedOriginsOutput{Origins: []string{testApprovedOrigin}}, nil
}

func (f *fakeTarget) ListSecurityKeys(context.Context, *connect.ListSecurityKeysInput, ...func(*connect.Options)) (*connect.ListSecurityKeysOutput, error) {
	return &connect.ListSecurityKeysOutput{SecurityKeys: []types.SecurityKey{
		{AssociationId: aws.String(targetID(testSecurityKeyID)), Key: aws.String(testSecurityKeyPEM)},
	}}, nil
}

func (f *fakeTarget) ListIntegrationAssociations(context.Context, *connect.ListIntegrationAssociationsInput, ...func(*connect.Options)) (*connect.ListIntegrationAssociationsOutput, error) {
	a := testIntegrationAssociations()[0]
	a.IntegrationAssociationId = aws.String(targetID(testIntegrationID))
	a.IntegrationAssociationArn, a.InstanceId = nil, aws.String(targetInstanceID)
	return &connect.ListIntegrationAssociationsOutput{IntegrationAssociationSummaryList: []types.IntegrationAssociationSummary{a}}, nil
}

func (f *fakeTarget) ListUseCases(context.Context, *connect.ListUseCasesInput, ...func(*connect.Options)) (*connect.ListUseCasesOutput, error) {
	return &connect.ListUseCasesOutput{UseCaseSummaryList: []types.UseCase{
		{UseCaseId: aws.String(targetID(testUseCaseID)), UseCaseType: types.UseCaseTypeRulesEvaluation},
	}}, nil
}

func (f *fakeTarget) ListAuthenticationProfiles(context.Context, *connect.ListAuthenticationProfilesInput, ...func(*connect.Options)) (*connect.ListAuthenticationProfilesOutput, error) {
	return &connect.ListAuthenticationProfilesOutput{AuthenticationProfileSummaryList: []types.AuthenticationProfileSummary{
		{Id: aws.String(targetAuthProfileID), Name: aws.String("Default"), IsDefault: true},
	}}, nil
}

func (f *fakeTarget) DescribeAuthenticationProfile(context.Context, *connect.DescribeAuthenticationProfileInput, ...func(*connect.Options)) (*connect.DescribeAuthenticationProfileOutput, error) {
	return &connect.DescribeAuthenticationProfileOutput{AuthenticationProfile: &types.AuthenticationProfile{
		Id: aws.String(targetAuthProfileID), Name: aws.String("Default"), IsDefault: true,
	}}, nil
}

func (f *fakeTarget) ListAttachedFilesConfigurations(context.Context, *connect.ListAttachedFilesConfigurationsInput, ...func(*connect.Options)) (*connect.ListAttachedFilesConfigurationsOutput, error) {
	return &connect.ListAttachedFilesConfigurationsOutput{AttachedFilesConfigurations: testAttachedFilesConfigs()}, nil
}

func (f *fakeTarget) AssociateApprovedOrigin(_ context.Context, in *connect.AssociateApprovedOriginInput, _ ...func(*connect.Options)) (*connect.AssociateApprovedOriginOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.AssociateApprovedOriginOutput{}, nil
}

func (f *fakeTarget) AssociateSecurityKey(_ context.Context, in *connect.AssociateSecurityKeyInput, _ ...func(*connect.Options)) (*connect.AssociateSecurityKeyOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.AssociateSecurityKeyOutput{}, nil
}

func (f *fakeTarget) CreateIntegrationAssociation(_ context.Context, in *connect.CreateIntegrationAssociationInput, _ ...func(*connect.Options)) (*connect.CreateIntegrationAssociationOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.CreateIntegrationAssociationOutput{IntegrationAssociationId: f.made()}, nil
}

func (f *fakeTarget) CreateUseCase(_ context.Context, in *connect.CreateUseCaseInput, _ ...func(*connect.Options)) (*connect.CreateUseCaseOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.CreateUseCaseOutput{}, nil
}

func (f *fakeTarget) UpdateAuthenticationProfile(_ context.Context, in *connect.UpdateAuthenticationProfileInput, _ ...func(*connect.Options)) (*connect.UpdateAuthenticationProfileOutput, error) {
	if f.authProfileErr != nil {
		return nil, f.authProfileErr
	}
	f.writes = append(f.writes, in)
	return &connect.UpdateAuthenticationProfileOutput{}, nil
}

func (f *fakeTarget) UpdateAttachedFilesConfiguration(_ context.Context, in *connect.UpdateAttachedFilesConfigurationInput, _ ...func(*connect.Options)) (*connect.UpdateAttachedFilesConfigurationOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.UpdateAttachedFilesConfigurationOutput{}, nil
}

func (f *fakeTarget) ListTaskTemplates(context.Context, *connect.ListTaskTemplatesInput, ...func(*connect.Options)) (*connect.ListTaskTemplatesOutput, error) {
	return &connect.ListTaskTemplatesOutput{TaskTemplates: summaries(f, TaskTemplates, func(id, arn, name *string) types.TaskTemplateMetadata {
		return types.TaskTemplateMetadata{Id: id, Arn: arn, Name: name}
	})}, nil
}

func (f *fakeTarget) CreateTaskTemplate(_ context.Context, in *connect.CreateTaskTemplateInput, _ ...func(*connect.Options)) (*connect.CreateTaskTemplateOutput, error) {
	f.writes = append(f.writes, in)
	id := f.made()
	return &connect.CreateTaskTemplateOutput{Id: id, Arn: aws.String(targetInstanceArn + "/task-template/" + *id)}, nil
}

func (f *fakeTarget) UpdateTaskTemplate(_ context.Context, in *connect.UpdateTaskTemplateInput, _ ...func(*connect.Options)) (*connect.UpdateTaskTemplateOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.UpdateTaskTemplateOutput{}, nil
}

// The target's views are customer-managed: restore asks for no others
func (f *fakeTarget) ListViews(_ context.Context, in *connect.ListViewsInput, _ ...func(*connect.Options)) (*connect.ListViewsOutput, error) {
	if in.Type != types.ViewTypeCustomerManaged {
		return nil, fmt.Errorf("fake: ListViews asked for type %q, want CUSTOMER_MANAGED", in.Type)
	}
	return &connect.ListViewsOutput{ViewsSummaryList: summaries(f, Views, func(id, arn, name *string) types.ViewSummary {
		return types.ViewSummary{Id: id, Arn: arn, Name: name, Type: types.ViewTypeCustomerManaged}
	})}, nil
}

func (f *fakeTarget) CreateView(_ context.Context, in *connect.CreateViewInput, _ ...func(*connect.Options)) (*connect.CreateViewOutput, error) {
	f.writes = append(f.writes, in)
	id := f.made()
	return &connect.CreateViewOutput{View: &types.View{Id: id, Arn: aws.String(targetInstanceArn + "/view/" + *id),
		Name: in.Name}}, nil
}

func (f *fakeTarget) UpdateViewContent(_ context.Context, in *connect.UpdateViewContentInput, _ ...func(*connect.Options)) (*connect.UpdateViewContentOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.UpdateViewContentOutput{}, nil
}

func (f *fakeTarget) UpdateViewMetadata(_ context.Context, in *connect.UpdateViewMetadataInput, _ ...func(*connect.Options)) (*connect.UpdateViewMetadataOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.UpdateViewMetadataOutput{}, nil
}

// The target's rules and evaluation forms, listed by name and title. Each form is described as at version 1, active
// (so locked): restoring over it makes a new version.
func (f *fakeTarget) ListRules(context.Context, *connect.ListRulesInput, ...func(*connect.Options)) (*connect.ListRulesOutput, error) {
	return &connect.ListRulesOutput{RuleSummaryList: summaries(f, Rules, func(id, arn, name *string) types.RuleSummary {
		return types.RuleSummary{RuleId: id, RuleArn: arn, Name: name}
	})}, nil
}

func (f *fakeTarget) CreateRule(_ context.Context, in *connect.CreateRuleInput, _ ...func(*connect.Options)) (*connect.CreateRuleOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.CreateRuleOutput{RuleId: f.made()}, nil
}

func (f *fakeTarget) UpdateRule(_ context.Context, in *connect.UpdateRuleInput, _ ...func(*connect.Options)) (*connect.UpdateRuleOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.UpdateRuleOutput{}, nil
}

func (f *fakeTarget) ListEvaluationForms(context.Context, *connect.ListEvaluationFormsInput, ...func(*connect.Options)) (*connect.ListEvaluationFormsOutput, error) {
	return &connect.ListEvaluationFormsOutput{EvaluationFormSummaryList: summaries(f, EvaluationForms,
		func(id, arn, name *string) types.EvaluationFormSummary {
			return types.EvaluationFormSummary{EvaluationFormId: id, EvaluationFormArn: arn, Title: name,
				ActiveVersion: aws.Int32(1), LatestVersion: 1}
		})}, nil
}

func (f *fakeTarget) DescribeEvaluationForm(_ context.Context, in *connect.DescribeEvaluationFormInput, _ ...func(*connect.Options)) (*connect.DescribeEvaluationFormOutput, error) {
	return &connect.DescribeEvaluationFormOutput{EvaluationForm: &types.EvaluationForm{EvaluationFormId: in.EvaluationFormId,
		EvaluationFormVersion: 1, Locked: true, Status: types.EvaluationFormVersionStatusActive}}, nil
}

func (f *fakeTarget) CreateEvaluationForm(_ context.Context, in *connect.CreateEvaluationFormInput, _ ...func(*connect.Options)) (*connect.CreateEvaluationFormOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.CreateEvaluationFormOutput{EvaluationFormId: f.made()}, nil
}

func (f *fakeTarget) UpdateEvaluationForm(_ context.Context, in *connect.UpdateEvaluationFormInput, _ ...func(*connect.Options)) (*connect.UpdateEvaluationFormOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.UpdateEvaluationFormOutput{EvaluationFormId: in.EvaluationFormId,
		EvaluationFormVersion: in.EvaluationFormVersion + 1}, nil
}

func (f *fakeTarget) ActivateEvaluationForm(_ context.Context, in *connect.ActivateEvaluationFormInput, _ ...func(*connect.Options)) (*connect.ActivateEvaluationFormOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.ActivateEvaluationFormOutput{}, nil
}

func (f *fakeTarget) SearchVocabularies(context.Context, *connect.SearchVocabulariesInput, ...func(*connect.Options)) (*connect.SearchVocabulariesOutput, error) {
	return &connect.SearchVocabulariesOutput{VocabularySummaryList: summaries(f, Vocabularies, func(id, arn, name *string) types.VocabularySummary {
		return types.VocabularySummary{Id: id, Arn: arn, Name: name, State: types.VocabularyStateActive}
	})}, nil
}

// DescribeVocabulary gives each of the target's vocabularies, and each it made, the language and content of the
// fixtures' one of its name, ACTIVE, as editVocabulary changes it
func (f *fakeTarget) DescribeVocabulary(_ context.Context, in *connect.DescribeVocabularyInput, _ ...func(*connect.Options)) (*connect.DescribeVocabularyOutput, error) {
	for _, r := range append(append([]objectRef(nil), f.objects[Vocabularies]...), f.madeVocabularies...) {
		if r.id != aws.ToString(in.VocabularyId) {
			continue
		}
		for _, v := range testVocabularies() {
			if aws.ToString(v.Name) == r.own {
				v.Id, v.Arn, v.Tags = aws.String(r.id), aws.String(targetInstanceArn+"/vocabulary/"+r.id), nil
				if f.editVocabulary != nil {
					f.editVocabulary(&v)
				}
				return &connect.DescribeVocabularyOutput{Vocabulary: &v}, nil
			}
		}
	}
	return nil, &types.ResourceNotFoundException{Message: aws.String("fake: no such vocabulary")}
}

func (f *fakeTarget) CreateVocabulary(_ context.Context, in *connect.CreateVocabularyInput, _ ...func(*connect.Options)) (*connect.CreateVocabularyOutput, error) {
	if f.createVocabularyErr != nil {
		return nil, f.createVocabularyErr
	}
	f.writes = append(f.writes, in)
	id := f.made()
	f.madeVocabularies = append(f.madeVocabularies, objectRef{id: *id, own: aws.ToString(in.VocabularyName)})
	return &connect.CreateVocabularyOutput{VocabularyId: id, State: types.VocabularyStateCreationInProgress}, nil
}

func (f *fakeTarget) ListDefaultVocabularies(context.Context, *connect.ListDefaultVocabulariesInput, ...func(*connect.Options)) (*connect.ListDefaultVocabulariesOutput, error) {
	return &connect.ListDefaultVocabulariesOutput{DefaultVocabularyList: f.defaultVocabularies}, nil
}

func (f *fakeTarget) AssociateDefaultVocabulary(_ context.Context, in *connect.AssociateDefaultVocabularyInput, _ ...func(*connect.Options)) (*connect.AssociateDefaultVocabularyOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.AssociateDefaultVocabularyOutput{}, nil
}
