package connect_backup

var defaultFlows = map[string]bool{
	"Sample inbound flow (first contact experience)": true,
	"Default agent hold":                             true,
	"Default customer queue":                         true,
	"Default agent whisper":                          true,
	"Import Testing":                                 true,
	"Sample note for screenpop":                      true,
	"Sample AB test":                                 true,
	"Default queue transfer":                         true,
	"Sample disconnect flow":                         true,
	"Sample queue configurations flow":               true,
	"Default customer hold":                          true,
	"Default agent transfer":                         true,
	"Default outbound":                               true,
	"Sample recording behavior":                      true,
	"Sample Lambda integration":                      true,
	"Sample queue customer":                          true,
	"Sample secure input with no agent":              true,
	"Default customer whisper":                       true,
	"Sample interruptible queue flow with callback":  true,
	"Sample secure input with agent":                 true,
}

type ConnectElement string

const (
	Flows                  ConnectElement = "flows"
	FlowModules            ConnectElement = "flows-module"
	FlowsRaw               ConnectElement = "flows-raw"
	RoutingProfiles        ConnectElement = "routing-profiles"
	RoutingProfileQueues   ConnectElement = "routing-profile-queues"
	Users                  ConnectElement = "users"
	UserHierarchyGroups    ConnectElement = "user-hierarchy-groups"
	UserHierarchyStructure ConnectElement = "user-hierarchy-structures"
	Prompts                ConnectElement = "prompts"
	PromptAudio            ConnectElement = "prompt-audio" // only counted in the summary: the audio is in prompts/
	HoursOfOperation       ConnectElement = "hours-of-operation"
	QuickConnects          ConnectElement = "quick-connects"
	Queues                 ConnectElement = "queues"
	SecurityProfiles       ConnectElement = "security-profiles"
	AgentStatuses          ConnectElement = "agent-statuses"
	PhoneNumbers           ConnectElement = "phone-numbers"
	Instance               ConnectElement = "instance"
	Manifest               ConnectElement = "manifest" // what the last backup saw (manifest.go)
	Lambdas                ConnectElement = "lambdas"
	LexBots                ConnectElement = "lex-bots"
	LexV2Bots              ConnectElement = "lex-v2-bots"
	LexV2Definitions       ConnectElement = "lex-v2-bot-definitions" // only with ConnectBackup.LexDefinitions
	Attributes             ConnectElement = "attributes"
	// The instance's integration config, each one file in common/ (instance_integrations.go)
	StorageConfigs              ConnectElement = "instance-storage-configs"
	ApprovedOrigins             ConnectElement = "approved-origins"
	SecurityKeys                ConnectElement = "security-keys"
	IntegrationAssociations     ConnectElement = "integration-associations"
	AuthenticationProfiles      ConnectElement = "authentication-profiles"
	AttachedFilesConfigurations ConnectElement = "attached-files-configurations"
)

// Proficiency routing (https://github.com/sethkor/connect-backup/issues/118): the predefined attributes, and a routing
// profile's manual assignment queues, written beside it as its queues are
const (
	PredefinedAttributes       ConnectElement = "predefined-attributes"
	RoutingProfileManualQueues ConnectElement = "routing-profile-manual-assignment-queues"
)

// Task templates and views (https://github.com/sethkor/connect-backup/issues/119), one file each
const (
	TaskTemplates ConnectElement = "task-templates"
	Views         ConnectElement = "views"
)

// Rules (Contact Lens's and the other event sources') and evaluation forms
// (https://github.com/sethkor/connect-backup/issues/120)
const (
	Rules           ConnectElement = "rules"
	EvaluationForms ConnectElement = "evaluation-forms"
)

// Custom vocabularies, one file each, and the default one of each language, in common/
// (https://github.com/sethkor/connect-backup/issues/121)
const (
	Vocabularies        ConnectElement = "vocabularies"
	DefaultVocabularies ConnectElement = "default-vocabularies"
)

// The published versions and aliases of flows and flow modules (https://github.com/sethkor/connect-backup/issues/123),
// one file for each flow or module that has any
const (
	FlowVersions       ConnectElement = "flow-versions"
	FlowModuleVersions ConnectElement = "flow-module-versions"
)

// The email channel's addresses (https://github.com/sethkor/connect-backup/issues/122), one file each; a queue's are in
// its own file
const EmailAddresses ConnectElement = "email-addresses"

// Global Resiliency's (https://github.com/sethkor/connect-backup/issues/126): the traffic distribution groups, one file
// each, and the instance's cross-region routing, in common/
const (
	TrafficDistributionGroups ConnectElement = "traffic-distribution-groups"
	CrossRegionRouting        ConnectElement = "cross-region-routing"
)

// Data tables, custom metrics, notifications, workspaces, test cases and extraction definitions
// (https://github.com/sethkor/connect-backup/issues/127), one file each
const (
	DataTables            ConnectElement = "data-tables"
	Metrics               ConnectElement = "metrics"
	Notifications         ConnectElement = "notifications"
	Workspaces            ConnectElement = "workspaces"
	TestCases             ConnectElement = "test-cases"
	ExtractionDefinitions ConnectElement = "extraction-definitions"
)

type lambdaStrings []string
