package connect_backup

// A dry run (restore --dry-run): the restore reads the backup and the target as it would, and prints each call that
// would change the target instead of making it

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// dryRunIDPrefix starts the IDs a dry run gives the objects it would make, so the calls after them can name them
const dryRunIDPrefix = "dry-run-"

// dryRunConnect passes reads to the Connect client it wraps and prints every call that would change the instance
// instead of making it (TestDryRunMakesNoChange checks it has each one). A read naming an object the dry run would
// have made answers as for an object that has nothing yet.
type dryRunConnect struct {
	ConnectAPI
	out io.Writer
	n   int
	// flows is what each flow or module the dry run would publish holds, by ID, and versions the last version number
	// it would have: versions are made of the content published last (flow_versions_restore.go)
	flows    map[string]versionContent
	versions map[string]int64
}

// output is where a dry run prints: Out, or stdout
func (cr *ConnectRestore) output() io.Writer {
	if cr.Out != nil {
		return cr.Out
	}
	return os.Stdout
}

// dryRun prints the call and its input, and answers with out. A user's password and personal data are left out by the
// user calls before they get here.
func dryRun[I, O any](d *dryRunConnect, call string, in *I, out *O) (*O, error) {
	b, err := json.Marshal(in)
	if err != nil {
		b = []byte(fmt.Sprintf("%+v", in))
	}
	_, _ = fmt.Fprintf(d.out, "would call %s %s\n", call, b)
	return out, nil
}

// madeID is the ID of an object the dry run would make
func (d *dryRunConnect) madeID() *string {
	d.n++
	return aws.String(fmt.Sprintf("%s%d", dryRunIDPrefix, d.n))
}

func isDryRunID(id *string) bool { return strings.HasPrefix(aws.ToString(id), dryRunIDPrefix) }

func (d *dryRunConnect) UpdateContactFlowName(_ context.Context, in *connect.UpdateContactFlowNameInput, _ ...func(*connect.Options)) (*connect.UpdateContactFlowNameOutput, error) {
	return dryRun(d, "UpdateContactFlowName", in, &connect.UpdateContactFlowNameOutput{})
}

func (d *dryRunConnect) UpdateContactFlowContent(_ context.Context, in *connect.UpdateContactFlowContentInput, _ ...func(*connect.Options)) (*connect.UpdateContactFlowContentOutput, error) {
	d.published(in.ContactFlowId, versionContent{content: in.Content})
	return dryRun(d, "UpdateContactFlowContent", in, &connect.UpdateContactFlowContentOutput{})
}

func (d *dryRunConnect) UpdateContactFlowMetadata(_ context.Context, in *connect.UpdateContactFlowMetadataInput, _ ...func(*connect.Options)) (*connect.UpdateContactFlowMetadataOutput, error) {
	return dryRun(d, "UpdateContactFlowMetadata", in, &connect.UpdateContactFlowMetadataOutput{})
}

func (d *dryRunConnect) CreateContactFlow(_ context.Context, in *connect.CreateContactFlowInput, _ ...func(*connect.Options)) (*connect.CreateContactFlowOutput, error) {
	id := d.madeID()
	d.published(id, versionContent{content: in.Content})
	return dryRun(d, "CreateContactFlow", in, &connect.CreateContactFlowOutput{ContactFlowId: id, ContactFlowArn: aws.String("arn:dry-run:" + *id)})
}

func (d *dryRunConnect) UpdateContactFlowModuleContent(_ context.Context, in *connect.UpdateContactFlowModuleContentInput, _ ...func(*connect.Options)) (*connect.UpdateContactFlowModuleContentOutput, error) {
	d.published(in.ContactFlowModuleId, versionContent{content: in.Content, settings: in.Settings})
	return dryRun(d, "UpdateContactFlowModuleContent", in, &connect.UpdateContactFlowModuleContentOutput{})
}

func (d *dryRunConnect) UpdateContactFlowModuleMetadata(_ context.Context, in *connect.UpdateContactFlowModuleMetadataInput, _ ...func(*connect.Options)) (*connect.UpdateContactFlowModuleMetadataOutput, error) {
	return dryRun(d, "UpdateContactFlowModuleMetadata", in, &connect.UpdateContactFlowModuleMetadataOutput{})
}

func (d *dryRunConnect) CreateContactFlowModule(_ context.Context, in *connect.CreateContactFlowModuleInput, _ ...func(*connect.Options)) (*connect.CreateContactFlowModuleOutput, error) {
	id := d.madeID()
	d.published(id, versionContent{content: in.Content, settings: in.Settings})
	return dryRun(d, "CreateContactFlowModule", in, &connect.CreateContactFlowModuleOutput{Id: id, Arn: aws.String("arn:dry-run:" + *id)})
}

// redacted stands in a dry run's output for personal data: an agent's names, email addresses and phone numbers, and an
// instance's email address and the name it sends as
const redacted = "(redacted)"

// redactString is redacted for a set string, nil for an unset one
func redactString(s *string) *string {
	if s == nil {
		return nil
	}
	return aws.String(redacted)
}

// redactIdentity is a user's identity info with its names, email addresses and mobile number redacted
func redactIdentity(i *types.UserIdentityInfo) *types.UserIdentityInfo {
	if i == nil {
		return nil
	}
	return &types.UserIdentityInfo{Email: redactString(i.Email), FirstName: redactString(i.FirstName), LastName: redactString(i.LastName),
		Mobile: redactString(i.Mobile), SecondaryEmail: redactString(i.SecondaryEmail)}
}

// redactPhoneConfig is a user's phone config with its desk phone number redacted: the settings it shows are named,
// so one a newer SDK adds isn't printed
func redactPhoneConfig(p *types.UserPhoneConfig) *types.UserPhoneConfig {
	if p == nil {
		return nil
	}
	return &types.UserPhoneConfig{PhoneType: p.PhoneType, AutoAccept: p.AutoAccept,
		AfterContactWorkTimeLimit: p.AfterContactWorkTimeLimit, PersistentConnection: p.PersistentConnection,
		DeskPhoneNumber: redactString(p.DeskPhoneNumber)}
}

// redactPhoneNumbers is a user's phone settings for each channel with their desk phone numbers redacted
func redactPhoneNumbers(configs []types.PhoneNumberConfig) []types.PhoneNumberConfig {
	var shown []types.PhoneNumberConfig
	for _, c := range configs {
		shown = append(shown, types.PhoneNumberConfig{Channel: c.Channel, PhoneType: c.PhoneType,
			PhoneNumber: redactString(c.PhoneNumber)})
	}
	return shown
}

// redactQuickConnect is a quick connect's config with a phone number one's number redacted
func redactQuickConnect(q *types.QuickConnectConfig) *types.QuickConnectConfig {
	if q == nil || q.PhoneConfig == nil {
		return q
	}
	shown := *q
	shown.PhoneConfig = &types.PhoneNumberQuickConnectConfig{PhoneNumber: redactString(q.PhoneConfig.PhoneNumber)}
	return &shown
}

func (d *dryRunConnect) CreateUser(_ context.Context, in *connect.CreateUserInput, _ ...func(*connect.Options)) (*connect.CreateUserOutput, error) {
	shown := *in
	if shown.Password != nil {
		shown.Password = aws.String("(generated)")
	}
	shown.IdentityInfo = redactIdentity(in.IdentityInfo)
	shown.PhoneConfig = redactPhoneConfig(in.PhoneConfig)
	shown.PhoneNumberConfigs = redactPhoneNumbers(in.PhoneNumberConfigs)
	id := d.madeID()
	return dryRun(d, "CreateUser", &shown, &connect.CreateUserOutput{UserId: id, UserArn: aws.String("arn:dry-run:" + *id)})
}

func (d *dryRunConnect) UpdateUserIdentityInfo(_ context.Context, in *connect.UpdateUserIdentityInfoInput, _ ...func(*connect.Options)) (*connect.UpdateUserIdentityInfoOutput, error) {
	shown := *in
	shown.IdentityInfo = redactIdentity(in.IdentityInfo)
	return dryRun(d, "UpdateUserIdentityInfo", &shown, &connect.UpdateUserIdentityInfoOutput{})
}

func (d *dryRunConnect) UpdateUserSecurityProfiles(_ context.Context, in *connect.UpdateUserSecurityProfilesInput, _ ...func(*connect.Options)) (*connect.UpdateUserSecurityProfilesOutput, error) {
	return dryRun(d, "UpdateUserSecurityProfiles", in, &connect.UpdateUserSecurityProfilesOutput{})
}

func (d *dryRunConnect) UpdateUserConfig(_ context.Context, in *connect.UpdateUserConfigInput, _ ...func(*connect.Options)) (*connect.UpdateUserConfigOutput, error) {
	shown := *in
	shown.PhoneNumberConfigs = redactPhoneNumbers(in.PhoneNumberConfigs)
	return dryRun(d, "UpdateUserConfig", &shown, &connect.UpdateUserConfigOutput{})
}

func (d *dryRunConnect) UpdateUserPhoneConfig(_ context.Context, in *connect.UpdateUserPhoneConfigInput, _ ...func(*connect.Options)) (*connect.UpdateUserPhoneConfigOutput, error) {
	shown := *in
	shown.PhoneConfig = redactPhoneConfig(in.PhoneConfig)
	return dryRun(d, "UpdateUserPhoneConfig", &shown, &connect.UpdateUserPhoneConfigOutput{})
}

func (d *dryRunConnect) UpdateUserRoutingProfile(_ context.Context, in *connect.UpdateUserRoutingProfileInput, _ ...func(*connect.Options)) (*connect.UpdateUserRoutingProfileOutput, error) {
	return dryRun(d, "UpdateUserRoutingProfile", in, &connect.UpdateUserRoutingProfileOutput{})
}

func (d *dryRunConnect) UpdateUserHierarchy(_ context.Context, in *connect.UpdateUserHierarchyInput, _ ...func(*connect.Options)) (*connect.UpdateUserHierarchyOutput, error) {
	return dryRun(d, "UpdateUserHierarchy", in, &connect.UpdateUserHierarchyOutput{})
}

func (d *dryRunConnect) UpdateUserHierarchyStructure(_ context.Context, in *connect.UpdateUserHierarchyStructureInput, _ ...func(*connect.Options)) (*connect.UpdateUserHierarchyStructureOutput, error) {
	return dryRun(d, "UpdateUserHierarchyStructure", in, &connect.UpdateUserHierarchyStructureOutput{})
}

func (d *dryRunConnect) UpdateUserHierarchyGroupName(_ context.Context, in *connect.UpdateUserHierarchyGroupNameInput, _ ...func(*connect.Options)) (*connect.UpdateUserHierarchyGroupNameOutput, error) {
	return dryRun(d, "UpdateUserHierarchyGroupName", in, &connect.UpdateUserHierarchyGroupNameOutput{})
}

func (d *dryRunConnect) CreateUserHierarchyGroup(_ context.Context, in *connect.CreateUserHierarchyGroupInput, _ ...func(*connect.Options)) (*connect.CreateUserHierarchyGroupOutput, error) {
	id := d.madeID()
	return dryRun(d, "CreateUserHierarchyGroup", in, &connect.CreateUserHierarchyGroupOutput{HierarchyGroupId: id, HierarchyGroupArn: aws.String("arn:dry-run:" + *id)})
}

func (d *dryRunConnect) CreateRoutingProfile(_ context.Context, in *connect.CreateRoutingProfileInput, _ ...func(*connect.Options)) (*connect.CreateRoutingProfileOutput, error) {
	id := d.madeID()
	return dryRun(d, "CreateRoutingProfile", in, &connect.CreateRoutingProfileOutput{RoutingProfileId: id, RoutingProfileArn: aws.String("arn:dry-run:" + *id)})
}

func (d *dryRunConnect) UpdateRoutingProfileName(_ context.Context, in *connect.UpdateRoutingProfileNameInput, _ ...func(*connect.Options)) (*connect.UpdateRoutingProfileNameOutput, error) {
	return dryRun(d, "UpdateRoutingProfileName", in, &connect.UpdateRoutingProfileNameOutput{})
}

func (d *dryRunConnect) UpdateRoutingProfileConcurrency(_ context.Context, in *connect.UpdateRoutingProfileConcurrencyInput, _ ...func(*connect.Options)) (*connect.UpdateRoutingProfileConcurrencyOutput, error) {
	return dryRun(d, "UpdateRoutingProfileConcurrency", in, &connect.UpdateRoutingProfileConcurrencyOutput{})
}

func (d *dryRunConnect) UpdateRoutingProfileDefaultOutboundQueue(_ context.Context, in *connect.UpdateRoutingProfileDefaultOutboundQueueInput, _ ...func(*connect.Options)) (*connect.UpdateRoutingProfileDefaultOutboundQueueOutput, error) {
	return dryRun(d, "UpdateRoutingProfileDefaultOutboundQueue", in, &connect.UpdateRoutingProfileDefaultOutboundQueueOutput{})
}

func (d *dryRunConnect) AssociateRoutingProfileQueues(_ context.Context, in *connect.AssociateRoutingProfileQueuesInput, _ ...func(*connect.Options)) (*connect.AssociateRoutingProfileQueuesOutput, error) {
	return dryRun(d, "AssociateRoutingProfileQueues", in, &connect.AssociateRoutingProfileQueuesOutput{})
}

func (d *dryRunConnect) UpdateRoutingProfileQueues(_ context.Context, in *connect.UpdateRoutingProfileQueuesInput, _ ...func(*connect.Options)) (*connect.UpdateRoutingProfileQueuesOutput, error) {
	return dryRun(d, "UpdateRoutingProfileQueues", in, &connect.UpdateRoutingProfileQueuesOutput{})
}

func (d *dryRunConnect) CreateQueue(_ context.Context, in *connect.CreateQueueInput, _ ...func(*connect.Options)) (*connect.CreateQueueOutput, error) {
	id := d.madeID()
	return dryRun(d, "CreateQueue", in, &connect.CreateQueueOutput{QueueId: id, QueueArn: aws.String("arn:dry-run:" + *id)})
}

func (d *dryRunConnect) UpdateQueueName(_ context.Context, in *connect.UpdateQueueNameInput, _ ...func(*connect.Options)) (*connect.UpdateQueueNameOutput, error) {
	return dryRun(d, "UpdateQueueName", in, &connect.UpdateQueueNameOutput{})
}

func (d *dryRunConnect) UpdateQueueHoursOfOperation(_ context.Context, in *connect.UpdateQueueHoursOfOperationInput, _ ...func(*connect.Options)) (*connect.UpdateQueueHoursOfOperationOutput, error) {
	return dryRun(d, "UpdateQueueHoursOfOperation", in, &connect.UpdateQueueHoursOfOperationOutput{})
}

func (d *dryRunConnect) UpdateQueueMaxContacts(_ context.Context, in *connect.UpdateQueueMaxContactsInput, _ ...func(*connect.Options)) (*connect.UpdateQueueMaxContactsOutput, error) {
	return dryRun(d, "UpdateQueueMaxContacts", in, &connect.UpdateQueueMaxContactsOutput{})
}

func (d *dryRunConnect) UpdateQueueOutboundCallerConfig(_ context.Context, in *connect.UpdateQueueOutboundCallerConfigInput, _ ...func(*connect.Options)) (*connect.UpdateQueueOutboundCallerConfigOutput, error) {
	return dryRun(d, "UpdateQueueOutboundCallerConfig", in, &connect.UpdateQueueOutboundCallerConfigOutput{})
}

func (d *dryRunConnect) UpdateQueueStatus(_ context.Context, in *connect.UpdateQueueStatusInput, _ ...func(*connect.Options)) (*connect.UpdateQueueStatusOutput, error) {
	return dryRun(d, "UpdateQueueStatus", in, &connect.UpdateQueueStatusOutput{})
}

func (d *dryRunConnect) AssociateQueueQuickConnects(_ context.Context, in *connect.AssociateQueueQuickConnectsInput, _ ...func(*connect.Options)) (*connect.AssociateQueueQuickConnectsOutput, error) {
	return dryRun(d, "AssociateQueueQuickConnects", in, &connect.AssociateQueueQuickConnectsOutput{})
}

func (d *dryRunConnect) DisassociateQueueQuickConnects(_ context.Context, in *connect.DisassociateQueueQuickConnectsInput, _ ...func(*connect.Options)) (*connect.DisassociateQueueQuickConnectsOutput, error) {
	return dryRun(d, "DisassociateQueueQuickConnects", in, &connect.DisassociateQueueQuickConnectsOutput{})
}

func (d *dryRunConnect) UpdatePhoneNumberMetadata(_ context.Context, in *connect.UpdatePhoneNumberMetadataInput, _ ...func(*connect.Options)) (*connect.UpdatePhoneNumberMetadataOutput, error) {
	return dryRun(d, "UpdatePhoneNumberMetadata", in, &connect.UpdatePhoneNumberMetadataOutput{})
}

func (d *dryRunConnect) AssociatePhoneNumberContactFlow(_ context.Context, in *connect.AssociatePhoneNumberContactFlowInput, _ ...func(*connect.Options)) (*connect.AssociatePhoneNumberContactFlowOutput, error) {
	return dryRun(d, "AssociatePhoneNumberContactFlow", in, &connect.AssociatePhoneNumberContactFlowOutput{})
}

func (d *dryRunConnect) CreateQuickConnect(_ context.Context, in *connect.CreateQuickConnectInput, _ ...func(*connect.Options)) (*connect.CreateQuickConnectOutput, error) {
	shown := *in
	shown.QuickConnectConfig = redactQuickConnect(in.QuickConnectConfig)
	id := d.madeID()
	return dryRun(d, "CreateQuickConnect", &shown, &connect.CreateQuickConnectOutput{QuickConnectId: id, QuickConnectARN: aws.String("arn:dry-run:" + *id)})
}

func (d *dryRunConnect) UpdateQuickConnectName(_ context.Context, in *connect.UpdateQuickConnectNameInput, _ ...func(*connect.Options)) (*connect.UpdateQuickConnectNameOutput, error) {
	return dryRun(d, "UpdateQuickConnectName", in, &connect.UpdateQuickConnectNameOutput{})
}

func (d *dryRunConnect) UpdateQuickConnectConfig(_ context.Context, in *connect.UpdateQuickConnectConfigInput, _ ...func(*connect.Options)) (*connect.UpdateQuickConnectConfigOutput, error) {
	shown := *in
	shown.QuickConnectConfig = redactQuickConnect(in.QuickConnectConfig)
	return dryRun(d, "UpdateQuickConnectConfig", &shown, &connect.UpdateQuickConnectConfigOutput{})
}

func (d *dryRunConnect) CreateHoursOfOperation(_ context.Context, in *connect.CreateHoursOfOperationInput, _ ...func(*connect.Options)) (*connect.CreateHoursOfOperationOutput, error) {
	id := d.madeID()
	return dryRun(d, "CreateHoursOfOperation", in, &connect.CreateHoursOfOperationOutput{HoursOfOperationId: id, HoursOfOperationArn: aws.String("arn:dry-run:" + *id)})
}

func (d *dryRunConnect) UpdateHoursOfOperation(_ context.Context, in *connect.UpdateHoursOfOperationInput, _ ...func(*connect.Options)) (*connect.UpdateHoursOfOperationOutput, error) {
	return dryRun(d, "UpdateHoursOfOperation", in, &connect.UpdateHoursOfOperationOutput{})
}

func (d *dryRunConnect) CreateHoursOfOperationOverride(_ context.Context, in *connect.CreateHoursOfOperationOverrideInput, _ ...func(*connect.Options)) (*connect.CreateHoursOfOperationOverrideOutput, error) {
	id := d.madeID()
	return dryRun(d, "CreateHoursOfOperationOverride", in, &connect.CreateHoursOfOperationOverrideOutput{HoursOfOperationOverrideId: id})
}

func (d *dryRunConnect) UpdateHoursOfOperationOverride(_ context.Context, in *connect.UpdateHoursOfOperationOverrideInput, _ ...func(*connect.Options)) (*connect.UpdateHoursOfOperationOverrideOutput, error) {
	return dryRun(d, "UpdateHoursOfOperationOverride", in, &connect.UpdateHoursOfOperationOverrideOutput{})
}

func (d *dryRunConnect) DeleteHoursOfOperationOverride(_ context.Context, in *connect.DeleteHoursOfOperationOverrideInput, _ ...func(*connect.Options)) (*connect.DeleteHoursOfOperationOverrideOutput, error) {
	return dryRun(d, "DeleteHoursOfOperationOverride", in, &connect.DeleteHoursOfOperationOverrideOutput{})
}

func (d *dryRunConnect) AssociateHoursOfOperations(_ context.Context, in *connect.AssociateHoursOfOperationsInput, _ ...func(*connect.Options)) (*connect.AssociateHoursOfOperationsOutput, error) {
	return dryRun(d, "AssociateHoursOfOperations", in, &connect.AssociateHoursOfOperationsOutput{})
}

func (d *dryRunConnect) DisassociateHoursOfOperations(_ context.Context, in *connect.DisassociateHoursOfOperationsInput, _ ...func(*connect.Options)) (*connect.DisassociateHoursOfOperationsOutput, error) {
	return dryRun(d, "DisassociateHoursOfOperations", in, &connect.DisassociateHoursOfOperationsOutput{})
}

func (d *dryRunConnect) AssociateBot(_ context.Context, in *connect.AssociateBotInput, _ ...func(*connect.Options)) (*connect.AssociateBotOutput, error) {
	return dryRun(d, "AssociateBot", in, &connect.AssociateBotOutput{})
}

func (d *dryRunConnect) AssociateLambdaFunction(_ context.Context, in *connect.AssociateLambdaFunctionInput, _ ...func(*connect.Options)) (*connect.AssociateLambdaFunctionOutput, error) {
	return dryRun(d, "AssociateLambdaFunction", in, &connect.AssociateLambdaFunctionOutput{})
}

func (d *dryRunConnect) AssociateLexBot(_ context.Context, in *connect.AssociateLexBotInput, _ ...func(*connect.Options)) (*connect.AssociateLexBotOutput, error) {
	return dryRun(d, "AssociateLexBot", in, &connect.AssociateLexBotOutput{})
}

func (d *dryRunConnect) DisassociateBot(_ context.Context, in *connect.DisassociateBotInput, _ ...func(*connect.Options)) (*connect.DisassociateBotOutput, error) {
	return dryRun(d, "DisassociateBot", in, &connect.DisassociateBotOutput{})
}

func (d *dryRunConnect) DisassociateLambdaFunction(_ context.Context, in *connect.DisassociateLambdaFunctionInput, _ ...func(*connect.Options)) (*connect.DisassociateLambdaFunctionOutput, error) {
	return dryRun(d, "DisassociateLambdaFunction", in, &connect.DisassociateLambdaFunctionOutput{})
}

func (d *dryRunConnect) DisassociateLexBot(_ context.Context, in *connect.DisassociateLexBotInput, _ ...func(*connect.Options)) (*connect.DisassociateLexBotOutput, error) {
	return dryRun(d, "DisassociateLexBot", in, &connect.DisassociateLexBotOutput{})
}

func (d *dryRunConnect) UpdateInstanceAttribute(_ context.Context, in *connect.UpdateInstanceAttributeInput, _ ...func(*connect.Options)) (*connect.UpdateInstanceAttributeOutput, error) {
	return dryRun(d, "UpdateInstanceAttribute", in, &connect.UpdateInstanceAttributeOutput{})
}

func (d *dryRunConnect) TagResource(_ context.Context, in *connect.TagResourceInput, _ ...func(*connect.Options)) (*connect.TagResourceOutput, error) {
	return dryRun(d, "TagResource", in, &connect.TagResourceOutput{})
}

func (d *dryRunConnect) CreatePrompt(_ context.Context, in *connect.CreatePromptInput, _ ...func(*connect.Options)) (*connect.CreatePromptOutput, error) {
	id := d.madeID()
	return dryRun(d, "CreatePrompt", in, &connect.CreatePromptOutput{PromptId: id, PromptARN: aws.String("arn:dry-run:" + *id)})
}

func (d *dryRunConnect) UpdatePrompt(_ context.Context, in *connect.UpdatePromptInput, _ ...func(*connect.Options)) (*connect.UpdatePromptOutput, error) {
	return dryRun(d, "UpdatePrompt", in, &connect.UpdatePromptOutput{})
}

func (d *dryRunConnect) CreateSecurityProfile(_ context.Context, in *connect.CreateSecurityProfileInput, _ ...func(*connect.Options)) (*connect.CreateSecurityProfileOutput, error) {
	id := d.madeID()
	return dryRun(d, "CreateSecurityProfile", in, &connect.CreateSecurityProfileOutput{SecurityProfileId: id, SecurityProfileArn: aws.String("arn:dry-run:" + *id)})
}

func (d *dryRunConnect) UpdateSecurityProfile(_ context.Context, in *connect.UpdateSecurityProfileInput, _ ...func(*connect.Options)) (*connect.UpdateSecurityProfileOutput, error) {
	return dryRun(d, "UpdateSecurityProfile", in, &connect.UpdateSecurityProfileOutput{})
}

func (d *dryRunConnect) CreateAgentStatus(_ context.Context, in *connect.CreateAgentStatusInput, _ ...func(*connect.Options)) (*connect.CreateAgentStatusOutput, error) {
	id := d.madeID()
	return dryRun(d, "CreateAgentStatus", in, &connect.CreateAgentStatusOutput{AgentStatusId: id, AgentStatusARN: aws.String("arn:dry-run:" + *id)})
}

func (d *dryRunConnect) CreatePredefinedAttribute(_ context.Context, in *connect.CreatePredefinedAttributeInput, _ ...func(*connect.Options)) (*connect.CreatePredefinedAttributeOutput, error) {
	return dryRun(d, "CreatePredefinedAttribute", in, &connect.CreatePredefinedAttributeOutput{})
}

func (d *dryRunConnect) UpdatePredefinedAttribute(_ context.Context, in *connect.UpdatePredefinedAttributeInput, _ ...func(*connect.Options)) (*connect.UpdatePredefinedAttributeOutput, error) {
	return dryRun(d, "UpdatePredefinedAttribute", in, &connect.UpdatePredefinedAttributeOutput{})
}

func (d *dryRunConnect) AssociateUserProficiencies(_ context.Context, in *connect.AssociateUserProficienciesInput, _ ...func(*connect.Options)) (*connect.AssociateUserProficienciesOutput, error) {
	return dryRun(d, "AssociateUserProficiencies", in, &connect.AssociateUserProficienciesOutput{})
}

func (d *dryRunConnect) UpdateUserProficiencies(_ context.Context, in *connect.UpdateUserProficienciesInput, _ ...func(*connect.Options)) (*connect.UpdateUserProficienciesOutput, error) {
	return dryRun(d, "UpdateUserProficiencies", in, &connect.UpdateUserProficienciesOutput{})
}

func (d *dryRunConnect) UpdateRoutingProfileAgentAvailabilityTimer(_ context.Context, in *connect.UpdateRoutingProfileAgentAvailabilityTimerInput, _ ...func(*connect.Options)) (*connect.UpdateRoutingProfileAgentAvailabilityTimerOutput, error) {
	return dryRun(d, "UpdateRoutingProfileAgentAvailabilityTimer", in,
		&connect.UpdateRoutingProfileAgentAvailabilityTimerOutput{})
}

func (d *dryRunConnect) CreateRule(_ context.Context, in *connect.CreateRuleInput, _ ...func(*connect.Options)) (*connect.CreateRuleOutput, error) {
	id := d.madeID()
	return dryRun(d, "CreateRule", in, &connect.CreateRuleOutput{RuleId: id, RuleArn: aws.String("arn:dry-run:" + *id)})
}

func (d *dryRunConnect) UpdateRule(_ context.Context, in *connect.UpdateRuleInput, _ ...func(*connect.Options)) (*connect.UpdateRuleOutput, error) {
	return dryRun(d, "UpdateRule", in, &connect.UpdateRuleOutput{})
}

func (d *dryRunConnect) CreateEvaluationForm(_ context.Context, in *connect.CreateEvaluationFormInput, _ ...func(*connect.Options)) (*connect.CreateEvaluationFormOutput, error) {
	id := d.madeID()
	return dryRun(d, "CreateEvaluationForm", in, &connect.CreateEvaluationFormOutput{EvaluationFormId: id,
		EvaluationFormArn: aws.String("arn:dry-run:" + *id)})
}

// UpdateEvaluationForm answers with the version the update would make: the next one when it makes a new version
func (d *dryRunConnect) UpdateEvaluationForm(_ context.Context, in *connect.UpdateEvaluationFormInput, _ ...func(*connect.Options)) (*connect.UpdateEvaluationFormOutput, error) {
	version := in.EvaluationFormVersion
	if aws.ToBool(in.CreateNewVersion) {
		version++
	}
	return dryRun(d, "UpdateEvaluationForm", in, &connect.UpdateEvaluationFormOutput{EvaluationFormId: in.EvaluationFormId,
		EvaluationFormVersion: version})
}

func (d *dryRunConnect) ActivateEvaluationForm(_ context.Context, in *connect.ActivateEvaluationFormInput, _ ...func(*connect.Options)) (*connect.ActivateEvaluationFormOutput, error) {
	return dryRun(d, "ActivateEvaluationForm", in, &connect.ActivateEvaluationFormOutput{EvaluationFormId: in.EvaluationFormId,
		EvaluationFormVersion: in.EvaluationFormVersion})
}

func (d *dryRunConnect) UpdateAgentStatus(_ context.Context, in *connect.UpdateAgentStatusInput, _ ...func(*connect.Options)) (*connect.UpdateAgentStatusOutput, error) {
	return dryRun(d, "UpdateAgentStatus", in, &connect.UpdateAgentStatusOutput{})
}

func (d *dryRunConnect) CreateEmailAddress(_ context.Context, in *connect.CreateEmailAddressInput, _ ...func(*connect.Options)) (*connect.CreateEmailAddressOutput, error) {
	shown := *in
	shown.EmailAddress, shown.DisplayName = redactString(in.EmailAddress), redactString(in.DisplayName)
	id := d.madeID()
	return dryRun(d, "CreateEmailAddress", &shown, &connect.CreateEmailAddressOutput{EmailAddressId: id,
		EmailAddressArn: aws.String("arn:dry-run:" + *id)})
}

func (d *dryRunConnect) UpdateEmailAddressMetadata(_ context.Context, in *connect.UpdateEmailAddressMetadataInput, _ ...func(*connect.Options)) (*connect.UpdateEmailAddressMetadataOutput, error) {
	shown := *in
	shown.DisplayName = redactString(in.DisplayName)
	return dryRun(d, "UpdateEmailAddressMetadata", &shown, &connect.UpdateEmailAddressMetadataOutput{})
}

func (d *dryRunConnect) AssociateEmailAddressAlias(_ context.Context, in *connect.AssociateEmailAddressAliasInput, _ ...func(*connect.Options)) (*connect.AssociateEmailAddressAliasOutput, error) {
	return dryRun(d, "AssociateEmailAddressAlias", in, &connect.AssociateEmailAddressAliasOutput{})
}

func (d *dryRunConnect) AssociateQueueEmailAddresses(_ context.Context, in *connect.AssociateQueueEmailAddressesInput, _ ...func(*connect.Options)) (*connect.AssociateQueueEmailAddressesOutput, error) {
	return dryRun(d, "AssociateQueueEmailAddresses", in, &connect.AssociateQueueEmailAddressesOutput{})
}

func (d *dryRunConnect) UpdateQueueOutboundEmailConfig(_ context.Context, in *connect.UpdateQueueOutboundEmailConfigInput, _ ...func(*connect.Options)) (*connect.UpdateQueueOutboundEmailConfigOutput, error) {
	return dryRun(d, "UpdateQueueOutboundEmailConfig", in, &connect.UpdateQueueOutboundEmailConfigOutput{})
}

// The reads a restore makes of an object it made: one a dry run would have made has nothing yet

func (d *dryRunConnect) DescribeEmailAddress(ctx context.Context, in *connect.DescribeEmailAddressInput, opts ...func(*connect.Options)) (*connect.DescribeEmailAddressOutput, error) {
	if isDryRunID(in.EmailAddressId) {
		return &connect.DescribeEmailAddressOutput{}, nil
	}
	return d.ConnectAPI.DescribeEmailAddress(ctx, in, opts...)
}

func (d *dryRunConnect) ListQueueEmailAddresses(ctx context.Context, in *connect.ListQueueEmailAddressesInput, opts ...func(*connect.Options)) (*connect.ListQueueEmailAddressesOutput, error) {
	if isDryRunID(in.QueueId) {
		return &connect.ListQueueEmailAddressesOutput{}, nil
	}
	return d.ConnectAPI.ListQueueEmailAddresses(ctx, in, opts...)
}

func (d *dryRunConnect) ListQueueQuickConnects(ctx context.Context, in *connect.ListQueueQuickConnectsInput, opts ...func(*connect.Options)) (*connect.ListQueueQuickConnectsOutput, error) {
	if isDryRunID(in.QueueId) {
		return &connect.ListQueueQuickConnectsOutput{}, nil
	}
	return d.ConnectAPI.ListQueueQuickConnects(ctx, in, opts...)
}

func (d *dryRunConnect) ListRoutingProfileQueues(ctx context.Context, in *connect.ListRoutingProfileQueuesInput, opts ...func(*connect.Options)) (*connect.ListRoutingProfileQueuesOutput, error) {
	if isDryRunID(in.RoutingProfileId) {
		return &connect.ListRoutingProfileQueuesOutput{}, nil
	}
	return d.ConnectAPI.ListRoutingProfileQueues(ctx, in, opts...)
}

func (d *dryRunConnect) ListRoutingProfileManualAssignmentQueues(ctx context.Context, in *connect.ListRoutingProfileManualAssignmentQueuesInput, opts ...func(*connect.Options)) (*connect.ListRoutingProfileManualAssignmentQueuesOutput, error) {
	if isDryRunID(in.RoutingProfileId) {
		return &connect.ListRoutingProfileManualAssignmentQueuesOutput{}, nil
	}
	return d.ConnectAPI.ListRoutingProfileManualAssignmentQueues(ctx, in, opts...)
}

func (d *dryRunConnect) ListUserProficiencies(ctx context.Context, in *connect.ListUserProficienciesInput, opts ...func(*connect.Options)) (*connect.ListUserProficienciesOutput, error) {
	if isDryRunID(in.UserId) {
		return &connect.ListUserProficienciesOutput{}, nil
	}
	return d.ConnectAPI.ListUserProficiencies(ctx, in, opts...)
}

func (d *dryRunConnect) ListHoursOfOperationOverrides(ctx context.Context, in *connect.ListHoursOfOperationOverridesInput, opts ...func(*connect.Options)) (*connect.ListHoursOfOperationOverridesOutput, error) {
	if isDryRunID(in.HoursOfOperationId) {
		return &connect.ListHoursOfOperationOverridesOutput{}, nil
	}
	return d.ConnectAPI.ListHoursOfOperationOverrides(ctx, in, opts...)
}

func (d *dryRunConnect) ListChildHoursOfOperations(ctx context.Context, in *connect.ListChildHoursOfOperationsInput, opts ...func(*connect.Options)) (*connect.ListChildHoursOfOperationsOutput, error) {
	if isDryRunID(in.HoursOfOperationId) {
		return &connect.ListChildHoursOfOperationsOutput{}, nil
	}
	return d.ConnectAPI.ListChildHoursOfOperations(ctx, in, opts...)
}

func (d *dryRunConnect) DescribeHoursOfOperation(ctx context.Context, in *connect.DescribeHoursOfOperationInput, opts ...func(*connect.Options)) (*connect.DescribeHoursOfOperationOutput, error) {
	if isDryRunID(in.HoursOfOperationId) {
		return &connect.DescribeHoursOfOperationOutput{HoursOfOperation: &types.HoursOfOperation{HoursOfOperationId: in.HoursOfOperationId}}, nil
	}
	return d.ConnectAPI.DescribeHoursOfOperation(ctx, in, opts...)
}

// DescribePrompt answers for a prompt the dry run would have made with one that has no name or description yet
func (d *dryRunConnect) DescribePrompt(ctx context.Context, in *connect.DescribePromptInput, opts ...func(*connect.Options)) (*connect.DescribePromptOutput, error) {
	if isDryRunID(in.PromptId) {
		return &connect.DescribePromptOutput{Prompt: &types.Prompt{PromptId: in.PromptId}}, nil
	}
	return d.ConnectAPI.DescribePrompt(ctx, in, opts...)
}

// GetPromptFile answers for a prompt the dry run would have made with no audio to download
func (d *dryRunConnect) GetPromptFile(ctx context.Context, in *connect.GetPromptFileInput, opts ...func(*connect.Options)) (*connect.GetPromptFileOutput, error) {
	if isDryRunID(in.PromptId) {
		return &connect.GetPromptFileOutput{}, nil
	}
	return d.ConnectAPI.GetPromptFile(ctx, in, opts...)
}

// DescribeSecurityProfile answers for a profile the dry run would have made with one that has no settings: its
// restore in place then reads it as empty
func (d *dryRunConnect) DescribeSecurityProfile(ctx context.Context, in *connect.DescribeSecurityProfileInput, opts ...func(*connect.Options)) (*connect.DescribeSecurityProfileOutput, error) {
	if isDryRunID(in.SecurityProfileId) {
		return &connect.DescribeSecurityProfileOutput{SecurityProfile: &types.SecurityProfile{
			Id: in.SecurityProfileId, SecurityProfileName: aws.String(""),
		}}, nil
	}
	return d.ConnectAPI.DescribeSecurityProfile(ctx, in, opts...)
}

func (d *dryRunConnect) ListSecurityProfilePermissions(ctx context.Context, in *connect.ListSecurityProfilePermissionsInput, opts ...func(*connect.Options)) (*connect.ListSecurityProfilePermissionsOutput, error) {
	if isDryRunID(in.SecurityProfileId) {
		return &connect.ListSecurityProfilePermissionsOutput{}, nil
	}
	return d.ConnectAPI.ListSecurityProfilePermissions(ctx, in, opts...)
}

func (d *dryRunConnect) ListSecurityProfileApplications(ctx context.Context, in *connect.ListSecurityProfileApplicationsInput, opts ...func(*connect.Options)) (*connect.ListSecurityProfileApplicationsOutput, error) {
	if isDryRunID(in.SecurityProfileId) {
		return &connect.ListSecurityProfileApplicationsOutput{}, nil
	}
	return d.ConnectAPI.ListSecurityProfileApplications(ctx, in, opts...)
}

func (d *dryRunConnect) ListSecurityProfileFlowModules(ctx context.Context, in *connect.ListSecurityProfileFlowModulesInput, opts ...func(*connect.Options)) (*connect.ListSecurityProfileFlowModulesOutput, error) {
	if isDryRunID(in.SecurityProfileId) {
		return &connect.ListSecurityProfileFlowModulesOutput{}, nil
	}
	return d.ConnectAPI.ListSecurityProfileFlowModules(ctx, in, opts...)
}

func (d *dryRunConnect) ListSecurityProfileAIAgents(ctx context.Context, in *connect.ListSecurityProfileAIAgentsInput, opts ...func(*connect.Options)) (*connect.ListSecurityProfileAIAgentsOutput, error) {
	if isDryRunID(in.SecurityProfileId) {
		return &connect.ListSecurityProfileAIAgentsOutput{}, nil
	}
	return d.ConnectAPI.ListSecurityProfileAIAgents(ctx, in, opts...)
}

func (d *dryRunConnect) AssociateApprovedOrigin(_ context.Context, in *connect.AssociateApprovedOriginInput, _ ...func(*connect.Options)) (*connect.AssociateApprovedOriginOutput, error) {
	return dryRun(d, "AssociateApprovedOrigin", in, &connect.AssociateApprovedOriginOutput{})
}

func (d *dryRunConnect) DisassociateApprovedOrigin(_ context.Context, in *connect.DisassociateApprovedOriginInput, _ ...func(*connect.Options)) (*connect.DisassociateApprovedOriginOutput, error) {
	return dryRun(d, "DisassociateApprovedOrigin", in, &connect.DisassociateApprovedOriginOutput{})
}

func (d *dryRunConnect) AssociateSecurityKey(_ context.Context, in *connect.AssociateSecurityKeyInput, _ ...func(*connect.Options)) (*connect.AssociateSecurityKeyOutput, error) {
	return dryRun(d, "AssociateSecurityKey", in, &connect.AssociateSecurityKeyOutput{})
}

func (d *dryRunConnect) DisassociateSecurityKey(_ context.Context, in *connect.DisassociateSecurityKeyInput, _ ...func(*connect.Options)) (*connect.DisassociateSecurityKeyOutput, error) {
	return dryRun(d, "DisassociateSecurityKey", in, &connect.DisassociateSecurityKeyOutput{})
}

func (d *dryRunConnect) CreateIntegrationAssociation(_ context.Context, in *connect.CreateIntegrationAssociationInput, _ ...func(*connect.Options)) (*connect.CreateIntegrationAssociationOutput, error) {
	return dryRun(d, "CreateIntegrationAssociation", in, &connect.CreateIntegrationAssociationOutput{IntegrationAssociationId: d.madeID()})
}

func (d *dryRunConnect) DeleteIntegrationAssociation(_ context.Context, in *connect.DeleteIntegrationAssociationInput, _ ...func(*connect.Options)) (*connect.DeleteIntegrationAssociationOutput, error) {
	return dryRun(d, "DeleteIntegrationAssociation", in, &connect.DeleteIntegrationAssociationOutput{})
}

func (d *dryRunConnect) CreateUseCase(_ context.Context, in *connect.CreateUseCaseInput, _ ...func(*connect.Options)) (*connect.CreateUseCaseOutput, error) {
	return dryRun(d, "CreateUseCase", in, &connect.CreateUseCaseOutput{})
}

func (d *dryRunConnect) DeleteUseCase(_ context.Context, in *connect.DeleteUseCaseInput, _ ...func(*connect.Options)) (*connect.DeleteUseCaseOutput, error) {
	return dryRun(d, "DeleteUseCase", in, &connect.DeleteUseCaseOutput{})
}

func (d *dryRunConnect) UpdateAuthenticationProfile(_ context.Context, in *connect.UpdateAuthenticationProfileInput, _ ...func(*connect.Options)) (*connect.UpdateAuthenticationProfileOutput, error) {
	return dryRun(d, "UpdateAuthenticationProfile", in, &connect.UpdateAuthenticationProfileOutput{})
}

func (d *dryRunConnect) UpdateAttachedFilesConfiguration(_ context.Context, in *connect.UpdateAttachedFilesConfigurationInput, _ ...func(*connect.Options)) (*connect.UpdateAttachedFilesConfigurationOutput, error) {
	return dryRun(d, "UpdateAttachedFilesConfiguration", in, &connect.UpdateAttachedFilesConfigurationOutput{})
}

func (d *dryRunConnect) AssociateInstanceStorageConfig(_ context.Context, in *connect.AssociateInstanceStorageConfigInput, _ ...func(*connect.Options)) (*connect.AssociateInstanceStorageConfigOutput, error) {
	return dryRun(d, "AssociateInstanceStorageConfig", in, &connect.AssociateInstanceStorageConfigOutput{})
}

func (d *dryRunConnect) UpdateInstanceStorageConfig(_ context.Context, in *connect.UpdateInstanceStorageConfigInput, _ ...func(*connect.Options)) (*connect.UpdateInstanceStorageConfigOutput, error) {
	return dryRun(d, "UpdateInstanceStorageConfig", in, &connect.UpdateInstanceStorageConfigOutput{})
}

func (d *dryRunConnect) CreateTaskTemplate(_ context.Context, in *connect.CreateTaskTemplateInput, _ ...func(*connect.Options)) (*connect.CreateTaskTemplateOutput, error) {
	id := d.madeID()
	return dryRun(d, "CreateTaskTemplate", in, &connect.CreateTaskTemplateOutput{Id: id, Arn: aws.String("arn:dry-run:" + *id)})
}

func (d *dryRunConnect) UpdateTaskTemplate(_ context.Context, in *connect.UpdateTaskTemplateInput, _ ...func(*connect.Options)) (*connect.UpdateTaskTemplateOutput, error) {
	return dryRun(d, "UpdateTaskTemplate", in, &connect.UpdateTaskTemplateOutput{})
}

func (d *dryRunConnect) CreateView(_ context.Context, in *connect.CreateViewInput, _ ...func(*connect.Options)) (*connect.CreateViewOutput, error) {
	id := d.madeID()
	return dryRun(d, "CreateView", in, &connect.CreateViewOutput{View: &types.View{Id: id, Arn: aws.String("arn:dry-run:" + *id)}})
}

func (d *dryRunConnect) UpdateViewContent(_ context.Context, in *connect.UpdateViewContentInput, _ ...func(*connect.Options)) (*connect.UpdateViewContentOutput, error) {
	return dryRun(d, "UpdateViewContent", in, &connect.UpdateViewContentOutput{})
}

func (d *dryRunConnect) UpdateViewMetadata(_ context.Context, in *connect.UpdateViewMetadataInput, _ ...func(*connect.Options)) (*connect.UpdateViewMetadataOutput, error) {
	return dryRun(d, "UpdateViewMetadata", in, &connect.UpdateViewMetadataOutput{})
}

func (d *dryRunConnect) CreateVocabulary(_ context.Context, in *connect.CreateVocabularyInput, _ ...func(*connect.Options)) (*connect.CreateVocabularyOutput, error) {
	id := d.madeID()
	return dryRun(d, "CreateVocabulary", in, &connect.CreateVocabularyOutput{VocabularyId: id,
		VocabularyArn: aws.String("arn:dry-run:" + *id), State: types.VocabularyStateCreationInProgress})
}

func (d *dryRunConnect) AssociateDefaultVocabulary(_ context.Context, in *connect.AssociateDefaultVocabularyInput, _ ...func(*connect.Options)) (*connect.AssociateDefaultVocabularyOutput, error) {
	return dryRun(d, "AssociateDefaultVocabulary", in, &connect.AssociateDefaultVocabularyOutput{})
}

// published records the content the dry run would have published on the flow or module id
func (d *dryRunConnect) published(id *string, c versionContent) {
	if d.flows == nil {
		d.flows = map[string]versionContent{}
	}
	d.flows[aws.ToString(id)] = c
}

// nextVersion is the number Connect would give the next version of the flow or module id: one more than the highest
// list gives. Connect may have numbered, and since deleted, a higher one, so the real number can differ.
func (d *dryRunConnect) nextVersion(id *string, list func() ([]*int64, error)) (*int64, error) {
	if d.versions == nil {
		d.versions = map[string]int64{}
	}
	key := aws.ToString(id)
	if _, ok := d.versions[key]; !ok {
		var last int64
		if key != "" && !isDryRunID(id) {
			numbers, err := list()
			if err != nil {
				return nil, err
			}
			for _, n := range numbers {
				last = max(last, aws.ToInt64(n))
			}
		}
		d.versions[key] = last
	}
	d.versions[key]++
	return aws.Int64(d.versions[key]), nil
}

func (d *dryRunConnect) CreateContactFlowVersion(ctx context.Context, in *connect.CreateContactFlowVersionInput, _ ...func(*connect.Options)) (*connect.CreateContactFlowVersionOutput, error) {
	n, err := d.nextVersion(in.ContactFlowId, func() ([]*int64, error) {
		cb := ConnectBackup{Svc: d.ConnectAPI, ConnectInstance: types.Instance{Id: in.InstanceId}}
		return cb.flowVersionCalls().versions(ctx, in.ContactFlowId)
	})
	if err != nil {
		return nil, err
	}
	return dryRun(d, "CreateContactFlowVersion", in, &connect.CreateContactFlowVersionOutput{Version: n})
}

func (d *dryRunConnect) CreateContactFlowAlias(_ context.Context, in *connect.CreateContactFlowAliasInput, _ ...func(*connect.Options)) (*connect.CreateContactFlowAliasOutput, error) {
	return dryRun(d, "CreateContactFlowAlias", in, &connect.CreateContactFlowAliasOutput{Id: d.madeID()})
}

func (d *dryRunConnect) UpdateContactFlowAlias(_ context.Context, in *connect.UpdateContactFlowAliasInput, _ ...func(*connect.Options)) (*connect.UpdateContactFlowAliasOutput, error) {
	return dryRun(d, "UpdateContactFlowAlias", in, &connect.UpdateContactFlowAliasOutput{})
}

func (d *dryRunConnect) DescribeContactFlow(ctx context.Context, in *connect.DescribeContactFlowInput, opts ...func(*connect.Options)) (*connect.DescribeContactFlowOutput, error) {
	if c, ok := d.flows[aws.ToString(in.ContactFlowId)]; ok {
		return &connect.DescribeContactFlowOutput{ContactFlow: &types.ContactFlow{Id: in.ContactFlowId, Content: c.content}}, nil
	}
	return d.ConnectAPI.DescribeContactFlow(ctx, in, opts...)
}

func (d *dryRunConnect) ListContactFlowAliases(ctx context.Context, in *connect.ListContactFlowAliasesInput, opts ...func(*connect.Options)) (*connect.ListContactFlowAliasesOutput, error) {
	if isDryRunID(in.ContactFlowId) {
		return &connect.ListContactFlowAliasesOutput{}, nil
	}
	return d.ConnectAPI.ListContactFlowAliases(ctx, in, opts...)
}

func (d *dryRunConnect) ListContactFlowVersions(ctx context.Context, in *connect.ListContactFlowVersionsInput, opts ...func(*connect.Options)) (*connect.ListContactFlowVersionsOutput, error) {
	if isDryRunID(in.ContactFlowId) {
		return &connect.ListContactFlowVersionsOutput{}, nil
	}
	return d.ConnectAPI.ListContactFlowVersions(ctx, in, opts...)
}

func (d *dryRunConnect) CreateContactFlowModuleVersion(ctx context.Context, in *connect.CreateContactFlowModuleVersionInput, _ ...func(*connect.Options)) (*connect.CreateContactFlowModuleVersionOutput, error) {
	n, err := d.nextVersion(in.ContactFlowModuleId, func() ([]*int64, error) {
		cb := ConnectBackup{Svc: d.ConnectAPI, ConnectInstance: types.Instance{Id: in.InstanceId}}
		return cb.flowModuleVersionCalls().versions(ctx, in.ContactFlowModuleId)
	})
	if err != nil {
		return nil, err
	}
	return dryRun(d, "CreateContactFlowModuleVersion", in, &connect.CreateContactFlowModuleVersionOutput{Version: n})
}

func (d *dryRunConnect) CreateContactFlowModuleAlias(_ context.Context, in *connect.CreateContactFlowModuleAliasInput, _ ...func(*connect.Options)) (*connect.CreateContactFlowModuleAliasOutput, error) {
	return dryRun(d, "CreateContactFlowModuleAlias", in, &connect.CreateContactFlowModuleAliasOutput{Id: d.madeID()})
}

func (d *dryRunConnect) UpdateContactFlowModuleAlias(_ context.Context, in *connect.UpdateContactFlowModuleAliasInput, _ ...func(*connect.Options)) (*connect.UpdateContactFlowModuleAliasOutput, error) {
	return dryRun(d, "UpdateContactFlowModuleAlias", in, &connect.UpdateContactFlowModuleAliasOutput{})
}

func (d *dryRunConnect) DescribeContactFlowModule(ctx context.Context, in *connect.DescribeContactFlowModuleInput, opts ...func(*connect.Options)) (*connect.DescribeContactFlowModuleOutput, error) {
	if c, ok := d.flows[aws.ToString(in.ContactFlowModuleId)]; ok {
		return &connect.DescribeContactFlowModuleOutput{ContactFlowModule: &types.ContactFlowModule{Id: in.ContactFlowModuleId, Content: c.content, Settings: c.settings}}, nil
	}
	return d.ConnectAPI.DescribeContactFlowModule(ctx, in, opts...)
}

func (d *dryRunConnect) ListContactFlowModuleAliases(ctx context.Context, in *connect.ListContactFlowModuleAliasesInput, opts ...func(*connect.Options)) (*connect.ListContactFlowModuleAliasesOutput, error) {
	if isDryRunID(in.ContactFlowModuleId) {
		return &connect.ListContactFlowModuleAliasesOutput{}, nil
	}
	return d.ConnectAPI.ListContactFlowModuleAliases(ctx, in, opts...)
}

func (d *dryRunConnect) ListContactFlowModuleVersions(ctx context.Context, in *connect.ListContactFlowModuleVersionsInput, opts ...func(*connect.Options)) (*connect.ListContactFlowModuleVersionsOutput, error) {
	if isDryRunID(in.ContactFlowModuleId) {
		return &connect.ListContactFlowModuleVersionsOutput{}, nil
	}
	return d.ConnectAPI.ListContactFlowModuleVersions(ctx, in, opts...)
}

func (d *dryRunConnect) UpdateTrafficDistribution(_ context.Context, in *connect.UpdateTrafficDistributionInput, _ ...func(*connect.Options)) (*connect.UpdateTrafficDistributionOutput, error) {
	return dryRun(d, "UpdateTrafficDistribution", in, &connect.UpdateTrafficDistributionOutput{})
}

func (d *dryRunConnect) AssociateTrafficDistributionGroupUser(_ context.Context, in *connect.AssociateTrafficDistributionGroupUserInput, _ ...func(*connect.Options)) (*connect.AssociateTrafficDistributionGroupUserOutput, error) {
	return dryRun(d, "AssociateTrafficDistributionGroupUser", in, &connect.AssociateTrafficDistributionGroupUserOutput{})
}

func (d *dryRunConnect) DisassociateTrafficDistributionGroupUser(_ context.Context, in *connect.DisassociateTrafficDistributionGroupUserInput, _ ...func(*connect.Options)) (*connect.DisassociateTrafficDistributionGroupUserOutput, error) {
	return dryRun(d, "DisassociateTrafficDistributionGroupUser", in, &connect.DisassociateTrafficDistributionGroupUserOutput{})
}

// The workspace calls (workspaces_restore.go). A new workspace has no pages or images, and no one can see it

func (d *dryRunConnect) CreateWorkspace(_ context.Context, in *connect.CreateWorkspaceInput, _ ...func(*connect.Options)) (*connect.CreateWorkspaceOutput, error) {
	id := d.madeID()
	return dryRun(d, "CreateWorkspace", in, &connect.CreateWorkspaceOutput{WorkspaceId: id, WorkspaceArn: aws.String("arn:dry-run:" + *id)})
}

func (d *dryRunConnect) UpdateWorkspaceMetadata(_ context.Context, in *connect.UpdateWorkspaceMetadataInput, _ ...func(*connect.Options)) (*connect.UpdateWorkspaceMetadataOutput, error) {
	return dryRun(d, "UpdateWorkspaceMetadata", in, &connect.UpdateWorkspaceMetadataOutput{})
}

func (d *dryRunConnect) UpdateWorkspaceTheme(_ context.Context, in *connect.UpdateWorkspaceThemeInput, _ ...func(*connect.Options)) (*connect.UpdateWorkspaceThemeOutput, error) {
	return dryRun(d, "UpdateWorkspaceTheme", in, &connect.UpdateWorkspaceThemeOutput{})
}

func (d *dryRunConnect) UpdateWorkspaceVisibility(_ context.Context, in *connect.UpdateWorkspaceVisibilityInput, _ ...func(*connect.Options)) (*connect.UpdateWorkspaceVisibilityOutput, error) {
	return dryRun(d, "UpdateWorkspaceVisibility", in, &connect.UpdateWorkspaceVisibilityOutput{})
}

func (d *dryRunConnect) CreateWorkspacePage(_ context.Context, in *connect.CreateWorkspacePageInput, _ ...func(*connect.Options)) (*connect.CreateWorkspacePageOutput, error) {
	return dryRun(d, "CreateWorkspacePage", in, &connect.CreateWorkspacePageOutput{})
}

func (d *dryRunConnect) UpdateWorkspacePage(_ context.Context, in *connect.UpdateWorkspacePageInput, _ ...func(*connect.Options)) (*connect.UpdateWorkspacePageOutput, error) {
	return dryRun(d, "UpdateWorkspacePage", in, &connect.UpdateWorkspacePageOutput{})
}

// ImportWorkspaceMedia prints the image's size, not the image
func (d *dryRunConnect) ImportWorkspaceMedia(_ context.Context, in *connect.ImportWorkspaceMediaInput, _ ...func(*connect.Options)) (*connect.ImportWorkspaceMediaOutput, error) {
	shown := *in
	shown.MediaSource = aws.String(fmt.Sprintf("(%d characters of base64)", len(aws.ToString(in.MediaSource))))
	return dryRun(d, "ImportWorkspaceMedia", &shown, &connect.ImportWorkspaceMediaOutput{})
}

// associated is the answer to a call associating or disassociating arns, had each worked
func associated(arns []string) []types.SuccessfulBatchAssociationSummary {
	var out []types.SuccessfulBatchAssociationSummary
	for _, a := range arns {
		out = append(out, types.SuccessfulBatchAssociationSummary{ResourceArn: aws.String(a)})
	}
	return out
}

func (d *dryRunConnect) AssociateWorkspace(_ context.Context, in *connect.AssociateWorkspaceInput, _ ...func(*connect.Options)) (*connect.AssociateWorkspaceOutput, error) {
	return dryRun(d, "AssociateWorkspace", in, &connect.AssociateWorkspaceOutput{SuccessfulList: associated(in.ResourceArns)})
}

func (d *dryRunConnect) DisassociateWorkspace(_ context.Context, in *connect.DisassociateWorkspaceInput, _ ...func(*connect.Options)) (*connect.DisassociateWorkspaceOutput, error) {
	return dryRun(d, "DisassociateWorkspace", in, &connect.DisassociateWorkspaceOutput{SuccessfulList: associated(in.ResourceArns)})
}

func (d *dryRunConnect) DescribeWorkspace(ctx context.Context, in *connect.DescribeWorkspaceInput, opts ...func(*connect.Options)) (*connect.DescribeWorkspaceOutput, error) {
	if isDryRunID(in.WorkspaceId) {
		return &connect.DescribeWorkspaceOutput{Workspace: &types.Workspace{Id: in.WorkspaceId, Visibility: types.VisibilityNone}}, nil
	}
	return d.ConnectAPI.DescribeWorkspace(ctx, in, opts...)
}

func (d *dryRunConnect) ListWorkspacePages(ctx context.Context, in *connect.ListWorkspacePagesInput, opts ...func(*connect.Options)) (*connect.ListWorkspacePagesOutput, error) {
	if isDryRunID(in.WorkspaceId) {
		return &connect.ListWorkspacePagesOutput{}, nil
	}
	return d.ConnectAPI.ListWorkspacePages(ctx, in, opts...)
}

func (d *dryRunConnect) ListWorkspaceMedia(ctx context.Context, in *connect.ListWorkspaceMediaInput, opts ...func(*connect.Options)) (*connect.ListWorkspaceMediaOutput, error) {
	if isDryRunID(in.WorkspaceId) {
		return &connect.ListWorkspaceMediaOutput{}, nil
	}
	return d.ConnectAPI.ListWorkspaceMedia(ctx, in, opts...)
}

// The calls for custom metrics, test cases and extraction definitions

func (d *dryRunConnect) CreateMetric(_ context.Context, in *connect.CreateMetricInput, _ ...func(*connect.Options)) (*connect.CreateMetricOutput, error) {
	id := d.madeID()
	return dryRun(d, "CreateMetric", in, &connect.CreateMetricOutput{MetricId: id, MetricArn: aws.String("arn:dry-run:" + *id)})
}

func (d *dryRunConnect) UpdateMetricContent(_ context.Context, in *connect.UpdateMetricContentInput, _ ...func(*connect.Options)) (*connect.UpdateMetricContentOutput, error) {
	return dryRun(d, "UpdateMetricContent", in, &connect.UpdateMetricContentOutput{})
}

func (d *dryRunConnect) UpdateMetricMetadata(_ context.Context, in *connect.UpdateMetricMetadataInput, _ ...func(*connect.Options)) (*connect.UpdateMetricMetadataOutput, error) {
	return dryRun(d, "UpdateMetricMetadata", in, &connect.UpdateMetricMetadataOutput{})
}

func (d *dryRunConnect) CreateTestCase(_ context.Context, in *connect.CreateTestCaseInput, _ ...func(*connect.Options)) (*connect.CreateTestCaseOutput, error) {
	shown := *in
	shown.EntryPoint, shown.Content = redactEntryPoint(in.EntryPoint), redactNumbers(in.Content)
	shown.InitializationData = redactNumbers(in.InitializationData)
	shown.SyntheticCustomerConfiguration = redactSynthetic(in.SyntheticCustomerConfiguration)
	id := d.madeID()
	return dryRun(d, "CreateTestCase", &shown, &connect.CreateTestCaseOutput{TestCaseId: id, TestCaseArn: aws.String("arn:dry-run:" + *id)})
}

func (d *dryRunConnect) UpdateTestCase(_ context.Context, in *connect.UpdateTestCaseInput, _ ...func(*connect.Options)) (*connect.UpdateTestCaseOutput, error) {
	shown := *in
	shown.EntryPoint, shown.Content = redactEntryPoint(in.EntryPoint), redactNumbers(in.Content)
	shown.InitializationData = redactNumbers(in.InitializationData)
	shown.SyntheticCustomerConfiguration = redactSynthetic(in.SyntheticCustomerConfiguration)
	return dryRun(d, "UpdateTestCase", &shown, &connect.UpdateTestCaseOutput{})
}

func (d *dryRunConnect) CreateExtractionDefinition(_ context.Context, in *connect.CreateExtractionDefinitionInput, _ ...func(*connect.Options)) (*connect.CreateExtractionDefinitionOutput, error) {
	id := d.madeID()
	return dryRun(d, "CreateExtractionDefinition", in, &connect.CreateExtractionDefinitionOutput{ExtractionDefinitionId: id, ExtractionDefinitionArn: aws.String("arn:dry-run:" + *id)})
}

func (d *dryRunConnect) UpdateExtractionDefinition(_ context.Context, in *connect.UpdateExtractionDefinitionInput, _ ...func(*connect.Options)) (*connect.UpdateExtractionDefinitionOutput, error) {
	return dryRun(d, "UpdateExtractionDefinition", in, &connect.UpdateExtractionDefinitionOutput{})
}

// The data table and notification calls

func (d *dryRunConnect) CreateDataTable(_ context.Context, in *connect.CreateDataTableInput, _ ...func(*connect.Options)) (*connect.CreateDataTableOutput, error) {
	id := d.madeID()
	return dryRun(d, "CreateDataTable", in, &connect.CreateDataTableOutput{Id: id, Arn: aws.String("arn:dry-run:" + *id)})
}

func (d *dryRunConnect) UpdateDataTableMetadata(_ context.Context, in *connect.UpdateDataTableMetadataInput, _ ...func(*connect.Options)) (*connect.UpdateDataTableMetadataOutput, error) {
	return dryRun(d, "UpdateDataTableMetadata", in, &connect.UpdateDataTableMetadataOutput{})
}

func (d *dryRunConnect) CreateDataTableAttribute(_ context.Context, in *connect.CreateDataTableAttributeInput, _ ...func(*connect.Options)) (*connect.CreateDataTableAttributeOutput, error) {
	return dryRun(d, "CreateDataTableAttribute", in, &connect.CreateDataTableAttributeOutput{Name: in.Name, AttributeId: d.madeID()})
}

func (d *dryRunConnect) UpdateDataTableAttribute(_ context.Context, in *connect.UpdateDataTableAttributeInput, _ ...func(*connect.Options)) (*connect.UpdateDataTableAttributeOutput, error) {
	return dryRun(d, "UpdateDataTableAttribute", in, &connect.UpdateDataTableAttributeOutput{Name: in.Name})
}

// shownValues is a data table values call as a dry run prints it: how many values, never one of them, as they may hold
// personal data
type shownValues struct {
	InstanceId, DataTableId *string
	Values                  string
}

func showValues(instance, table *string, values []types.DataTableValue) *shownValues {
	return &shownValues{instance, table, fmt.Sprintf("(%d, not shown)", len(values))}
}

func (d *dryRunConnect) BatchCreateDataTableValue(_ context.Context, in *connect.BatchCreateDataTableValueInput, _ ...func(*connect.Options)) (*connect.BatchCreateDataTableValueOutput, error) {
	out := &connect.BatchCreateDataTableValueOutput{}
	for _, v := range in.Values {
		out.Successful = append(out.Successful, types.BatchCreateDataTableValueSuccessResult{AttributeName: v.AttributeName,
			PrimaryValues: v.PrimaryValues})
	}
	return dryRun(d, "BatchCreateDataTableValue", showValues(in.InstanceId, in.DataTableId, in.Values), out)
}

func (d *dryRunConnect) BatchUpdateDataTableValue(_ context.Context, in *connect.BatchUpdateDataTableValueInput, _ ...func(*connect.Options)) (*connect.BatchUpdateDataTableValueOutput, error) {
	out := &connect.BatchUpdateDataTableValueOutput{}
	for _, v := range in.Values {
		out.Successful = append(out.Successful, types.BatchUpdateDataTableValueSuccessResult{AttributeName: v.AttributeName,
			PrimaryValues: v.PrimaryValues})
	}
	return dryRun(d, "BatchUpdateDataTableValue", showValues(in.InstanceId, in.DataTableId, in.Values), out)
}

func (d *dryRunConnect) DescribeDataTable(ctx context.Context, in *connect.DescribeDataTableInput, opts ...func(*connect.Options)) (*connect.DescribeDataTableOutput, error) {
	if isDryRunID(in.DataTableId) {
		return &connect.DescribeDataTableOutput{DataTable: &types.DataTable{Id: in.DataTableId}}, nil
	}
	return d.ConnectAPI.DescribeDataTable(ctx, in, opts...)
}

func (d *dryRunConnect) ListDataTableAttributes(ctx context.Context, in *connect.ListDataTableAttributesInput, opts ...func(*connect.Options)) (*connect.ListDataTableAttributesOutput, error) {
	if isDryRunID(in.DataTableId) {
		return &connect.ListDataTableAttributesOutput{}, nil
	}
	return d.ConnectAPI.ListDataTableAttributes(ctx, in, opts...)
}

func (d *dryRunConnect) ListDataTableValues(ctx context.Context, in *connect.ListDataTableValuesInput, opts ...func(*connect.Options)) (*connect.ListDataTableValuesOutput, error) {
	if isDryRunID(in.DataTableId) {
		return &connect.ListDataTableValuesOutput{}, nil
	}
	return d.ConnectAPI.ListDataTableValues(ctx, in, opts...)
}

func (d *dryRunConnect) CreateNotification(_ context.Context, in *connect.CreateNotificationInput, _ ...func(*connect.Options)) (*connect.CreateNotificationOutput, error) {
	id := d.madeID()
	return dryRun(d, "CreateNotification", in, &connect.CreateNotificationOutput{NotificationId: id, NotificationArn: aws.String("arn:dry-run:" + *id)})
}

func (d *dryRunConnect) UpdateNotificationContent(_ context.Context, in *connect.UpdateNotificationContentInput, _ ...func(*connect.Options)) (*connect.UpdateNotificationContentOutput, error) {
	return dryRun(d, "UpdateNotificationContent", in, &connect.UpdateNotificationContentOutput{})
}
