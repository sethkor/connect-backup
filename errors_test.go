package connect_backup

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
	"github.com/aws/smithy-go"
)

// Failures are returned, never fatal, and a backup goes on past them
// (https://github.com/sethkor/connect-backup/issues/58, https://github.com/sethkor/connect-backup/issues/60)

var errBoom = errors.New("boom: the Connect call failed")

// goldenWithout lists the golden files less those under the instance's folders named in skip
func goldenWithout(t *testing.T, skip ...string) []string {
	t.Helper()
	var files []string
	for _, f := range listFiles(t, goldenDir) {
		if !slices.ContainsFunc(skip, func(s string) bool { return strings.HasPrefix(f, testInstanceID+"/"+s) }) {
			files = append(files, f)
		}
	}
	return files
}

// TestBackupGoesOnPastAFailedCall makes one Connect call fail at a time: Backup returns its error, wrapped, and still
// writes every file that doesn't depend on that call. Describing a routing profile and listing prompts used to crash.
func TestBackupGoesOnPastAFailedCall(t *testing.T) {
	tests := []struct {
		method  string
		missing []string // files, or folders ending in "/", the failure leaves out
	}{
		{"DescribeRoutingProfile", []string{"routing-profiles/"}},
		{"ListRoutingProfileQueues", []string{"routing-profile-queues/"}},
		{"ListRoutingProfileManualAssignmentQueues", []string{"routing-profile-manual-assignment-queues/"}},
		{"ListRoutingProfiles", []string{"routing-profiles/", "routing-profile-queues/",
			"routing-profile-manual-assignment-queues/"}},
		{"ListPrompts", []string{"prompts/"}},
		{"DescribePrompt", []string{"prompts/"}},
		{"GetPromptFile", []string{"prompts/example-prompt.wav"}},
		{"DescribeContactFlow", []string{"flows/", "flows-raw/example-flow.json"}},
		// The phone numbers' flow names come from the same list: they're written without them
		{"ListContactFlows", []string{"flows/", "flows-raw/example-flow.json", "flow-versions/"}},
		{"ListContactFlowAliases", []string{"flow-versions/"}},
		{"DescribeContactFlow version", []string{"flow-versions/"}},
		{"ListContactFlowModuleAliases", []string{"flow-module-versions/"}},
		{"DescribeContactFlowModule version", []string{"flow-module-versions/"}},
		{"DescribeContactFlowModule", []string{"flows-module/", "flows-raw/example-module.json"}},
		{"DescribeUser", []string{"users/"}},
		// The user is written without its proficiencies (TestBackupUserProficienciesUnknown)
		{"ListUserProficiencies", nil},
		{"DescribeUserHierarchyGroup", []string{"user-hierarchy-groups/"}},
		{"DescribeUserHierarchyStructure", []string{"common/user-hierarchy-structures.json"}},
		{"DescribeHoursOfOperation", []string{"hours-of-operation/"}},
		{"ListHoursOfOperationOverrides", []string{"hours-of-operation/"}},
		{"ListChildHoursOfOperations", []string{"hours-of-operation/"}},
		{"DescribeQueue", []string{"queues/"}},
		// The queue is written without its quick connects (TestBackupQueueQuickConnectsUnknown)
		{"ListQueueQuickConnects", nil},
		{"ListSecurityProfiles", []string{"security-profiles/"}},
		{"DescribeSecurityProfile", []string{"security-profiles/"}},
		{"ListSecurityProfilePermissions", []string{"security-profiles/"}},
		{"ListSecurityProfileApplications", []string{"security-profiles/"}},
		{"ListSecurityProfileFlowModules", []string{"security-profiles/"}},
		{"ListSecurityProfileAIAgents", []string{"security-profiles/"}},
		{"ListPhoneNumbersV2", []string{"phone-numbers/"}},
		{"DescribePhoneNumber", []string{"phone-numbers/"}},
		{"ListFlowAssociations", []string{"phone-numbers/"}},
		{"ListQuickConnects", []string{"quick-connects/"}},
		{"DescribeQuickConnect", []string{"quick-connects/"}},
		{"ListAgentStatuses", []string{"agent-statuses/"}},
		{"DescribeAgentStatus", []string{"agent-statuses/"}},
		{"ListPredefinedAttributes", []string{"predefined-attributes/"}},
		{"DescribePredefinedAttribute", []string{"predefined-attributes/"}},
		{"ListTaskTemplates", []string{"task-templates/"}},
		{"GetTaskTemplate", []string{"task-templates/"}},
		{"ListViews", []string{"views/"}},
		{"DescribeView", []string{"views/"}},
		// The views are written without their versions (TestBackupViewVersionsUnknown)
		{"ListViewVersions", nil},
		{"SearchVocabularies", []string{"vocabularies/"}},
		{"DescribeVocabulary", []string{"vocabularies/"}},
		{"ListDefaultVocabularies", []string{"common/default-vocabularies.json"}},
		// The queues are written without their email addresses (TestBackupQueueEmailAddressesUnknown)
		{"SearchEmailAddresses", []string{"email-addresses/"}},
		{"DescribeEmailAddress", []string{"email-addresses/"}},
		{"ListQueueEmailAddresses", nil},
		{"ListRules", []string{"rules/"}},
		{"DescribeRule", []string{"rules/"}},
		{"ListEvaluationForms", []string{"evaluation-forms/"}},
		{"DescribeEvaluationForm", []string{"evaluation-forms/"}},
		{"ListTrafficDistributionGroups", []string{"traffic-distribution-groups/", "common/cross-region-routing.json"}},
		{"DescribeTrafficDistributionGroup", []string{"traffic-distribution-groups/"}},
		{"GetTrafficDistribution", []string{"traffic-distribution-groups/"}},
		// The groups are written without their users (TestBackupTrafficDistributionDenied)
		{"ListTrafficDistributionGroupUsers", nil},
		{"GetCrossRegionRouting", []string{"common/cross-region-routing.json"}},
		{"ListDataTables", []string{"data-tables/"}},
		{"DescribeDataTable", []string{"data-tables/"}},
		// The tables are written without the list that failed (TestBackupDataTableListFails)
		{"ListDataTableAttributes", nil},
		{"ListDataTablePrimaryValues", nil},
		{"ListDataTableValues", nil},
		{"ListMetrics", []string{"metrics/"}},
		{"DescribeMetric", []string{"metrics/"}},
		{"ListNotifications", []string{"notifications/"}},
		{"DescribeNotification", []string{"notifications/"}},
		{"ListWorkspaces", []string{"workspaces/"}},
		{"DescribeWorkspace", []string{"workspaces/"}},
		// The workspaces are written without what failed (TestBackupWorkspacePartFails)
		{"ListWorkspacePages", nil},
		{"ListWorkspaceMedia", nil},
		{"SearchWorkspaceAssociations", nil},
		{"ListTestCases", []string{"test-cases/"}},
		{"DescribeTestCase", []string{"test-cases/"}},
		{"ListExtractionDefinitions", []string{"extraction-definitions/"}},
		{"DescribeExtractionDefinition", []string{"extraction-definitions/"}},
		{"ListLambdaFunctions", []string{"common/lambdas.json"}},
		{"ListLexBots", []string{"common/lex-bots.json"}},
		{"DescribeInstance", []string{"common/instance.json"}},
		{"ListInstanceAttributes", []string{"common/attributes.json"}},
		// A list or describe failing writes nothing, so a partial file doesn't replace the last backup's
		{"ListInstanceStorageConfigs", []string{"common/instance-storage-configs.json"}},
		{"ListApprovedOrigins", []string{"common/approved-origins.json"}},
		{"ListSecurityKeys", []string{"common/security-keys.json"}},
		{"ListIntegrationAssociations", []string{"common/integration-associations.json"}},
		// The associations are written without their use cases (UseCases left out: restore leaves them alone)
		{"ListUseCases", nil},
		{"ListAuthenticationProfiles", []string{"common/authentication-profiles.json"}},
		{"DescribeAuthenticationProfile", []string{"common/authentication-profiles.json"}},
		{"ListAttachedFilesConfigurations", []string{"common/attached-files-configurations.json"}},
	}
	for _, tt := range tests {
		t.Run(tt.method, func(t *testing.T) {
			out := t.TempDir()
			cb := ConnectBackup{
				Svc:             failing(tt.method, errBoom),
				TheWriter:       &FileWriter{BasePath: out},
				RawFlow:         true,
				ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
			}
			err := cb.Backup(context.Background())
			if !errors.Is(err, errBoom) {
				t.Fatalf("Backup() = %v, want it to wrap %v", err, errBoom)
			}
			if !strings.Contains(err.Error(), testInstanceID) {
				t.Errorf("error %q doesn't name the instance", err)
			}
			if got, want := listFiles(t, out), goldenWithout(t, tt.missing...); !slices.Equal(got, want) {
				t.Errorf("files written\ngot:  %q\nwant: %q", got, want)
			}
		})
	}
}

// TestBackupWriteFailuresReturned checks failed writes are returned, and don't stop the backup (log.Fatal did)
func TestBackupWriteFailuresReturned(t *testing.T) {
	fake := &fakeConnect{}
	cb := ConnectBackup{
		Svc:             fake,
		TheWriter:       &failingWriter{},
		RawFlow:         true,
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
		tally:           newTally(),
	}
	err := cb.Backup(context.Background())
	if !errors.Is(err, errWriteFailed) {
		t.Fatalf("Backup() = %v, want it to wrap %v", err, errWriteFailed)
	}
	// The last resource type backed up was still tried
	if !strings.Contains(err.Error(), `write extraction definition "example-other-extraction"`) {
		t.Errorf("error %q has no failed extraction definition write: the backup stopped early", err)
	}
	for _, nt := range newerTypes {
		if got := cb.tally.failed[nt.kind]; got != nt.items {
			t.Errorf("%s failed = %d, want %d", nt.kind, got, nt.items)
		}
	}
	for _, kind := range []ConnectElement{Flows, FlowModules, Prompts, HoursOfOperation, RoutingProfileQueues,
		RoutingProfileManualQueues, Queues, SecurityProfiles, PhoneNumbers, Instance, Users,
		FlowVersions, FlowModuleVersions} {
		if cb.tally.failed[kind] != 1 || cb.tally.written[kind] != 0 {
			t.Errorf("%s: %d written, %d failed, want 0 and 1", kind, cb.tally.written[kind], cb.tally.failed[kind])
		}
	}
	if got, want := cb.tally.failed[QuickConnects], len(testQuickConnects()); got != want {
		t.Errorf("%s failed = %d, want %d", QuickConnects, got, want)
	}
	if got, want := cb.tally.failed[AgentStatuses], len(testAgentStatuses()); got != want {
		t.Errorf("%s failed = %d, want %d", AgentStatuses, got, want)
	}
	if got, want := cb.tally.failed[PredefinedAttributes], len(testPredefinedAttributes()); got != want {
		t.Errorf("%s failed = %d, want %d", PredefinedAttributes, got, want)
	}
	if got, want := cb.tally.failed[TaskTemplates], len(testTaskTemplates()); got != want {
		t.Errorf("%s failed = %d, want %d", TaskTemplates, got, want)
	}
	if got, want := cb.tally.failed[Views], len(testViews()); got != want {
		t.Errorf("%s failed = %d, want %d", Views, got, want)
	}
	if got, want := cb.tally.failed[Vocabularies], len(testVocabularies()); got != want {
		t.Errorf("%s failed = %d, want %d", Vocabularies, got, want)
	}
	if got, want := cb.tally.failed[EmailAddresses], len(testEmailAddresses()); got != want {
		t.Errorf("%s failed = %d, want %d", EmailAddresses, got, want)
	}
	if got, want := cb.tally.failed[Rules], len(testRules()); got != want {
		t.Errorf("%s failed = %d, want %d", Rules, got, want)
	}
	if got, want := cb.tally.failed[EvaluationForms], len(testEvaluationFormPages()); got != want {
		t.Errorf("%s failed = %d, want %d", EvaluationForms, got, want)
	}
	// The raw flow and the raw module
	if got := cb.tally.failed[FlowsRaw]; got != 2 {
		t.Errorf("%s failed = %d, want 2", FlowsRaw, got)
	}
}

// TestBackupTally checks the summary's counts: written and failed per resource type
func TestBackupTally(t *testing.T) {
	cb := ConnectBackup{
		Svc:             failing("DescribeQueue", errBoom),
		TheWriter:       &FileWriter{BasePath: t.TempDir()},
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
		tally:           newTally(),
	}
	if err := cb.Backup(context.Background()); !errors.Is(err, errBoom) {
		t.Fatalf("Backup() = %v, want it to wrap %v", err, errBoom)
	}
	if got := cb.tally.failed[Queues]; got != 1 {
		t.Errorf("queues failed = %d, want 1", got)
	}
	if got := cb.tally.written[Flows]; got != 1 {
		t.Errorf("flows written = %d, want 1", got)
	}
	if got := cb.tally.failed[Flows]; got != 0 {
		t.Errorf("flows failed = %d, want 0", got)
	}
}

var errInitFailed = errors.New("init failed")

// initFailingWriter can't prepare its destination
type initFailingWriter struct{ failingWriter }

func (initFailingWriter) init(string) error { return errInitFailed }

// TestBackupInitFails checks a writer that can't prepare the destination fails the backup (its error was overwritten)
func TestBackupInitFails(t *testing.T) {
	cb := ConnectBackup{
		Svc:             &fakeConnect{},
		TheWriter:       initFailingWriter{},
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
	}
	if err := cb.Backup(context.Background()); !errors.Is(err, errInitFailed) {
		t.Errorf("Backup() = %v, want it to wrap %v", err, errInitFailed)
	}
}

// TestBackupListInstancesFails checks a failed ListInstances fails the backup, with or without an instance ID
func TestBackupListInstancesFails(t *testing.T) {
	for _, id := range []string{testInstanceID, ""} {
		cb := ConnectBackup{
			Svc:             failing("ListInstances", errBoom),
			TheWriter:       &FileWriter{BasePath: t.TempDir()},
			ConnectInstance: types.Instance{Id: aws.String(id)},
		}
		if err := cb.Backup(context.Background()); !errors.Is(err, errBoom) {
			t.Errorf("instance %q: Backup() = %v, want it to wrap %v", id, err, errBoom)
		}
	}
}

// TestBackupPromptsPaged checks every page of prompts is backed up, not just the first, each prompt to its own file
// with its audio
func TestBackupPromptsPaged(t *testing.T) {
	out := t.TempDir()
	fw := &FileWriter{BasePath: out}
	if err := fw.init(testInstanceID); err != nil {
		t.Fatal(err)
	}
	cb := ConnectBackup{
		Svc: &fakeConnect{promptPages: [][]types.PromptSummary{
			{{Id: aws.String(testPromptID), Name: aws.String("first-page-prompt")}},
			{{Id: aws.String(testQuickID), Name: aws.String("second-page-prompt")}},
		}},
		TheWriter:       fw,
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
	}
	if err := cb.backupPrompts(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"first-page-prompt", "second-page-prompt"} {
		b, err := os.ReadFile(filepath.Join(out, testInstanceID, "prompts", name+".json"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), `"Name":"`+name+`"`) {
			t.Errorf("%s.json doesn't describe %s: %s", name, name, b)
		}
		if _, err := os.Stat(filepath.Join(out, testInstanceID, "prompts", name+".wav")); err != nil {
			t.Errorf("%s's audio: %v", name, err)
		}
	}
}

// TestBackupRoutingProfileQueuesPaged checks every page of a profile's queues lands in its one file: each page used to
// overwrite the one before
func TestBackupRoutingProfileQueuesPaged(t *testing.T) {
	out := t.TempDir()
	fw := &FileWriter{BasePath: out}
	if err := fw.init(testInstanceID); err != nil {
		t.Fatal(err)
	}
	cb := ConnectBackup{
		Svc: &fakeConnect{profileQueuePages: [][]types.RoutingProfileQueueConfigSummary{
			{{QueueId: aws.String(testQueueID), QueueName: aws.String("first-page-queue")}},
			{{QueueId: aws.String(testQueueID), QueueName: aws.String("second-page-queue")}},
		}},
		TheWriter:       fw,
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
	}
	if err := cb.backupRoutingProfile(context.Background()); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(out, testInstanceID, "routing-profile-queues", testProfileID+".json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"first-page-queue", "second-page-queue"} {
		if !strings.Contains(string(b), name) {
			t.Errorf("routing profile queues file has no %s: %s", name, b)
		}
	}
}

// TestBackupFlowByName checks the flow lands where a full backup puts it, under the base path, without the caller
// preparing the writer; and that a flow name that isn't there, a flow that can't be described, an unpublished one
// included, and a missing instance ID are errors
func TestBackupFlowByName(t *testing.T) {
	out := t.TempDir()
	cb := ConnectBackup{
		Svc:             &fakeConnect{},
		TheWriter:       &FileWriter{BasePath: out},
		RawFlow:         true,
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
	}
	if err := cb.BackupFlowByName(context.Background(), "example-flow"); err != nil {
		t.Fatalf("BackupFlowByName(example-flow) = %v", err)
	}
	want := []string{testInstanceID + "/flow-versions/example-flow.json",
		testInstanceID + "/flows-raw/example-flow.json", testInstanceID + "/flows/example-flow.json"}
	if got := listFiles(t, out); !slices.Equal(got, want) {
		t.Errorf("files written\ngot:  %q\nwant: %q", got, want)
	}

	if err := cb.BackupFlowByName(context.Background(), "no-such-flow"); err == nil {
		t.Error("BackupFlowByName(no-such-flow) gave no error")
	}
	cb.Svc = failing("DescribeContactFlow", errBoom)
	if err := cb.BackupFlowByName(context.Background(), "example-flow"); !errors.Is(err, errBoom) {
		t.Errorf("BackupFlowByName() = %v, want it to wrap %v", err, errBoom)
	}

	notPublished := &types.ContactFlowNotPublishedException{Message: aws.String("the flow isn't published")}
	cb.Svc = failing("DescribeContactFlow", notPublished)
	cb.tally = newTally()
	if err := cb.BackupFlowByName(context.Background(), "example-flow"); !errors.As(err, new(*types.ContactFlowNotPublishedException)) {
		t.Errorf("unpublished: BackupFlowByName() = %v, want it to wrap %v", err, notPublished)
	}
	if cb.tally.failed[Flows] != 1 || cb.tally.skipped[Flows] != 0 {
		t.Errorf("unpublished: %d failed, %d skipped, want 1 and 0", cb.tally.failed[Flows], cb.tally.skipped[Flows])
	}

	cb = ConnectBackup{Svc: &fakeConnect{}, TheWriter: &FileWriter{BasePath: t.TempDir()}}
	if err := cb.BackupFlowByName(context.Background(), "example-flow"); err == nil {
		t.Error("BackupFlowByName() with no instance ID gave no error")
	}
}

// TestBackupFlowByNameToStdout checks a flow printed on its own stays one JSON document: its versions and aliases aren't
// even listed, unless every version is asked for
func TestBackupFlowByNameToStdout(t *testing.T) {
	cb := ConnectBackup{
		Svc:             failing("ListContactFlowAliases", errBoom),
		TheWriter:       &StdoutWriter{},
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
	}
	if err := cb.BackupFlowByName(context.Background(), "example-flow"); err != nil {
		t.Errorf("BackupFlowByName() = %v: ListContactFlowAliases was called", err)
	}
	cb.AllVersions = true
	if err := cb.BackupFlowByName(context.Background(), "example-flow"); !errors.Is(err, errBoom) {
		t.Errorf("with AllVersions, BackupFlowByName() = %v, want it to wrap %v", err, errBoom)
	}
}

// TestBackupFlowByNameS3 checks the flow's key is under the destination's prefix and instance, not at the bucket root,
// without the caller preparing the writer
func TestBackupFlowByNameS3(t *testing.T) {
	dest, err := url.Parse("s3://" + testBucket + "/prefix")
	if err != nil {
		t.Fatal(err)
	}
	fake := newFakeS3()
	cb := ConnectBackup{
		Svc:             &fakeConnect{},
		TheWriter:       &S3Writer{Destination: *dest, S3Client: fake},
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
	}
	if err := cb.BackupFlowByName(context.Background(), "example-flow"); err != nil {
		t.Fatalf("BackupFlowByName(example-flow) = %v", err)
	}
	want := []string{"prefix/" + testInstanceID + "/flows/example-flow.json",
		"prefix/" + testInstanceID + "/flow-versions/example-flow.json"}
	if got := fake.keys(); !slices.Equal(got, want) {
		t.Errorf("keys = %q, want %q", got, want)
	}
}

// TestBackupFlowByNameInitFails checks a writer that can't prepare the destination fails the flow's backup
func TestBackupFlowByNameInitFails(t *testing.T) {
	cb := ConnectBackup{
		Svc:             &fakeConnect{},
		TheWriter:       initFailingWriter{},
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
	}
	if err := cb.BackupFlowByName(context.Background(), "example-flow"); !errors.Is(err, errInitFailed) {
		t.Errorf("BackupFlowByName() = %v, want it to wrap %v", err, errInitFailed)
	}
}

// TestRenameFlows checks a rename that fails is returned (it was only logged)
func TestRenameFlows(t *testing.T) {
	fake := &fakeConnect{}
	cb := ConnectBackup{Svc: fake, ConnectInstance: types.Instance{Id: aws.String(testInstanceID)}}
	if err := cb.RenameFlows(context.Background(), "~", true); err != nil {
		t.Fatalf("RenameFlows() = %v", err)
	}
	if len(fake.calls) != 1 {
		t.Fatalf("%d calls, want 1", len(fake.calls))
	}
	if got := aws.ToString(fake.calls[0].(*connect.UpdateContactFlowNameInput).Name); got != "~example-flow" {
		t.Errorf("renamed to %q, want ~example-flow", got)
	}

	cb.Svc = failing("UpdateContactFlowName", errBoom)
	if err := cb.RenameFlows(context.Background(), "~", true); !errors.Is(err, errBoom) {
		t.Errorf("RenameFlows() = %v, want it to wrap %v", err, errBoom)
	}
	cb.Svc = failing("ListContactFlows", errBoom)
	if err := cb.RenameFlows(context.Background(), "~", true); !errors.Is(err, errBoom) {
		t.Errorf("RenameFlows() = %v, want it to wrap %v", err, errBoom)
	}
}

// twoPagesOfFlows lists a flow on each of two pages, the second failing with err when it's set
type twoPagesOfFlows struct {
	*fakeConnect
	err error
}

func (f twoPagesOfFlows) ListContactFlows(_ context.Context, in *connect.ListContactFlowsInput, _ ...func(*connect.Options)) (*connect.ListContactFlowsOutput, error) {
	if in.NextToken == nil {
		return &connect.ListContactFlowsOutput{NextToken: aws.String("2"),
			ContactFlowSummaryList: []types.ContactFlowSummary{{Id: aws.String("1"), Name: aws.String("first")}}}, nil
	}
	if f.err != nil {
		return nil, f.err
	}
	return &connect.ListContactFlowsOutput{
		ContactFlowSummaryList: []types.ContactFlowSummary{{Id: aws.String("2"), Name: aws.String("second")}}}, nil
}

// TestRenameFlowsListsFirst checks every page's flows are renamed once, and none when a later page can't be listed
func TestRenameFlowsListsFirst(t *testing.T) {
	for _, tt := range []struct {
		err  error
		want []string
	}{{nil, []string{"~first", "~second"}}, {errBoom, nil}} {
		fake := &fakeConnect{}
		cb := ConnectBackup{Svc: twoPagesOfFlows{fake, tt.err}, ConnectInstance: types.Instance{Id: aws.String(testInstanceID)}}
		if err := cb.RenameFlows(context.Background(), "~", true); !errors.Is(err, tt.err) {
			t.Errorf("RenameFlows() = %v, want %v", err, tt.err)
		}
		var got []string
		for _, c := range fake.calls {
			got = append(got, aws.ToString(c.(*connect.UpdateContactFlowNameInput).Name))
		}
		if !slices.Equal(got, tt.want) {
			t.Errorf("list error %v: renamed to %q, want %q", tt.err, got, tt.want)
		}
	}
}

// TestRestoreReturnsErrors checks restore failures are returned instead of ending the program (log.Fatal)
func TestRestoreReturnsErrors(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.json")
	for _, el := range []ConnectElement{Flows, RoutingProfiles, Users} {
		cr := ConnectRestore{Element: el, Source: missing, ConnectSvc: &fakeConnect{}}
		if err := cr.Restore(context.Background()); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s from a missing file: Restore() = %v, want it to wrap %v", el, err, os.ErrNotExist)
		}
	}

	src := filepath.Join(t.TempDir(), "flow.json")
	if err := os.WriteFile(src, []byte(`{"Arn":"`+testInstanceArn+`/contact-flow/`+testFlowID+`","Id":"`+testFlowID+`","Content":"{}"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cr := ConnectRestore{
		Element:           Flows,
		Source:            src,
		ConnectInstanceId: aws.String(testInstanceID),
		ConnectSvc:        failing("UpdateContactFlowContent", errBoom),
	}
	if err := cr.Restore(context.Background()); !errors.Is(err, errBoom) {
		t.Errorf("Restore() = %v, want it to wrap %v", err, errBoom)
	}

	bad := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(bad, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	cr = ConnectRestore{Element: Flows, Source: bad, ConnectSvc: &fakeConnect{}}
	if err := cr.Restore(context.Background()); err == nil {
		t.Error("restoring a file that isn't JSON gave no error")
	}
}

// TestBackupSkipsExpectedStates checks a flow saved but never published, or an item deleted between being listed and
// described, is skipped and counted as skipped, not failed: the backup succeeds without it
func TestBackupSkipsExpectedStates(t *testing.T) {
	notPublished := &types.ContactFlowNotPublishedException{Message: aws.String("the flow isn't published")}
	notFound := &types.ResourceNotFoundException{Message: aws.String("the resource was not found")}
	tests := []struct {
		method  string
		err     error
		kind    ConnectElement
		missing []string
	}{
		{"DescribeContactFlow", notPublished, Flows, []string{"flows/", "flows-raw/example-flow.json"}},
		{"DescribeContactFlow", notFound, Flows, []string{"flows/", "flows-raw/example-flow.json"}},
		{"DescribeContactFlowModule", notFound, FlowModules, []string{"flows-module/", "flows-raw/example-module.json"}},
		// Deleted between being listed and its aliases listed
		{"ListContactFlowAliases", notFound, FlowVersions, []string{"flow-versions/"}},
		{"ListContactFlowModuleAliases", notFound, FlowModuleVersions, []string{"flow-module-versions/"}},
		{"DescribeUser", notFound, Users, []string{"users/"}},
		// Deleted between being described and its proficiencies listed
		{"ListUserProficiencies", notFound, Users, []string{"users/"}},
		{"DescribeUserHierarchyGroup", notFound, UserHierarchyGroups, []string{"user-hierarchy-groups/"}},
		{"DescribeRoutingProfile", notFound, RoutingProfiles, []string{"routing-profiles/", "routing-profile-queues/",
			"routing-profile-manual-assignment-queues/"}},
		// Deleted between being described and its queues listed: no part of it is written, as restore needs all of it
		{"ListRoutingProfileQueues", notFound, RoutingProfiles, []string{"routing-profiles/", "routing-profile-queues/",
			"routing-profile-manual-assignment-queues/"}},
		{"ListRoutingProfileManualAssignmentQueues", notFound, RoutingProfiles, []string{"routing-profiles/",
			"routing-profile-queues/", "routing-profile-manual-assignment-queues/"}},
		{"DescribeHoursOfOperation", notFound, HoursOfOperation, []string{"hours-of-operation/"}},
		// Deleted between being described and their overrides or child hours listed
		{"ListHoursOfOperationOverrides", notFound, HoursOfOperation, []string{"hours-of-operation/"}},
		{"ListChildHoursOfOperations", notFound, HoursOfOperation, []string{"hours-of-operation/"}},
		{"DescribeQueue", notFound, Queues, []string{"queues/"}},
		// Deleted between being described and its quick connects listed
		{"ListQueueQuickConnects", notFound, Queues, []string{"queues/"}},
		// Deleted between its quick connects and its email addresses being listed
		{"ListQueueEmailAddresses", notFound, Queues, []string{"queues/"}},
		{"DescribeSecurityProfile", notFound, SecurityProfiles, []string{"security-profiles/"}},
		// Deleted between being described and its permissions listed
		{"ListSecurityProfilePermissions", notFound, SecurityProfiles, []string{"security-profiles/"}},
		{"DescribePhoneNumber", notFound, PhoneNumbers, []string{"phone-numbers/"}},
	}
	for _, tt := range tests {
		t.Run(tt.method+"/"+tt.err.(smithy.APIError).ErrorCode(), func(t *testing.T) {
			out := t.TempDir()
			cb := ConnectBackup{
				Svc:             failing(tt.method, tt.err),
				TheWriter:       &FileWriter{BasePath: out},
				RawFlow:         true,
				ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
				tally:           newTally(),
			}
			if err := cb.Backup(context.Background()); err != nil {
				t.Fatalf("Backup() = %v, want nil: the item is skipped", err)
			}
			if got, want := listFiles(t, out), goldenWithout(t, tt.missing...); !slices.Equal(got, want) {
				t.Errorf("files written\ngot:  %q\nwant: %q", got, want)
			}
			if cb.tally.skipped[tt.kind] != 1 || cb.tally.failed[tt.kind] != 0 {
				t.Errorf("%s: %d skipped, %d failed, want 1 and 0", tt.kind, cb.tally.skipped[tt.kind], cb.tally.failed[tt.kind])
			}
		})
	}
}

// pathErrWriter fails every write the way a file write fails: with the file's path, which for a user holds the
// username
type pathErrWriter struct{ failingWriter }

func (pathErrWriter) write(interface{}) error {
	return &fs.PathError{Op: "open", Path: filepath.Join("backup", "users", "example.user.json"), Err: fs.ErrPermission}
}

// TestBackupUserErrorsHaveNoUsername checks a user's failure names the user by ID: usernames stay out of the logs
func TestBackupUserErrorsHaveNoUsername(t *testing.T) {
	cb := ConnectBackup{
		Svc:             failing("DescribeUser", errBoom),
		TheWriter:       pathErrWriter{},
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
	}
	err := cb.backupUsers(context.Background())
	if !errors.Is(err, errBoom) {
		t.Fatalf("backupUsers() = %v, want it to wrap %v", err, errBoom)
	}
	if !strings.Contains(err.Error(), testUserID) || strings.Contains(err.Error(), "example.user") {
		t.Errorf("describe error %q: want the user's ID and no username", err)
	}

	cb.Svc = &fakeConnect{}
	err = cb.backupUsers(context.Background())
	if !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("backupUsers() = %v, want it to wrap %v", err, fs.ErrPermission)
	}
	if !strings.Contains(err.Error(), testUserID) || strings.Contains(err.Error(), "example.user") {
		t.Errorf("write error %q: want the user's ID and no username", err)
	}
}

// TestWithoutPath checks an S3 write's error loses the object's name, on the way there or refused, and keeps what
// PermissionHint and the like look for
func TestWithoutPath(t *testing.T) {
	denied := &smithy.GenericAPIError{Code: "AccessDenied", Message: "not authorized on arn:aws:s3:::example-bucket/users/example.user.json"}
	for _, tt := range []struct{ err, want error }{
		{&url.Error{Op: "Put", URL: "https://example-bucket.s3.amazonaws.com/users/example.user.json", Err: errBoom}, errBoom},
		{denied, denied},
	} {
		got := withoutPath(fmt.Errorf("operation error S3: PutObject, %w", tt.err))
		if !errors.Is(got, tt.want) || strings.Contains(got.Error(), "example.user") {
			t.Errorf("withoutPath(%v) = %v, want it to wrap %v without the object's name", tt.err, got, tt.want)
		}
	}
	if got := withoutPath(denied).Error(); !strings.Contains(got, "AccessDenied") {
		t.Errorf("%q doesn't give the code", got)
	}
}
