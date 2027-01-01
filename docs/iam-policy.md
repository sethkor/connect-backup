# IAM policy
[← README](../README.md)

## For a backup
A backup needs the following IAM access at a minimum: these are the actions `lambda/template.yaml` gives the Lambda,
which also gets CloudWatch Logs access (`AWSLambdaBasicExecutionRole`).  The resource scope is left as `*` to cover the
use case of backing up all connect instances, but the scope can be limited to a particular instance only (as per the
comments in it): the template does that when its `connectInstanceId` isn't empty, and always limits the bucket to its own account.  Outside the template, replace `${s3Bucket.Arn}` with your bucket's ARN.

`s3:GetObject` lets a backup to S3 leave a prompt's audio alone when the object already holds the same bytes (checked
with `HeadObject` and the object's SHA-256), so a scheduled backup into a versioned bucket doesn't keep another copy
of every prompt's audio each run. Without it the audio is put every time, as the JSON files are.

`s3:PutObjectAcl` is needed as well only with `--bucket-owner-full-control` (or `BucketOwnerFullControl` for the
Lambda): the template leaves it out, since its own bucket is in the same account.

The statement with `lex:CreateExport` is needed only with `--lex-bots` (`LexBots` for the Lambda), and isn't read-only: the
template gives it only with its `lexBots` parameter `true`. The backup calls its three `…Export` actions itself. The rest are
what AWS's own policy for exporting a bot allows.

```
            - Effect: Allow
              Action:
                - s3:PutObject
                - s3:GetObject # prompt audio that hasn't changed isn't put again
                # Add s3:PutObjectAcl if you set BucketOwnerFullControl (BUCKET_OWNER_FULL_CONTROL)
              Resource: !Sub "${s3Bucket.Arn}/*"
            - Effect: Allow
              Action:
                - ds:DescribeDirectories # Connect's ListInstances and DescribeInstance need it
              Resource: "*"
            - Effect: Allow
              Action:
                - connect:ListInstances
              Resource: "*"
            - Effect: Allow
              Action:
                - connect:DescribeInstance
                - connect:ListInstanceAttributes
                - connect:GetCrossRegionRouting
                - connect:ListContactFlows
                - connect:SearchContactFlows # finds the archived flows, which the list leaves out
                - connect:ListContactFlowModules
                - connect:ListQuickConnects
                - connect:ListRoutingProfiles
                - connect:ListUserHierarchyGroups
                - connect:DescribeUserHierarchyStructure
                - connect:ListUsers
                - connect:ListPrompts
                - connect:ListHoursOfOperations
                - connect:ListQueues
                - connect:DescribeQueue
                - connect:ListLambdaFunctions
                - connect:ListLexBots
                - connect:ListBots
                - connect:ListPredefinedAttributes
                - connect:DescribePredefinedAttribute
                - connect:ListUserProficiencies # needs the instance and the user
                - connect:ListTaskTemplates
                - connect:ListViews
                - connect:ListSecurityProfiles
                - connect:ListSecurityProfileFlowModules # needs the instance and the security profile
                - connect:ListHoursOfOperationOverrides # needs the instance and the hours of operation
                - connect:ListChildHoursOfOperations # needs the instance and the hours of operation
                - connect:ListFlowAssociations
                - connect:ListInstanceStorageConfigs
                - connect:ListApprovedOrigins
                - connect:ListSecurityKeys
                - connect:ListIntegrationAssociations
                - connect:ListUseCases # checked on the instance only (Service Authorization Reference)
                - connect:ListAuthenticationProfiles
                - connect:ListAttachedFilesConfigurations
                - connect:ListRules
                - connect:ListEvaluationForms
                - connect:ListDefaultVocabularies
                - connect:SearchEmailAddresses # needs the instance, and connect:DescribeEmailAddress below
                - connect:ListDataTables
                - connect:ListMetrics
                - connect:ListNotifications
                - connect:ListWorkspaces
                - connect:SearchWorkspaceAssociations
                - connect:ListExtractionDefinitions
                # AWS's list of Connect's actions has neither of these, nor an ARN for a test case: instance/* covers one
                # beneath the instance
                - connect:ListTestCases
                - connect:DescribeTestCase
              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/*"
#              Resource: # both: the second for the test cases
#                - !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/${connectInstanceId}"
#                - !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/${connectInstanceId}/*"
            - Effect: Allow
              Action:
                - lex:DescribeBot # a Lex V2 bot's name, in the Region its alias's ARN names
              Resource: !Sub "arn:aws:lex:*:${AWS::AccountId}:bot/*"
            - Effect: Allow
              Action:
                - lex:DescribeBotAlias # its alias's name and version
              Resource: !Sub "arn:aws:lex:*:${AWS::AccountId}:bot-alias/*"
            - Effect: Allow
              Action: # only to back up Lex V2 bots' definitions (--lex-bots)
                - lex:CreateExport
                - lex:DescribeExport
                - lex:DeleteExport
                # What Lex reads to make the export
                - lex:DescribeBotLocale
                - lex:ListBotLocales
                - lex:DescribeIntent
                - lex:ListIntents
                - lex:DescribeSlotType
                - lex:ListSlotTypes
                - lex:DescribeSlot
                - lex:ListSlots
                - lex:DescribeCustomVocabulary
              Resource: !Sub "arn:aws:lex:*:${AWS::AccountId}:bot/*"
            - Effect: Allow
              Action:
                - connect:DescribeAuthenticationProfile
              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/*/authentication-profile/*"
#              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/${connectInstanceId}/authentication-profile/*"
            - Effect: Allow
              Action:
                - connect:DescribeContactFlow # a flow's versions too, as <flow ID>:<version>
                - connect:ListContactFlowAliases
                - connect:ListContactFlowVersions # only for a backup of every version (--versions)
              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/*/contact-flow/*"
#              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/${connectInstanceId}/contact-flow/*"
            - Effect: Allow
              Action:
                - connect:DescribeContactFlowModule # a module's versions too
                - connect:ListContactFlowModuleAliases
                - connect:ListContactFlowModuleVersions # only for a backup of every version (--versions)
              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/*/flow-module/*"
#              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/${connectInstanceId}/flow-module/*"
            - Effect: Allow
              Action:
                - connect:DescribeUser
                - connect:ListUserProficiencies
              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/*/agent/*"
#              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/${connectInstanceId}/agent/*"
            - Effect: Allow
              Action:
                - connect:DescribeRoutingProfile
                - connect:ListRoutingProfileQueues
                - connect:ListRoutingProfileManualAssignmentQueues
              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/*/routing-profile/*"
#              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/${connectInstanceId}/routing-profile/*"
            - Effect: Allow
              Action:
                - connect:DescribeUserHierarchyGroup
              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/*/agent-group/*"
#              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/${connectInstanceId}/agent-group/*"
            - Effect: Allow
              Action:
                - connect:DescribeHoursOfOperation
                - connect:ListHoursOfOperationOverrides
                - connect:ListChildHoursOfOperations
              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/*/operating-hours/*"
#              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/${connectInstanceId}/operating-hours/*"
            - Effect: Allow
              Action:
                - connect:DescribePrompt
                - connect:GetPromptFile
              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/*/prompt/*"
#              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/${connectInstanceId}/prompt/*"
            - Effect: Allow
              Action:
                - connect:DescribeSecurityProfile
                - connect:ListSecurityProfilePermissions
                - connect:ListSecurityProfileApplications
                - connect:ListSecurityProfileFlowModules
                - connect:ListSecurityProfileAIAgents
              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/*/security-profile/*"
#              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/${connectInstanceId}/security-profile/*"
            - Effect: Allow
              Action:
                - connect:DescribeQuickConnect
              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/*/transfer-destination/*"
#              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/${connectInstanceId}/transfer-destination/*"
            - Effect: Allow
              Action:
                - connect:ListQueueQuickConnects
                - connect:ListQueueEmailAddresses
              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/*/queue/*"
#              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/${connectInstanceId}/queue/*"
            - Effect: Allow
              Action:
                - connect:ListAgentStatuses
                - connect:DescribeAgentStatus
              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/*/agent-state/*"
#              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/${connectInstanceId}/agent-state/*"
            - Effect: Allow
              Action:
                - connect:GetTaskTemplate
              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/*/task-template/*"
#              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/${connectInstanceId}/task-template/*"
            - Effect: Allow
              Action:
                - connect:DescribeView # a view's saved content too, as <view ID>:$SAVED
                - connect:ListViewVersions
              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/*/view/*"
#              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/${connectInstanceId}/view/*"
            - Effect: Allow
              Action:
                - connect:DescribeRule
              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/*/rule/*"
#              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/${connectInstanceId}/rule/*"
            - Effect: Allow
              Action:
                - connect:DescribeEvaluationForm
              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/*/evaluation-form/*"
#              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/${connectInstanceId}/evaluation-form/*"
            - Effect: Allow
              Action:
                - connect:SearchVocabularies # checked on the vocabularies, not the instance
                - connect:DescribeVocabulary
              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/*/vocabulary/*"
#              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/${connectInstanceId}/vocabulary/*"
            - Effect: Allow
              Action:
                - connect:DescribeEmailAddress
              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/*/email-address/*"
#              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/${connectInstanceId}/email-address/*"
            - Effect: Allow
              Action:
                - connect:DescribeDataTable
                - connect:ListDataTableAttributes
                - connect:ListDataTablePrimaryValues
                - connect:ListDataTableValues
              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/*/data-table/*"
#              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/${connectInstanceId}/data-table/*"
            - Effect: Allow
              Action:
                - connect:DescribeMetric # a metric's saved definition too, as <metric ID>:$SAVED
              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/*/metric/*"
#              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/${connectInstanceId}/metric/*"
            - Effect: Allow
              Action:
                - connect:DescribeNotification
              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/*/notification/*"
#              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/${connectInstanceId}/notification/*"
            - Effect: Allow
              Action:
                - connect:DescribeWorkspace
                - connect:ListWorkspacePages
                - connect:ListWorkspaceMedia
              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/*/workspace/*"
#              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/${connectInstanceId}/workspace/*"
            - Effect: Allow
              Action:
                - connect:DescribeExtractionDefinition
              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/*/extraction-definition/*"
#              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:instance/${connectInstanceId}/extraction-definition/*"
            # Phone numbers are the account's, not an instance's: their ARNs have no instance in them
            - Effect: Allow
              Action:
                - connect:ListPhoneNumbersV2
                - connect:DescribePhoneNumber
              Resource: !Sub "arn:aws:connect:${AWS::Region}:${AWS::AccountId}:phone-number/*"
            # Traffic distribution groups are the account's too, and in a replica instance's Region their ARNs name the
            # Region they were made in, so any Region
            - Effect: Allow
              Action:
                - connect:ListTrafficDistributionGroups
                - connect:DescribeTrafficDistributionGroup
                - connect:GetTrafficDistribution
                - connect:ListTrafficDistributionGroupUsers
                - connect:ListPhoneNumbersV2 # the numbers claimed to a group
              Resource: !Sub "arn:aws:connect:*:${AWS::AccountId}:traffic-distribution-group/*"
```

## For a restore, and rename-flows
Restore and rename-flows aren't in the Lambda's policy.  To run them, add the actions below; restoring a tagged object (a flow, flow
module, queue, quick connect, routing profile, user, hours of operation, user hierarchy group, agent status, phone
number, email address, security profile, prompt, task template, view, evaluation form, rule, vocabulary, custom metric, test case, extraction definition, workspace, data table or notification; predefined attributes, the
instance-wide files in `common/` and the hierarchy structure have no tags) also needs `connect:TagResource` on that object, in place or with `--create` (Connect checks
it for tags passed to a create call too). Restore never calls `UntagResource`.

| Command | Actions |
|---|---|
| `restore` from S3 | `s3:GetObject` on the backup's objects; into another instance or with `--all`, `s3:ListBucket` on the backup's prefix too. In place without `s3:ListBucket`, a routing profile's manual assignment queues file that can't be read is taken as missing, with a warning |
| `restore` of anything that names a Lex V2 bot (a flow, module or test case, say) | `connect:ListBots` on the instance, `lex:DescribeBotAlias` on `arn:aws:lex:<Region>:<account>:bot-alias/*` and `lex:DescribeBot` on `bot/*`, to point it at the instance's bot of the same name. Without them the bot's ARN is left as backed up |
| `restore` into another instance, or with `--all` | `connect:DescribeInstance`, and to match names the list of each type the restored objects refer to: `connect:ListHoursOfOperations`, `connect:ListQueues`, `connect:ListContactFlows`, `connect:SearchContactFlows` (on the instance, for its archived flows; without it they're taken as missing), `connect:ListContactFlowModules`, `connect:ListRoutingProfiles`, `connect:ListSecurityProfiles`, `connect:ListPrompts`, `connect:ListQuickConnects`, `connect:ListUsers`, `connect:ListAgentStatuses`, `connect:ListPredefinedAttributes`, `connect:ListTaskTemplates`, `connect:ListViews`, `connect:ListPhoneNumbersV2` (on `phone-number/*` too, and as for `--type phone-numbers` below), `connect:SearchEmailAddresses` (with `connect:DescribeEmailAddress`), `connect:ListUserHierarchyGroups` with `connect:DescribeUserHierarchyGroup`, `connect:ListEvaluationForms`, `connect:ListRules`, `connect:SearchVocabularies` (on `instance/*/vocabulary/*`), `connect:ListMetrics`, `connect:ListTestCases`, `connect:ListExtractionDefinitions`, `connect:ListWorkspaces`, `connect:ListDataTables`, and `connect:ListLambdaFunctions` for Lambda ARNs in flow and test case content |
| `restore --all` | the actions of the types it restores (`instance-storage-configs`, `approved-origins`, `security-keys` and `integration-associations`, these four into the same instance only, `authentication-profiles`, `attached-files-configurations`, `agent-statuses`, `predefined-attributes`, `views`, `data-tables`, `hours-of-operation`, `prompts`, `user-hierarchy-structures`, `user-hierarchy-groups`, `security-profiles`, `email-addresses`, `queues`, `routing-profiles`, `users`, `quick-connects`, `flows-module`, `flows`, `flow-module-versions`, `flow-versions`, `task-templates`, `evaluation-forms`, `metrics`, `extraction-definitions`, `test-cases`, `rules`, `workspaces`, `phone-numbers`, `vocabularies`, `default-vocabularies`) below, with `--create-missing` their `--create` ones too; not the Lambda functions', Lex bots', attributes', traffic distribution groups' and notifications' |
| `restore --type flows` | `connect:UpdateContactFlowContent`; with `--create`, `connect:CreateContactFlow`; for a flow that's archived in the instance, `connect:DescribeContactFlow` and `connect:UpdateContactFlowMetadata`, and with `--create` for one archived in the backup, the second |
| `restore --type flows-module` | `connect:UpdateContactFlowModuleContent`, `connect:UpdateContactFlowModuleMetadata`; with `--create`, `connect:CreateContactFlowModule` and `connect:UpdateContactFlowModuleMetadata` (for an archived module); for a module that's archived in the instance, `connect:DescribeContactFlowModule` |
| `restore --type flow-versions` | `connect:ListContactFlowAliases`, `connect:ListContactFlowVersions`, `connect:DescribeContactFlow` (to compare versions), `connect:CreateContactFlowVersion`, `connect:CreateContactFlowAlias`, `connect:UpdateContactFlowAlias` (only for what the flow lacks or that differs), and with `--republish-versions` or for a flow `restore --all` made, `connect:UpdateContactFlowContent`; for an archived flow, `connect:UpdateContactFlowMetadata`; all on `instance/*/contact-flow/*` |
| `restore --type flow-module-versions` | `connect:ListContactFlowModuleAliases`, `connect:ListContactFlowModuleVersions`, `connect:DescribeContactFlowModule`, `connect:CreateContactFlowModuleVersion`, `connect:CreateContactFlowModuleAlias`, `connect:UpdateContactFlowModuleAlias`, and `connect:UpdateContactFlowModuleContent`, in the same cases; for an archived module, `connect:UpdateContactFlowModuleMetadata`; all on `instance/*/flow-module/*` |
| `restore --type queues` | `connect:UpdateQueueName`, `connect:UpdateQueueHoursOfOperation`, `connect:UpdateQueueMaxContacts`, `connect:UpdateQueueOutboundCallerConfig`, `connect:UpdateQueueStatus`, `connect:ListQueueQuickConnects`, `connect:AssociateQueueQuickConnects`, `connect:DisassociateQueueQuickConnects`; with `--create`, `connect:CreateQueue`, `connect:UpdateQueueStatus` (for a disabled queue) and `connect:AssociateQueueQuickConnects`. When the backup has email addresses for the queue, either way: `connect:SearchEmailAddresses` on the instance (with `connect:DescribeEmailAddress` on `instance/*/email-address/*`), and `connect:UpdateQueueOutboundEmailConfig`, `connect:ListQueueEmailAddresses` and `connect:AssociateQueueEmailAddresses` on `instance/*/queue/*` |
| `restore --type quick-connects` | `connect:UpdateQuickConnectName`, `connect:UpdateQuickConnectConfig`; with `--create`, `connect:CreateQuickConnect` |
| `restore --type routing-profiles` | `connect:UpdateRoutingProfileName`, `connect:UpdateRoutingProfileConcurrency`, `connect:UpdateRoutingProfileDefaultOutboundQueue`, `connect:ListRoutingProfileQueues`, `connect:AssociateRoutingProfileQueues` (for queues the profile doesn't have), `connect:UpdateRoutingProfileQueues` (for those it has), `connect:UpdateRoutingProfileAgentAvailabilityTimer` (when the backup has a timer), and when the backup has manual assignment queues `connect:ListRoutingProfileManualAssignmentQueues` and `connect:AssociateRoutingProfileQueues`; with `--create`, `connect:CreateRoutingProfile` and `connect:AssociateRoutingProfileQueues` |
| `restore --type users` | `connect:UpdateUserIdentityInfo`, `connect:UpdateUserSecurityProfiles`, `connect:UpdateUserConfig` (or, for a backup without per-channel settings, `connect:UpdateUserPhoneConfig`), `connect:UpdateUserRoutingProfile`, `connect:UpdateUserHierarchy`, and when the backup has proficiencies `connect:ListUserProficiencies`, `connect:AssociateUserProficiencies` and `connect:UpdateUserProficiencies`; with `--create`, `connect:DescribeInstance` (with `ds:DescribeDirectories`), `connect:CreateUser` and `connect:AssociateUserProficiencies` |
| `restore --type hours-of-operation` | `connect:UpdateHoursOfOperation`, `connect:ListHoursOfOperationOverrides`, `connect:CreateHoursOfOperationOverride`, `connect:UpdateHoursOfOperationOverride`, `connect:DeleteHoursOfOperationOverride`, `connect:DescribeHoursOfOperation`, `connect:ListChildHoursOfOperations`, `connect:AssociateHoursOfOperations`, `connect:DisassociateHoursOfOperations` (the last two only when the parents or children differ); with `--create`, `connect:CreateHoursOfOperation` and `connect:CreateHoursOfOperationOverride` |
| `restore --type user-hierarchy-structures` | `connect:UpdateUserHierarchyStructure` |
| `restore --type user-hierarchy-groups` | `connect:UpdateUserHierarchyGroupName`; with `--create`, `connect:CreateUserHierarchyGroup` |
| `restore --type prompts` | `connect:DescribePrompt`, `connect:GetPromptFile`, `connect:UpdatePrompt` (only when something differs); with `--create`, `connect:CreatePrompt`. From S3, `s3:ListBucket` on the backup's prefix (to find the audio beside the prompt's file) and `s3:GetObject` on the backup's audio objects (to compare it, and for Connect to read new audio by its S3 URI with the restore's own access; for SSE-KMS presumably `kms:Decrypt` on the key, inferred, not verified; [How are prompts restored?](restoring.md#how-are-prompts-restored)) |
| `restore --type security-profiles` | `connect:DescribeSecurityProfile`, `connect:ListSecurityProfilePermissions`, `connect:ListSecurityProfileApplications`, `connect:ListSecurityProfileFlowModules`, `connect:ListSecurityProfileAIAgents` (to compare the profile with the backup), `connect:UpdateSecurityProfile` (only when they differ); with `--create`, `connect:CreateSecurityProfile` |
| `restore --type phone-numbers` | `connect:ListPhoneNumbersV2` (on the instance and `phone-number/*`, to check the instance holds the number; for one claimed to a traffic distribution group, on `traffic-distribution-group/*` too, with `connect:ListTrafficDistributionGroups`; without that one, `connect:DescribeInstance`, to tell whether the instance could have a group), `connect:UpdatePhoneNumberMetadata` (when the backup has a description) on `phone-number/*`, `connect:AssociatePhoneNumberContactFlow` (when it's routed to a flow) on the instance, the number and the flow, and `connect:TagResource` on `phone-number/*` for a tagged number; no `--create` |
| `restore --type email-addresses` | `connect:SearchEmailAddresses` on the instance, and on `instance/*/email-address/*` `connect:DescribeEmailAddress`, `connect:UpdateEmailAddressMetadata` (when the backup has a description or display name), `connect:AssociateEmailAddressAlias` (when it has an alias the address lacks) and `connect:TagResource` for a tagged address; with `--create`, `connect:CreateEmailAddress` and `connect:ListIntegrationAssociations` on the instance, `ses:GetEmailIdentity`, `ses:DescribeReceiptRule` and `ses:UpdateReceiptRule` on `*`, and `iam:PassRole` on the account's `service-role/AmazonConnectEmailSESAccessRole`: Connect makes these calls with your permissions to add the address to its SES receipt rule (seen in CloudTrail, but for `iam:PassRole`, which it doesn't log and AWS's SES reference lists; Connect's own documentation names none of them) |
| `restore --type predefined-attributes` | `connect:ListPredefinedAttributes` (to find the attribute by name), `connect:UpdatePredefinedAttribute`; with `--create`, `connect:CreatePredefinedAttribute` |
| `restore --type task-templates` | `connect:UpdateTaskTemplate` on `task-template/*` and `connect:TagResource` for a tagged template; with `--create`, `connect:CreateTaskTemplate` (and `connect:TagResource` on the new template: Connect's create takes no tags) |
| `restore --type views` | `connect:UpdateViewMetadata`, `connect:UpdateViewContent` on `view/*` and `connect:TagResource` for a tagged view; with `--create`, `connect:CreateView` (with `connect:TagResource` for a tagged view) and `connect:UpdateViewContent` for a view published and then edited |
| `restore --type agent-statuses` | `connect:UpdateAgentStatus` (for a custom status; the instance's own are left alone); with `--create`, `connect:CreateAgentStatus` |
| `restore --type evaluation-forms` | `connect:DescribeEvaluationForm` (for the version to make a new one from), `connect:UpdateEvaluationForm`, `connect:ActivateEvaluationForm` (when the backed-up version was active), on `instance/*/evaluation-form/*`, and `connect:ListEvaluationForms` on the instance (to find the active version, when the latest isn't it); with `--create`, `connect:CreateEvaluationForm` and `connect:ActivateEvaluationForm` |
| `restore --type rules` | `connect:UpdateRule` on `instance/*/rule/*`; with `--create`, `connect:CreateRule` |
| `restore --type vocabularies` | `connect:SearchVocabularies`, `connect:DescribeVocabulary` on `instance/*/vocabulary/*`; with `--create`, `connect:CreateVocabulary` there too |
| `restore --type default-vocabularies` | `connect:ListDefaultVocabularies`, `connect:AssociateDefaultVocabulary` (only for a language whose default differs) on the instance, and `connect:SearchVocabularies` on `instance/*/vocabulary/*` |
| `restore --type lambdas` | `connect:ListLambdaFunctions`, `connect:AssociateLambdaFunction`, `connect:DisassociateLambdaFunction` (the associate only when the backup holds a function the instance lacks, the disassociate only with `--remove-extras`), with `lambda:AddPermission` and `lambda:RemovePermission` on the functions for `connect.amazonaws.com` (Connect changes each function's resource policy as the caller) |
| `restore --type lex-bots` | `connect:ListLexBots`, `connect:AssociateLexBot`, `connect:DisassociateLexBot` (the associate only when the backup holds a bot the instance lacks, the disassociate only with `--remove-extras`), with at least `lex:GetBot` and `iam:PutRolePolicy` on Connect's service-linked role (and `iam:CreateServiceLinkedRole` if the instance has none yet), as the Connect console needs |
| `restore --type lex-v2-bots` | `connect:ListBots`, `connect:AssociateBot`, `connect:DisassociateBot` (the associate only when the backup holds a bot the instance lacks, the disassociate only with `--remove-extras`), with `lex:DescribeBotAlias`, `lex:CreateResourcePolicy`, `lex:UpdateResourcePolicy`, `lex:DeleteResourcePolicy` and `iam:PutRolePolicy` on Connect's service-linked role, at least (and `iam:CreateServiceLinkedRole` if the instance has none yet), as the Connect console needs |
| `restore --type attributes` | `connect:ListInstanceAttributes`, `connect:UpdateInstanceAttribute` (only for an attribute that differs; `connect:AttributeType` can limit which); some attributes need more, as the Connect console does: `logs:CreateLogGroup` for `CONTACTFLOW_LOGS`, `iam:CreateServiceLinkedRole` and `iam:PutRolePolicy` for `CONTACT_LENS` and the like |
| `restore --type instance-storage-configs` | `connect:ListInstanceStorageConfigs`, `connect:AssociateInstanceStorageConfig` (for a resource type with no config of that storage type), `connect:UpdateInstanceStorageConfig` (for one with another); `connect:StorageResourceType` can limit which. To check the targets exist, `s3:ListBucket` on each bucket (for `HeadBucket`), `kinesis:DescribeStreamSummary`, `firehose:DescribeDeliveryStream` (without them the check is logged and skipped). Connect's console also needs, for the instance's service-linked role, `iam:PutRolePolicy`, and `s3:GetBucketLocation`, `s3:GetBucketAcl`, `kinesis:DescribeStream`, `firehose:DescribeDeliveryStream`, `kms:DescribeKey` and `kms:CreateGrant` for the KMS key: inferred from the console's permissions, not verified for the API |
| `restore --type approved-origins` | `connect:ListApprovedOrigins`, `connect:AssociateApprovedOrigin`, with `--remove-extras` `connect:DisassociateApprovedOrigin` |
| `restore --type security-keys` | `connect:ListSecurityKeys`, `connect:AssociateSecurityKey`, with `--remove-extras` `connect:DisassociateSecurityKey` |
| `restore --type integration-associations` | `connect:ListIntegrationAssociations`, `connect:ListUseCases`, `connect:CreateIntegrationAssociation` (on the instance and `integration-association/*`), `connect:CreateUseCase` (on the instance, `integration-association/*` and `use-case/*`), with `--remove-extras` `connect:DeleteUseCase` and `connect:DeleteIntegrationAssociation`; the integrated service's own permissions as Connect's console needs them for some types (inferred, not verified) |
| `restore --type authentication-profiles` | `connect:ListAuthenticationProfiles`, `connect:DescribeAuthenticationProfile` and `connect:UpdateAuthenticationProfile` (only when it differs) on `instance/*/authentication-profile/*` |
| `restore --type attached-files-configurations` | `connect:ListAttachedFilesConfigurations`, `connect:UpdateAttachedFilesConfiguration` (only for a scope that differs) |
| `restore --type metrics` | `connect:UpdateMetricContent`, `connect:UpdateMetricMetadata` on `instance/*/metric/*`; with `--create`, `connect:CreateMetric`, and those two for a metric published and then edited |
| `restore --type test-cases` | `connect:UpdateTestCase`; with `--create`, `connect:CreateTestCase`, and `connect:UpdateTestCase` for a test case published and then edited. AWS's list of Connect's actions has neither, so allow both on `instance/*`, as for the backup's `connect:DescribeTestCase`. Into another instance, for a test case with phone numbers, the actions that find a number too, as for `--type phone-numbers` above: `connect:ListPhoneNumbersV2`, `connect:ListTrafficDistributionGroups` and `connect:DescribeInstance` |
| `restore --type extraction-definitions` | `connect:UpdateExtractionDefinition` on `instance/*/extraction-definition/*`; with `--create`, `connect:CreateExtractionDefinition` |
| `restore --type traffic-distribution-groups` | on `traffic-distribution-group/*` (the account's, with no instance in the ARN; from a replica's Region the ARN names the Region the group was made in): `connect:ListTrafficDistributionGroups`, `connect:GetTrafficDistribution`, `connect:ListTrafficDistributionGroupUsers`, `connect:UpdateTrafficDistribution` (only when the distribution differs), and also on the instance and `instance/*/agent/*` `connect:AssociateTrafficDistributionGroupUser` (only for an agent the group lacks) and with `--remove-extras` `connect:DisassociateTrafficDistributionGroupUser` |
| `restore --type workspaces` | on `instance/*/workspace/*`: `connect:DescribeWorkspace`, `connect:ListWorkspacePages`, `connect:ListWorkspaceMedia`, and only for what differs `connect:UpdateWorkspaceMetadata`, `connect:UpdateWorkspaceTheme`, `connect:ImportWorkspaceMedia`, `connect:CreateWorkspacePage` and `connect:UpdateWorkspacePage` (both on the pages' views too: `instance/*/view/*`, and `arn:aws:connect:*:aws:view/*` for Connect's own), `connect:AssociateWorkspace` (on `instance/*/agent/*` and `instance/*/routing-profile/*` too), `connect:UpdateWorkspaceVisibility`, and with `--remove-extras` `connect:DisassociateWorkspace`; `connect:SearchWorkspaceAssociations` on the instance; with `--create`, `connect:CreateWorkspace`. Whether `connect:TagResource` can be limited to `workspace/*` isn't confirmed: AWS's list of its resources leaves workspaces out |
| `restore --type data-tables` | on `instance/*/data-table/*`: `connect:DescribeDataTable`, `connect:ListDataTableAttributes`, and for what differs `connect:UpdateDataTableMetadata`, `connect:UpdateDataTableAttribute`, `connect:CreateDataTableAttribute` (for an attribute the table lacks) and `connect:TagResource` (for a tag it lacks); with `--create`, `connect:CreateDataTable` and `connect:CreateDataTableAttribute`; with `--data-table-values`, `connect:ListDataTableAttributes`, `connect:ListDataTableValues`, `connect:BatchCreateDataTableValue` and `connect:BatchUpdateDataTableValue`. `connect:PrimaryAttribute/<name>` conditions can limit which records |
| `restore --type notifications` | `connect:DescribeNotification` and `connect:UpdateNotificationContent` on `instance/*/notification/*`; to make one that's gone, or in another instance, `connect:ListNotifications` on the instance, and `connect:CreateNotification` on the instance and `instance/*/agent/*` (with `connect:TagResource` for a tagged one) |
| `restore --type lex-v2-bot-definitions` | `connect:DescribeInstance`; `lex:ListBots` and `lex:CreateUploadUrl` on `*`; on `arn:aws:lex:<Region>:<account>:bot/*` and `bot-alias/*`, what Lex's import needs (`lex:StartImport`, `lex:DescribeImport`, `lex:CreateBot`, `lex:UpdateBot`, `lex:DeleteBot`, `lex:CreateBotLocale`, `lex:UpdateBotLocale`, `lex:DeleteBotLocale`, `lex:CreateIntent`, `lex:UpdateIntent`, `lex:DeleteIntent`, `lex:CreateSlotType`, `lex:UpdateSlotType`, `lex:DeleteSlotType`, `lex:CreateSlot`, `lex:UpdateSlot`, `lex:DeleteSlot`, `lex:CreateCustomVocabulary`, `lex:UpdateCustomVocabulary`, `lex:DeleteCustomVocabulary`) and `lex:BuildBotLocale`, `lex:DescribeBotLocale`, `lex:CreateBotVersion`, `lex:DescribeBotVersion`, `lex:CreateBotAlias`, `lex:UpdateBotAlias`, `lex:DescribeBotAlias`; `iam:PassRole` on the bot's role; and to associate its aliases `connect:AssociateBot`, with what that needs for `lex-v2-bots`, above |
| `rename-flows` | `connect:DescribeInstance` (with `ds:DescribeDirectories`), `connect:ListContactFlows`, `connect:UpdateContactFlowName` |
