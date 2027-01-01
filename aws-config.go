package connect_backup

import (
	"context"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/ratelimit"
	"github.com/aws/aws-sdk-go-v2/aws/retry"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/lexmodelsv2"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// Retries as aws-sdk-go v1 made them: 30 retries after the first attempt, backing off to at most 300 seconds. Connect's
// API limits are low and a backup makes a call per item, so throttling is retried as long as v1 did, with no client-side
// retry quota to run out.
const (
	maxAttempts = 31
	maxBackoff  = 300 * time.Second
)

// LoadAWSConfig loads the AWS configuration from the environment and the shared config and credentials files, with
// profile and region when they're given
func LoadAWSConfig(ctx context.Context, profile string, region string) (aws.Config, error) {
	opts := []func(*config.LoadOptions) error{
		config.WithRetryer(func() aws.Retryer {
			return retry.NewStandard(func(o *retry.StandardOptions) {
				o.MaxAttempts = maxAttempts
				o.MaxBackoff = maxBackoff
				o.RateLimiter = ratelimit.None
			})
		}),
	}
	if profile != "" {
		opts = append(opts, config.WithSharedConfigProfile(profile))
	}
	if region != "" {
		opts = append(opts, config.WithRegion(region))
	}
	return config.LoadDefaultConfig(ctx, opts...)
}

// ConnectAPI is the Connect calls connect-backup makes. *connect.Client is one; tests use a fake.
type ConnectAPI interface {
	// Backup
	ListInstances(context.Context, *connect.ListInstancesInput, ...func(*connect.Options)) (*connect.ListInstancesOutput, error)
	DescribeInstance(context.Context, *connect.DescribeInstanceInput, ...func(*connect.Options)) (*connect.DescribeInstanceOutput, error)
	ListInstanceAttributes(context.Context, *connect.ListInstanceAttributesInput, ...func(*connect.Options)) (*connect.ListInstanceAttributesOutput, error)
	ListLambdaFunctions(context.Context, *connect.ListLambdaFunctionsInput, ...func(*connect.Options)) (*connect.ListLambdaFunctionsOutput, error)
	ListLexBots(context.Context, *connect.ListLexBotsInput, ...func(*connect.Options)) (*connect.ListLexBotsOutput, error)
	ListBots(context.Context, *connect.ListBotsInput, ...func(*connect.Options)) (*connect.ListBotsOutput, error)
	ListPrompts(context.Context, *connect.ListPromptsInput, ...func(*connect.Options)) (*connect.ListPromptsOutput, error)
	DescribePrompt(context.Context, *connect.DescribePromptInput, ...func(*connect.Options)) (*connect.DescribePromptOutput, error)
	GetPromptFile(context.Context, *connect.GetPromptFileInput, ...func(*connect.Options)) (*connect.GetPromptFileOutput, error)
	ListHoursOfOperations(context.Context, *connect.ListHoursOfOperationsInput, ...func(*connect.Options)) (*connect.ListHoursOfOperationsOutput, error)
	DescribeHoursOfOperation(context.Context, *connect.DescribeHoursOfOperationInput, ...func(*connect.Options)) (*connect.DescribeHoursOfOperationOutput, error)
	ListHoursOfOperationOverrides(context.Context, *connect.ListHoursOfOperationOverridesInput, ...func(*connect.Options)) (*connect.ListHoursOfOperationOverridesOutput, error)
	ListChildHoursOfOperations(context.Context, *connect.ListChildHoursOfOperationsInput, ...func(*connect.Options)) (*connect.ListChildHoursOfOperationsOutput, error)
	ListQuickConnects(context.Context, *connect.ListQuickConnectsInput, ...func(*connect.Options)) (*connect.ListQuickConnectsOutput, error)
	DescribeQuickConnect(context.Context, *connect.DescribeQuickConnectInput, ...func(*connect.Options)) (*connect.DescribeQuickConnectOutput, error)
	ListContactFlows(context.Context, *connect.ListContactFlowsInput, ...func(*connect.Options)) (*connect.ListContactFlowsOutput, error)
	SearchContactFlows(context.Context, *connect.SearchContactFlowsInput, ...func(*connect.Options)) (*connect.SearchContactFlowsOutput, error)
	DescribeContactFlow(context.Context, *connect.DescribeContactFlowInput, ...func(*connect.Options)) (*connect.DescribeContactFlowOutput, error)
	ListContactFlowAliases(context.Context, *connect.ListContactFlowAliasesInput, ...func(*connect.Options)) (*connect.ListContactFlowAliasesOutput, error)
	ListContactFlowVersions(context.Context, *connect.ListContactFlowVersionsInput, ...func(*connect.Options)) (*connect.ListContactFlowVersionsOutput, error)
	ListContactFlowModuleAliases(context.Context, *connect.ListContactFlowModuleAliasesInput, ...func(*connect.Options)) (*connect.ListContactFlowModuleAliasesOutput, error)
	ListContactFlowModuleVersions(context.Context, *connect.ListContactFlowModuleVersionsInput, ...func(*connect.Options)) (*connect.ListContactFlowModuleVersionsOutput, error)
	ListContactFlowModules(context.Context, *connect.ListContactFlowModulesInput, ...func(*connect.Options)) (*connect.ListContactFlowModulesOutput, error)
	DescribeContactFlowModule(context.Context, *connect.DescribeContactFlowModuleInput, ...func(*connect.Options)) (*connect.DescribeContactFlowModuleOutput, error)
	ListUsers(context.Context, *connect.ListUsersInput, ...func(*connect.Options)) (*connect.ListUsersOutput, error)
	DescribeUser(context.Context, *connect.DescribeUserInput, ...func(*connect.Options)) (*connect.DescribeUserOutput, error)
	ListRoutingProfiles(context.Context, *connect.ListRoutingProfilesInput, ...func(*connect.Options)) (*connect.ListRoutingProfilesOutput, error)
	DescribeRoutingProfile(context.Context, *connect.DescribeRoutingProfileInput, ...func(*connect.Options)) (*connect.DescribeRoutingProfileOutput, error)
	ListRoutingProfileQueues(context.Context, *connect.ListRoutingProfileQueuesInput, ...func(*connect.Options)) (*connect.ListRoutingProfileQueuesOutput, error)
	ListUserHierarchyGroups(context.Context, *connect.ListUserHierarchyGroupsInput, ...func(*connect.Options)) (*connect.ListUserHierarchyGroupsOutput, error)
	DescribeUserHierarchyGroup(context.Context, *connect.DescribeUserHierarchyGroupInput, ...func(*connect.Options)) (*connect.DescribeUserHierarchyGroupOutput, error)
	DescribeUserHierarchyStructure(context.Context, *connect.DescribeUserHierarchyStructureInput, ...func(*connect.Options)) (*connect.DescribeUserHierarchyStructureOutput, error)
	ListQueues(context.Context, *connect.ListQueuesInput, ...func(*connect.Options)) (*connect.ListQueuesOutput, error)
	DescribeQueue(context.Context, *connect.DescribeQueueInput, ...func(*connect.Options)) (*connect.DescribeQueueOutput, error)
	ListQueueQuickConnects(context.Context, *connect.ListQueueQuickConnectsInput, ...func(*connect.Options)) (*connect.ListQueueQuickConnectsOutput, error)
	ListSecurityProfiles(context.Context, *connect.ListSecurityProfilesInput, ...func(*connect.Options)) (*connect.ListSecurityProfilesOutput, error)
	DescribeSecurityProfile(context.Context, *connect.DescribeSecurityProfileInput, ...func(*connect.Options)) (*connect.DescribeSecurityProfileOutput, error)
	ListSecurityProfilePermissions(context.Context, *connect.ListSecurityProfilePermissionsInput, ...func(*connect.Options)) (*connect.ListSecurityProfilePermissionsOutput, error)
	ListSecurityProfileApplications(context.Context, *connect.ListSecurityProfileApplicationsInput, ...func(*connect.Options)) (*connect.ListSecurityProfileApplicationsOutput, error)
	ListSecurityProfileFlowModules(context.Context, *connect.ListSecurityProfileFlowModulesInput, ...func(*connect.Options)) (*connect.ListSecurityProfileFlowModulesOutput, error)
	ListSecurityProfileAIAgents(context.Context, *connect.ListSecurityProfileAIAgentsInput, ...func(*connect.Options)) (*connect.ListSecurityProfileAIAgentsOutput, error)
	ListAgentStatuses(context.Context, *connect.ListAgentStatusesInput, ...func(*connect.Options)) (*connect.ListAgentStatusesOutput, error)
	DescribeAgentStatus(context.Context, *connect.DescribeAgentStatusInput, ...func(*connect.Options)) (*connect.DescribeAgentStatusOutput, error)
	ListPhoneNumbersV2(context.Context, *connect.ListPhoneNumbersV2Input, ...func(*connect.Options)) (*connect.ListPhoneNumbersV2Output, error)
	DescribePhoneNumber(context.Context, *connect.DescribePhoneNumberInput, ...func(*connect.Options)) (*connect.DescribePhoneNumberOutput, error)
	ListPredefinedAttributes(context.Context, *connect.ListPredefinedAttributesInput, ...func(*connect.Options)) (*connect.ListPredefinedAttributesOutput, error)
	DescribePredefinedAttribute(context.Context, *connect.DescribePredefinedAttributeInput, ...func(*connect.Options)) (*connect.DescribePredefinedAttributeOutput, error)
	ListUserProficiencies(context.Context, *connect.ListUserProficienciesInput, ...func(*connect.Options)) (*connect.ListUserProficienciesOutput, error)
	ListRoutingProfileManualAssignmentQueues(context.Context, *connect.ListRoutingProfileManualAssignmentQueuesInput, ...func(*connect.Options)) (*connect.ListRoutingProfileManualAssignmentQueuesOutput, error)
	ListTaskTemplates(context.Context, *connect.ListTaskTemplatesInput, ...func(*connect.Options)) (*connect.ListTaskTemplatesOutput, error)
	GetTaskTemplate(context.Context, *connect.GetTaskTemplateInput, ...func(*connect.Options)) (*connect.GetTaskTemplateOutput, error)
	ListViews(context.Context, *connect.ListViewsInput, ...func(*connect.Options)) (*connect.ListViewsOutput, error)
	DescribeView(context.Context, *connect.DescribeViewInput, ...func(*connect.Options)) (*connect.DescribeViewOutput, error)
	ListViewVersions(context.Context, *connect.ListViewVersionsInput, ...func(*connect.Options)) (*connect.ListViewVersionsOutput, error)
	CreateTaskTemplate(context.Context, *connect.CreateTaskTemplateInput, ...func(*connect.Options)) (*connect.CreateTaskTemplateOutput, error)
	UpdateTaskTemplate(context.Context, *connect.UpdateTaskTemplateInput, ...func(*connect.Options)) (*connect.UpdateTaskTemplateOutput, error)
	CreateView(context.Context, *connect.CreateViewInput, ...func(*connect.Options)) (*connect.CreateViewOutput, error)
	UpdateViewContent(context.Context, *connect.UpdateViewContentInput, ...func(*connect.Options)) (*connect.UpdateViewContentOutput, error)
	UpdateViewMetadata(context.Context, *connect.UpdateViewMetadataInput, ...func(*connect.Options)) (*connect.UpdateViewMetadataOutput, error)
	ListRules(context.Context, *connect.ListRulesInput, ...func(*connect.Options)) (*connect.ListRulesOutput, error)
	DescribeRule(context.Context, *connect.DescribeRuleInput, ...func(*connect.Options)) (*connect.DescribeRuleOutput, error)
	ListEvaluationForms(context.Context, *connect.ListEvaluationFormsInput, ...func(*connect.Options)) (*connect.ListEvaluationFormsOutput, error)
	DescribeEvaluationForm(context.Context, *connect.DescribeEvaluationFormInput, ...func(*connect.Options)) (*connect.DescribeEvaluationFormOutput, error)
	CreateRule(context.Context, *connect.CreateRuleInput, ...func(*connect.Options)) (*connect.CreateRuleOutput, error)
	UpdateRule(context.Context, *connect.UpdateRuleInput, ...func(*connect.Options)) (*connect.UpdateRuleOutput, error)
	CreateEvaluationForm(context.Context, *connect.CreateEvaluationFormInput, ...func(*connect.Options)) (*connect.CreateEvaluationFormOutput, error)
	UpdateEvaluationForm(context.Context, *connect.UpdateEvaluationFormInput, ...func(*connect.Options)) (*connect.UpdateEvaluationFormOutput, error)
	ActivateEvaluationForm(context.Context, *connect.ActivateEvaluationFormInput, ...func(*connect.Options)) (*connect.ActivateEvaluationFormOutput, error)
	ListFlowAssociations(context.Context, *connect.ListFlowAssociationsInput, ...func(*connect.Options)) (*connect.ListFlowAssociationsOutput, error)
	ListInstanceStorageConfigs(context.Context, *connect.ListInstanceStorageConfigsInput, ...func(*connect.Options)) (*connect.ListInstanceStorageConfigsOutput, error)
	ListApprovedOrigins(context.Context, *connect.ListApprovedOriginsInput, ...func(*connect.Options)) (*connect.ListApprovedOriginsOutput, error)
	ListSecurityKeys(context.Context, *connect.ListSecurityKeysInput, ...func(*connect.Options)) (*connect.ListSecurityKeysOutput, error)
	ListIntegrationAssociations(context.Context, *connect.ListIntegrationAssociationsInput, ...func(*connect.Options)) (*connect.ListIntegrationAssociationsOutput, error)
	ListUseCases(context.Context, *connect.ListUseCasesInput, ...func(*connect.Options)) (*connect.ListUseCasesOutput, error)
	ListAuthenticationProfiles(context.Context, *connect.ListAuthenticationProfilesInput, ...func(*connect.Options)) (*connect.ListAuthenticationProfilesOutput, error)
	DescribeAuthenticationProfile(context.Context, *connect.DescribeAuthenticationProfileInput, ...func(*connect.Options)) (*connect.DescribeAuthenticationProfileOutput, error)
	SearchEmailAddresses(context.Context, *connect.SearchEmailAddressesInput, ...func(*connect.Options)) (*connect.SearchEmailAddressesOutput, error)
	DescribeEmailAddress(context.Context, *connect.DescribeEmailAddressInput, ...func(*connect.Options)) (*connect.DescribeEmailAddressOutput, error)
	ListQueueEmailAddresses(context.Context, *connect.ListQueueEmailAddressesInput, ...func(*connect.Options)) (*connect.ListQueueEmailAddressesOutput, error)
	CreateEmailAddress(context.Context, *connect.CreateEmailAddressInput, ...func(*connect.Options)) (*connect.CreateEmailAddressOutput, error)
	UpdateEmailAddressMetadata(context.Context, *connect.UpdateEmailAddressMetadataInput, ...func(*connect.Options)) (*connect.UpdateEmailAddressMetadataOutput, error)
	AssociateEmailAddressAlias(context.Context, *connect.AssociateEmailAddressAliasInput, ...func(*connect.Options)) (*connect.AssociateEmailAddressAliasOutput, error)
	AssociateQueueEmailAddresses(context.Context, *connect.AssociateQueueEmailAddressesInput, ...func(*connect.Options)) (*connect.AssociateQueueEmailAddressesOutput, error)
	UpdateQueueOutboundEmailConfig(context.Context, *connect.UpdateQueueOutboundEmailConfigInput, ...func(*connect.Options)) (*connect.UpdateQueueOutboundEmailConfigOutput, error)
	ListAttachedFilesConfigurations(context.Context, *connect.ListAttachedFilesConfigurationsInput, ...func(*connect.Options)) (*connect.ListAttachedFilesConfigurationsOutput, error)
	SearchVocabularies(context.Context, *connect.SearchVocabulariesInput, ...func(*connect.Options)) (*connect.SearchVocabulariesOutput, error)
	DescribeVocabulary(context.Context, *connect.DescribeVocabularyInput, ...func(*connect.Options)) (*connect.DescribeVocabularyOutput, error)
	ListDefaultVocabularies(context.Context, *connect.ListDefaultVocabulariesInput, ...func(*connect.Options)) (*connect.ListDefaultVocabulariesOutput, error)
	CreateVocabulary(context.Context, *connect.CreateVocabularyInput, ...func(*connect.Options)) (*connect.CreateVocabularyOutput, error)
	AssociateDefaultVocabulary(context.Context, *connect.AssociateDefaultVocabularyInput, ...func(*connect.Options)) (*connect.AssociateDefaultVocabularyOutput, error)

	ListTrafficDistributionGroups(context.Context, *connect.ListTrafficDistributionGroupsInput, ...func(*connect.Options)) (*connect.ListTrafficDistributionGroupsOutput, error)
	DescribeTrafficDistributionGroup(context.Context, *connect.DescribeTrafficDistributionGroupInput, ...func(*connect.Options)) (*connect.DescribeTrafficDistributionGroupOutput, error)
	GetTrafficDistribution(context.Context, *connect.GetTrafficDistributionInput, ...func(*connect.Options)) (*connect.GetTrafficDistributionOutput, error)
	ListTrafficDistributionGroupUsers(context.Context, *connect.ListTrafficDistributionGroupUsersInput, ...func(*connect.Options)) (*connect.ListTrafficDistributionGroupUsersOutput, error)
	GetCrossRegionRouting(context.Context, *connect.GetCrossRegionRoutingInput, ...func(*connect.Options)) (*connect.GetCrossRegionRoutingOutput, error)

	ListDataTables(context.Context, *connect.ListDataTablesInput, ...func(*connect.Options)) (*connect.ListDataTablesOutput, error)
	DescribeDataTable(context.Context, *connect.DescribeDataTableInput, ...func(*connect.Options)) (*connect.DescribeDataTableOutput, error)
	ListDataTableAttributes(context.Context, *connect.ListDataTableAttributesInput, ...func(*connect.Options)) (*connect.ListDataTableAttributesOutput, error)
	ListDataTablePrimaryValues(context.Context, *connect.ListDataTablePrimaryValuesInput, ...func(*connect.Options)) (*connect.ListDataTablePrimaryValuesOutput, error)
	ListDataTableValues(context.Context, *connect.ListDataTableValuesInput, ...func(*connect.Options)) (*connect.ListDataTableValuesOutput, error)
	ListMetrics(context.Context, *connect.ListMetricsInput, ...func(*connect.Options)) (*connect.ListMetricsOutput, error)
	DescribeMetric(context.Context, *connect.DescribeMetricInput, ...func(*connect.Options)) (*connect.DescribeMetricOutput, error)
	ListNotifications(context.Context, *connect.ListNotificationsInput, ...func(*connect.Options)) (*connect.ListNotificationsOutput, error)
	DescribeNotification(context.Context, *connect.DescribeNotificationInput, ...func(*connect.Options)) (*connect.DescribeNotificationOutput, error)
	ListWorkspaces(context.Context, *connect.ListWorkspacesInput, ...func(*connect.Options)) (*connect.ListWorkspacesOutput, error)
	DescribeWorkspace(context.Context, *connect.DescribeWorkspaceInput, ...func(*connect.Options)) (*connect.DescribeWorkspaceOutput, error)
	ListWorkspacePages(context.Context, *connect.ListWorkspacePagesInput, ...func(*connect.Options)) (*connect.ListWorkspacePagesOutput, error)
	ListWorkspaceMedia(context.Context, *connect.ListWorkspaceMediaInput, ...func(*connect.Options)) (*connect.ListWorkspaceMediaOutput, error)
	SearchWorkspaceAssociations(context.Context, *connect.SearchWorkspaceAssociationsInput, ...func(*connect.Options)) (*connect.SearchWorkspaceAssociationsOutput, error)
	ListTestCases(context.Context, *connect.ListTestCasesInput, ...func(*connect.Options)) (*connect.ListTestCasesOutput, error)
	DescribeTestCase(context.Context, *connect.DescribeTestCaseInput, ...func(*connect.Options)) (*connect.DescribeTestCaseOutput, error)
	ListExtractionDefinitions(context.Context, *connect.ListExtractionDefinitionsInput, ...func(*connect.Options)) (*connect.ListExtractionDefinitionsOutput, error)
	DescribeExtractionDefinition(context.Context, *connect.DescribeExtractionDefinitionInput, ...func(*connect.Options)) (*connect.DescribeExtractionDefinitionOutput, error)

	// rename-flows
	UpdateContactFlowName(context.Context, *connect.UpdateContactFlowNameInput, ...func(*connect.Options)) (*connect.UpdateContactFlowNameOutput, error)

	// Restore
	TagResource(context.Context, *connect.TagResourceInput, ...func(*connect.Options)) (*connect.TagResourceOutput, error)
	UpdateContactFlowContent(context.Context, *connect.UpdateContactFlowContentInput, ...func(*connect.Options)) (*connect.UpdateContactFlowContentOutput, error)
	UpdateContactFlowMetadata(context.Context, *connect.UpdateContactFlowMetadataInput, ...func(*connect.Options)) (*connect.UpdateContactFlowMetadataOutput, error)
	CreateContactFlow(context.Context, *connect.CreateContactFlowInput, ...func(*connect.Options)) (*connect.CreateContactFlowOutput, error)
	CreateContactFlowVersion(context.Context, *connect.CreateContactFlowVersionInput, ...func(*connect.Options)) (*connect.CreateContactFlowVersionOutput, error)
	CreateContactFlowAlias(context.Context, *connect.CreateContactFlowAliasInput, ...func(*connect.Options)) (*connect.CreateContactFlowAliasOutput, error)
	UpdateContactFlowAlias(context.Context, *connect.UpdateContactFlowAliasInput, ...func(*connect.Options)) (*connect.UpdateContactFlowAliasOutput, error)
	CreateContactFlowModuleVersion(context.Context, *connect.CreateContactFlowModuleVersionInput, ...func(*connect.Options)) (*connect.CreateContactFlowModuleVersionOutput, error)
	CreateContactFlowModuleAlias(context.Context, *connect.CreateContactFlowModuleAliasInput, ...func(*connect.Options)) (*connect.CreateContactFlowModuleAliasOutput, error)
	UpdateContactFlowModuleAlias(context.Context, *connect.UpdateContactFlowModuleAliasInput, ...func(*connect.Options)) (*connect.UpdateContactFlowModuleAliasOutput, error)
	UpdateContactFlowModuleContent(context.Context, *connect.UpdateContactFlowModuleContentInput, ...func(*connect.Options)) (*connect.UpdateContactFlowModuleContentOutput, error)
	UpdateContactFlowModuleMetadata(context.Context, *connect.UpdateContactFlowModuleMetadataInput, ...func(*connect.Options)) (*connect.UpdateContactFlowModuleMetadataOutput, error)
	CreateContactFlowModule(context.Context, *connect.CreateContactFlowModuleInput, ...func(*connect.Options)) (*connect.CreateContactFlowModuleOutput, error)
	CreateUser(context.Context, *connect.CreateUserInput, ...func(*connect.Options)) (*connect.CreateUserOutput, error)
	UpdateUserIdentityInfo(context.Context, *connect.UpdateUserIdentityInfoInput, ...func(*connect.Options)) (*connect.UpdateUserIdentityInfoOutput, error)
	UpdateUserSecurityProfiles(context.Context, *connect.UpdateUserSecurityProfilesInput, ...func(*connect.Options)) (*connect.UpdateUserSecurityProfilesOutput, error)
	UpdateUserConfig(context.Context, *connect.UpdateUserConfigInput, ...func(*connect.Options)) (*connect.UpdateUserConfigOutput, error)
	UpdateUserPhoneConfig(context.Context, *connect.UpdateUserPhoneConfigInput, ...func(*connect.Options)) (*connect.UpdateUserPhoneConfigOutput, error)
	UpdateUserRoutingProfile(context.Context, *connect.UpdateUserRoutingProfileInput, ...func(*connect.Options)) (*connect.UpdateUserRoutingProfileOutput, error)
	UpdateUserHierarchy(context.Context, *connect.UpdateUserHierarchyInput, ...func(*connect.Options)) (*connect.UpdateUserHierarchyOutput, error)
	UpdateUserHierarchyStructure(context.Context, *connect.UpdateUserHierarchyStructureInput, ...func(*connect.Options)) (*connect.UpdateUserHierarchyStructureOutput, error)
	UpdateUserHierarchyGroupName(context.Context, *connect.UpdateUserHierarchyGroupNameInput, ...func(*connect.Options)) (*connect.UpdateUserHierarchyGroupNameOutput, error)
	CreateUserHierarchyGroup(context.Context, *connect.CreateUserHierarchyGroupInput, ...func(*connect.Options)) (*connect.CreateUserHierarchyGroupOutput, error)
	CreateRoutingProfile(context.Context, *connect.CreateRoutingProfileInput, ...func(*connect.Options)) (*connect.CreateRoutingProfileOutput, error)
	UpdateRoutingProfileName(context.Context, *connect.UpdateRoutingProfileNameInput, ...func(*connect.Options)) (*connect.UpdateRoutingProfileNameOutput, error)
	UpdateRoutingProfileConcurrency(context.Context, *connect.UpdateRoutingProfileConcurrencyInput, ...func(*connect.Options)) (*connect.UpdateRoutingProfileConcurrencyOutput, error)
	UpdateRoutingProfileDefaultOutboundQueue(context.Context, *connect.UpdateRoutingProfileDefaultOutboundQueueInput, ...func(*connect.Options)) (*connect.UpdateRoutingProfileDefaultOutboundQueueOutput, error)
	AssociateRoutingProfileQueues(context.Context, *connect.AssociateRoutingProfileQueuesInput, ...func(*connect.Options)) (*connect.AssociateRoutingProfileQueuesOutput, error)
	UpdateRoutingProfileQueues(context.Context, *connect.UpdateRoutingProfileQueuesInput, ...func(*connect.Options)) (*connect.UpdateRoutingProfileQueuesOutput, error)
	CreateQueue(context.Context, *connect.CreateQueueInput, ...func(*connect.Options)) (*connect.CreateQueueOutput, error)
	UpdateQueueName(context.Context, *connect.UpdateQueueNameInput, ...func(*connect.Options)) (*connect.UpdateQueueNameOutput, error)
	UpdateQueueHoursOfOperation(context.Context, *connect.UpdateQueueHoursOfOperationInput, ...func(*connect.Options)) (*connect.UpdateQueueHoursOfOperationOutput, error)
	UpdateQueueMaxContacts(context.Context, *connect.UpdateQueueMaxContactsInput, ...func(*connect.Options)) (*connect.UpdateQueueMaxContactsOutput, error)
	UpdateQueueOutboundCallerConfig(context.Context, *connect.UpdateQueueOutboundCallerConfigInput, ...func(*connect.Options)) (*connect.UpdateQueueOutboundCallerConfigOutput, error)
	UpdateQueueStatus(context.Context, *connect.UpdateQueueStatusInput, ...func(*connect.Options)) (*connect.UpdateQueueStatusOutput, error)
	AssociateQueueQuickConnects(context.Context, *connect.AssociateQueueQuickConnectsInput, ...func(*connect.Options)) (*connect.AssociateQueueQuickConnectsOutput, error)
	DisassociateQueueQuickConnects(context.Context, *connect.DisassociateQueueQuickConnectsInput, ...func(*connect.Options)) (*connect.DisassociateQueueQuickConnectsOutput, error)
	UpdatePhoneNumberMetadata(context.Context, *connect.UpdatePhoneNumberMetadataInput, ...func(*connect.Options)) (*connect.UpdatePhoneNumberMetadataOutput, error)
	AssociatePhoneNumberContactFlow(context.Context, *connect.AssociatePhoneNumberContactFlowInput, ...func(*connect.Options)) (*connect.AssociatePhoneNumberContactFlowOutput, error)
	CreateQuickConnect(context.Context, *connect.CreateQuickConnectInput, ...func(*connect.Options)) (*connect.CreateQuickConnectOutput, error)
	UpdateQuickConnectName(context.Context, *connect.UpdateQuickConnectNameInput, ...func(*connect.Options)) (*connect.UpdateQuickConnectNameOutput, error)
	UpdateQuickConnectConfig(context.Context, *connect.UpdateQuickConnectConfigInput, ...func(*connect.Options)) (*connect.UpdateQuickConnectConfigOutput, error)
	CreateHoursOfOperation(context.Context, *connect.CreateHoursOfOperationInput, ...func(*connect.Options)) (*connect.CreateHoursOfOperationOutput, error)
	UpdateHoursOfOperation(context.Context, *connect.UpdateHoursOfOperationInput, ...func(*connect.Options)) (*connect.UpdateHoursOfOperationOutput, error)
	CreateHoursOfOperationOverride(context.Context, *connect.CreateHoursOfOperationOverrideInput, ...func(*connect.Options)) (*connect.CreateHoursOfOperationOverrideOutput, error)
	UpdateHoursOfOperationOverride(context.Context, *connect.UpdateHoursOfOperationOverrideInput, ...func(*connect.Options)) (*connect.UpdateHoursOfOperationOverrideOutput, error)
	DeleteHoursOfOperationOverride(context.Context, *connect.DeleteHoursOfOperationOverrideInput, ...func(*connect.Options)) (*connect.DeleteHoursOfOperationOverrideOutput, error)
	AssociateHoursOfOperations(context.Context, *connect.AssociateHoursOfOperationsInput, ...func(*connect.Options)) (*connect.AssociateHoursOfOperationsOutput, error)
	DisassociateHoursOfOperations(context.Context, *connect.DisassociateHoursOfOperationsInput, ...func(*connect.Options)) (*connect.DisassociateHoursOfOperationsOutput, error)
	AssociateLambdaFunction(context.Context, *connect.AssociateLambdaFunctionInput, ...func(*connect.Options)) (*connect.AssociateLambdaFunctionOutput, error)
	DisassociateLambdaFunction(context.Context, *connect.DisassociateLambdaFunctionInput, ...func(*connect.Options)) (*connect.DisassociateLambdaFunctionOutput, error)
	AssociateLexBot(context.Context, *connect.AssociateLexBotInput, ...func(*connect.Options)) (*connect.AssociateLexBotOutput, error)
	DisassociateLexBot(context.Context, *connect.DisassociateLexBotInput, ...func(*connect.Options)) (*connect.DisassociateLexBotOutput, error)
	AssociateBot(context.Context, *connect.AssociateBotInput, ...func(*connect.Options)) (*connect.AssociateBotOutput, error)
	DisassociateBot(context.Context, *connect.DisassociateBotInput, ...func(*connect.Options)) (*connect.DisassociateBotOutput, error)
	UpdateInstanceAttribute(context.Context, *connect.UpdateInstanceAttributeInput, ...func(*connect.Options)) (*connect.UpdateInstanceAttributeOutput, error)
	AssociateApprovedOrigin(context.Context, *connect.AssociateApprovedOriginInput, ...func(*connect.Options)) (*connect.AssociateApprovedOriginOutput, error)
	DisassociateApprovedOrigin(context.Context, *connect.DisassociateApprovedOriginInput, ...func(*connect.Options)) (*connect.DisassociateApprovedOriginOutput, error)
	AssociateSecurityKey(context.Context, *connect.AssociateSecurityKeyInput, ...func(*connect.Options)) (*connect.AssociateSecurityKeyOutput, error)
	DisassociateSecurityKey(context.Context, *connect.DisassociateSecurityKeyInput, ...func(*connect.Options)) (*connect.DisassociateSecurityKeyOutput, error)
	CreateIntegrationAssociation(context.Context, *connect.CreateIntegrationAssociationInput, ...func(*connect.Options)) (*connect.CreateIntegrationAssociationOutput, error)
	DeleteIntegrationAssociation(context.Context, *connect.DeleteIntegrationAssociationInput, ...func(*connect.Options)) (*connect.DeleteIntegrationAssociationOutput, error)
	CreateUseCase(context.Context, *connect.CreateUseCaseInput, ...func(*connect.Options)) (*connect.CreateUseCaseOutput, error)
	DeleteUseCase(context.Context, *connect.DeleteUseCaseInput, ...func(*connect.Options)) (*connect.DeleteUseCaseOutput, error)
	UpdateAuthenticationProfile(context.Context, *connect.UpdateAuthenticationProfileInput, ...func(*connect.Options)) (*connect.UpdateAuthenticationProfileOutput, error)
	UpdateAttachedFilesConfiguration(context.Context, *connect.UpdateAttachedFilesConfigurationInput, ...func(*connect.Options)) (*connect.UpdateAttachedFilesConfigurationOutput, error)
	AssociateInstanceStorageConfig(context.Context, *connect.AssociateInstanceStorageConfigInput, ...func(*connect.Options)) (*connect.AssociateInstanceStorageConfigOutput, error)
	UpdateInstanceStorageConfig(context.Context, *connect.UpdateInstanceStorageConfigInput, ...func(*connect.Options)) (*connect.UpdateInstanceStorageConfigOutput, error)
	CreatePrompt(context.Context, *connect.CreatePromptInput, ...func(*connect.Options)) (*connect.CreatePromptOutput, error)
	UpdatePrompt(context.Context, *connect.UpdatePromptInput, ...func(*connect.Options)) (*connect.UpdatePromptOutput, error)
	CreateSecurityProfile(context.Context, *connect.CreateSecurityProfileInput, ...func(*connect.Options)) (*connect.CreateSecurityProfileOutput, error)
	UpdateSecurityProfile(context.Context, *connect.UpdateSecurityProfileInput, ...func(*connect.Options)) (*connect.UpdateSecurityProfileOutput, error)
	CreateAgentStatus(context.Context, *connect.CreateAgentStatusInput, ...func(*connect.Options)) (*connect.CreateAgentStatusOutput, error)
	UpdateAgentStatus(context.Context, *connect.UpdateAgentStatusInput, ...func(*connect.Options)) (*connect.UpdateAgentStatusOutput, error)
	CreatePredefinedAttribute(context.Context, *connect.CreatePredefinedAttributeInput, ...func(*connect.Options)) (*connect.CreatePredefinedAttributeOutput, error)
	UpdatePredefinedAttribute(context.Context, *connect.UpdatePredefinedAttributeInput, ...func(*connect.Options)) (*connect.UpdatePredefinedAttributeOutput, error)
	AssociateUserProficiencies(context.Context, *connect.AssociateUserProficienciesInput, ...func(*connect.Options)) (*connect.AssociateUserProficienciesOutput, error)
	UpdateUserProficiencies(context.Context, *connect.UpdateUserProficienciesInput, ...func(*connect.Options)) (*connect.UpdateUserProficienciesOutput, error)
	UpdateRoutingProfileAgentAvailabilityTimer(context.Context, *connect.UpdateRoutingProfileAgentAvailabilityTimerInput, ...func(*connect.Options)) (*connect.UpdateRoutingProfileAgentAvailabilityTimerOutput, error)
	CreateWorkspace(context.Context, *connect.CreateWorkspaceInput, ...func(*connect.Options)) (*connect.CreateWorkspaceOutput, error)
	UpdateWorkspaceMetadata(context.Context, *connect.UpdateWorkspaceMetadataInput, ...func(*connect.Options)) (*connect.UpdateWorkspaceMetadataOutput, error)
	UpdateWorkspaceTheme(context.Context, *connect.UpdateWorkspaceThemeInput, ...func(*connect.Options)) (*connect.UpdateWorkspaceThemeOutput, error)
	UpdateWorkspaceVisibility(context.Context, *connect.UpdateWorkspaceVisibilityInput, ...func(*connect.Options)) (*connect.UpdateWorkspaceVisibilityOutput, error)
	CreateWorkspacePage(context.Context, *connect.CreateWorkspacePageInput, ...func(*connect.Options)) (*connect.CreateWorkspacePageOutput, error)
	UpdateWorkspacePage(context.Context, *connect.UpdateWorkspacePageInput, ...func(*connect.Options)) (*connect.UpdateWorkspacePageOutput, error)
	ImportWorkspaceMedia(context.Context, *connect.ImportWorkspaceMediaInput, ...func(*connect.Options)) (*connect.ImportWorkspaceMediaOutput, error)
	AssociateWorkspace(context.Context, *connect.AssociateWorkspaceInput, ...func(*connect.Options)) (*connect.AssociateWorkspaceOutput, error)
	DisassociateWorkspace(context.Context, *connect.DisassociateWorkspaceInput, ...func(*connect.Options)) (*connect.DisassociateWorkspaceOutput, error)
	UpdateTrafficDistribution(context.Context, *connect.UpdateTrafficDistributionInput, ...func(*connect.Options)) (*connect.UpdateTrafficDistributionOutput, error)
	AssociateTrafficDistributionGroupUser(context.Context, *connect.AssociateTrafficDistributionGroupUserInput, ...func(*connect.Options)) (*connect.AssociateTrafficDistributionGroupUserOutput, error)
	DisassociateTrafficDistributionGroupUser(context.Context, *connect.DisassociateTrafficDistributionGroupUserInput, ...func(*connect.Options)) (*connect.DisassociateTrafficDistributionGroupUserOutput, error)

	CreateMetric(context.Context, *connect.CreateMetricInput, ...func(*connect.Options)) (*connect.CreateMetricOutput, error)
	UpdateMetricContent(context.Context, *connect.UpdateMetricContentInput, ...func(*connect.Options)) (*connect.UpdateMetricContentOutput, error)
	UpdateMetricMetadata(context.Context, *connect.UpdateMetricMetadataInput, ...func(*connect.Options)) (*connect.UpdateMetricMetadataOutput, error)
	CreateTestCase(context.Context, *connect.CreateTestCaseInput, ...func(*connect.Options)) (*connect.CreateTestCaseOutput, error)
	UpdateTestCase(context.Context, *connect.UpdateTestCaseInput, ...func(*connect.Options)) (*connect.UpdateTestCaseOutput, error)
	CreateExtractionDefinition(context.Context, *connect.CreateExtractionDefinitionInput, ...func(*connect.Options)) (*connect.CreateExtractionDefinitionOutput, error)
	UpdateExtractionDefinition(context.Context, *connect.UpdateExtractionDefinitionInput, ...func(*connect.Options)) (*connect.UpdateExtractionDefinitionOutput, error)
	CreateDataTable(context.Context, *connect.CreateDataTableInput, ...func(*connect.Options)) (*connect.CreateDataTableOutput, error)
	UpdateDataTableMetadata(context.Context, *connect.UpdateDataTableMetadataInput, ...func(*connect.Options)) (*connect.UpdateDataTableMetadataOutput, error)
	CreateDataTableAttribute(context.Context, *connect.CreateDataTableAttributeInput, ...func(*connect.Options)) (*connect.CreateDataTableAttributeOutput, error)
	UpdateDataTableAttribute(context.Context, *connect.UpdateDataTableAttributeInput, ...func(*connect.Options)) (*connect.UpdateDataTableAttributeOutput, error)
	BatchCreateDataTableValue(context.Context, *connect.BatchCreateDataTableValueInput, ...func(*connect.Options)) (*connect.BatchCreateDataTableValueOutput, error)
	BatchUpdateDataTableValue(context.Context, *connect.BatchUpdateDataTableValueInput, ...func(*connect.Options)) (*connect.BatchUpdateDataTableValueOutput, error)
	CreateNotification(context.Context, *connect.CreateNotificationInput, ...func(*connect.Options)) (*connect.CreateNotificationOutput, error)
	UpdateNotificationContent(context.Context, *connect.UpdateNotificationContentInput, ...func(*connect.Options)) (*connect.UpdateNotificationContentOutput, error)
}

// LexAPI is the Lex V2 calls a backup makes: to read the names of an instance's bots, and with
// ConnectBackup.LexDefinitions to export them. *lexmodelsv2.Client is one;
// tests use a fake.
type LexAPI interface {
	DescribeBot(context.Context, *lexmodelsv2.DescribeBotInput, ...func(*lexmodelsv2.Options)) (*lexmodelsv2.DescribeBotOutput, error)
	DescribeBotAlias(context.Context, *lexmodelsv2.DescribeBotAliasInput, ...func(*lexmodelsv2.Options)) (*lexmodelsv2.DescribeBotAliasOutput, error)
	CreateExport(context.Context, *lexmodelsv2.CreateExportInput, ...func(*lexmodelsv2.Options)) (*lexmodelsv2.CreateExportOutput, error)
	DescribeExport(context.Context, *lexmodelsv2.DescribeExportInput, ...func(*lexmodelsv2.Options)) (*lexmodelsv2.DescribeExportOutput, error)
	DeleteExport(context.Context, *lexmodelsv2.DeleteExportInput, ...func(*lexmodelsv2.Options)) (*lexmodelsv2.DeleteExportOutput, error)
}

// LexRestoreAPI is the Lex V2 calls a restore makes: of a bot's definition, and to read the names of the bots that flows
// name. *lexmodelsv2.Client is one; tests use a fake.
type LexRestoreAPI interface {
	DescribeBot(context.Context, *lexmodelsv2.DescribeBotInput, ...func(*lexmodelsv2.Options)) (*lexmodelsv2.DescribeBotOutput, error)
	ListBots(context.Context, *lexmodelsv2.ListBotsInput, ...func(*lexmodelsv2.Options)) (*lexmodelsv2.ListBotsOutput, error)
	CreateUploadUrl(context.Context, *lexmodelsv2.CreateUploadUrlInput, ...func(*lexmodelsv2.Options)) (*lexmodelsv2.CreateUploadUrlOutput, error)
	StartImport(context.Context, *lexmodelsv2.StartImportInput, ...func(*lexmodelsv2.Options)) (*lexmodelsv2.StartImportOutput, error)
	DescribeImport(context.Context, *lexmodelsv2.DescribeImportInput, ...func(*lexmodelsv2.Options)) (*lexmodelsv2.DescribeImportOutput, error)
	BuildBotLocale(context.Context, *lexmodelsv2.BuildBotLocaleInput, ...func(*lexmodelsv2.Options)) (*lexmodelsv2.BuildBotLocaleOutput, error)
	DescribeBotLocale(context.Context, *lexmodelsv2.DescribeBotLocaleInput, ...func(*lexmodelsv2.Options)) (*lexmodelsv2.DescribeBotLocaleOutput, error)
	DeleteBotLocale(context.Context, *lexmodelsv2.DeleteBotLocaleInput, ...func(*lexmodelsv2.Options)) (*lexmodelsv2.DeleteBotLocaleOutput, error)
	CreateBotVersion(context.Context, *lexmodelsv2.CreateBotVersionInput, ...func(*lexmodelsv2.Options)) (*lexmodelsv2.CreateBotVersionOutput, error)
	DescribeBotVersion(context.Context, *lexmodelsv2.DescribeBotVersionInput, ...func(*lexmodelsv2.Options)) (*lexmodelsv2.DescribeBotVersionOutput, error)
	CreateBotAlias(context.Context, *lexmodelsv2.CreateBotAliasInput, ...func(*lexmodelsv2.Options)) (*lexmodelsv2.CreateBotAliasOutput, error)
	UpdateBotAlias(context.Context, *lexmodelsv2.UpdateBotAliasInput, ...func(*lexmodelsv2.Options)) (*lexmodelsv2.UpdateBotAliasOutput, error)
	DescribeBotAlias(context.Context, *lexmodelsv2.DescribeBotAliasInput, ...func(*lexmodelsv2.Options)) (*lexmodelsv2.DescribeBotAliasOutput, error)
}

// S3API is the S3 calls connect-backup makes. *s3.Client is one; tests use a fake.
type S3API interface {
	PutObject(context.Context, *s3.PutObjectInput, ...func(*s3.Options)) (*s3.PutObjectOutput, error)
	GetObject(context.Context, *s3.GetObjectInput, ...func(*s3.Options)) (*s3.GetObjectOutput, error)
	HeadObject(context.Context, *s3.HeadObjectInput, ...func(*s3.Options)) (*s3.HeadObjectOutput, error)
	// Restore: listing a backup's folder, to read the names of what its files refer to
	ListObjectsV2(context.Context, *s3.ListObjectsV2Input, ...func(*s3.Options)) (*s3.ListObjectsV2Output, error)
}

var (
	_ ConnectAPI = (*connect.Client)(nil)
	_ S3API      = (*s3.Client)(nil)
)

// paginator is a Connect list paginator whose pages are O
type paginator[O any] interface {
	HasMorePages() bool
	NextPage(context.Context, ...func(*connect.Options)) (O, error)
}

// eachPage calls fn with every page p lists, and stops at the first error, which it returns: the pages before it have
// been handled
func eachPage[O any](ctx context.Context, p paginator[O], fn func(O)) error {
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return err
		}
		fn(page)
	}
	return nil
}

// pagesUntil is a paginator that has no more pages once *stop is set, for a pass that ends early
type pagesUntil[O any] struct {
	paginator[O]
	stop *bool
}

func (p pagesUntil[O]) HasMorePages() bool { return !*p.stop && p.paginator.HasMorePages() }
