package connect_backup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// goldenBackup is the backup TestBackupGolden checks: one of each object, from the fixtures' instance
var goldenBackup = filepath.Join("testdata", "golden", testInstanceID)

// sourceIDPrefix starts every fixture ID of the source instance, and of no target object
const sourceIDPrefix = "00000000-0000-0000-0000-"

// targetFrom is a fake target holding an object of the same name, with its own ID (targetID), for each object of the
// given types in the golden backup, and the child hours the backed-up hours name (the backup has no file for them)
func targetFrom(t *testing.T, elements ...ConnectElement) *fakeTarget {
	t.Helper()
	f := &fakeTarget{objects: map[ConnectElement][]objectRef{}, parents: map[string]string{}}
	cr := ConnectRestore{}
	for _, element := range elements {
		files, err := cr.listFolder(context.Background(), filepath.Join(goldenBackup, string(element)))
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range files {
			data, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			r, err := backedUpRef(element, data)
			if err != nil {
				t.Fatalf("%s: %v", file, err)
			}
			f.objects[element] = append(f.objects[element], objectRef{id: targetID(r.id), name: r.name, own: r.own})
		}
		if element == HoursOfOperation {
			f.objects[element] = append(f.objects[element], targetChildHours()...)
		}
	}
	return f
}

// targetChildHours are the target's child hours, of the names the backed-up hours give theirs
func targetChildHours() []objectRef {
	var out []objectRef
	for _, c := range slices.Concat(testChildHoursPages()...) {
		name := aws.ToString(c.Name)
		out = append(out, objectRef{id: targetID(aws.ToString(c.Id)), name: name, own: name})
	}
	return out
}

// restorable are the types RestoreBackup makes from the golden backup; the rest must be in the target already (a
// prompt can be made only from a backup in S3: TestRestorePromptCreate)
var (
	restorable = []ConnectElement{HoursOfOperation, UserHierarchyGroups, Flows, Queues, RoutingProfiles, Users,
		QuickConnects, FlowModules, SecurityProfiles, AgentStatuses, PredefinedAttributes, TaskTemplates, Views,
		EvaluationForms, Rules, Vocabularies, EmailAddresses, Metrics, ExtractionDefinitions, TestCases, Workspaces,
		DataTables}
	notRestorable = []ConnectElement{Prompts, PhoneNumbers}
)

// TestRestoreBackupIntoAnotherInstance restores the whole golden backup into an instance holding an object of the same
// name for each: everything is restored in place, and no call names the source instance or any of its objects
func TestRestoreBackupIntoAnotherInstance(t *testing.T) {
	target := targetFrom(t, append(slices.Clone(restorable), notRestorable...)...)
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: goldenBackup, ConnectSvc: target}
	if err := cr.RestoreBackup(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(target.writes) == 0 {
		t.Fatal("nothing restored")
	}
	noSourceIDs(t, target.writes)
	for _, w := range target.writes {
		if strings.HasPrefix(reflect.TypeOf(w).Elem().Name(), "Create") &&
			reflect.TypeOf(w).Elem().Name() != "CreateHoursOfOperationOverrideInput" {
			t.Errorf("%T: an object the target has was made again", w)
		}
	}
	names := target.writeNames()
	for _, want := range []string{"UpdateAgentStatus", "UpdatePredefinedAttribute", "AssociateUserProficiencies",
		"UpdateRoutingProfileAgentAvailabilityTimer", "UpdateHoursOfOperation", "UpdateUserHierarchyStructure", "UpdateUserHierarchyGroupName",
		"UpdateQueueName", "AssociateQueueQuickConnects", "UpdateRoutingProfileName", "AssociateRoutingProfileQueues",
		"UpdateUserRoutingProfile", "UpdateQuickConnectName", "UpdateQuickConnectConfig", "UpdateContactFlowModuleContent",
		"UpdateSecurityProfile", "UpdateContactFlowContent", "UpdatePhoneNumberMetadata", "AssociatePhoneNumberContactFlow",
		"UpdatePrompt", "UpdateAuthenticationProfile", "UpdateTaskTemplate", "UpdateViewMetadata", "UpdateViewContent",
		"UpdateEvaluationForm", "ActivateEvaluationForm", "UpdateRule", "AssociateDefaultVocabulary", "UpdateEmailAddressMetadata",
		"AssociateEmailAddressAlias", "UpdateQueueOutboundEmailConfig", "AssociateQueueEmailAddresses",
		"UpdateMetricContent", "UpdateMetricMetadata", "UpdateExtractionDefinition", "UpdateTestCase",
		"UpdateWorkspaceMetadata", "ImportWorkspaceMedia", "UpdateWorkspacePage", "AssociateWorkspace", "UpdateWorkspaceVisibility"} {
		if !slices.Contains(names, want) {
			t.Errorf("no %s in %q", want, names)
		}
	}
	// The order is the dependency order: hours, then routing profiles, users and quick connects, then the queues that
	// list the quick connects
	for _, pair := range [][2]string{{"UpdateHoursOfOperation", "UpdateRoutingProfileName"},
		{"UpdateRoutingProfileName", "UpdateUserRoutingProfile"}, {"UpdateUserRoutingProfile", "UpdateQuickConnectConfig"},
		{"UpdateQuickConnectConfig", "AssociateQueueQuickConnects"},
		{"AssociateEmailAddressAlias", "UpdateQueueOutboundEmailConfig"}} {
		if i, j := slices.Index(names, pair[0]), slices.Index(names, pair[1]); i > j {
			t.Errorf("%s before %s: %q", pair[1], pair[0], names)
		}
	}
	// Task templates are restored once the flows they name are published
	if i, j := slices.Index(names, "UpdateContactFlowContent"), slices.Index(names, "UpdateTaskTemplate"); i > j {
		t.Errorf("task template restored before the flows: %q", names)
	}
	// Flows are published last, but for the phone numbers routed to them and the vocabularies, which nothing waits for
	if i, j := slices.Index(names, "UpdateContactFlowContent"), slices.Index(names, "UpdatePhoneNumberMetadata"); i > j {
		t.Errorf("phone number restored before the flows: %q", names)
	}
	if i := slices.Index(names, "UpdatePhoneNumberMetadata"); i >= 0 {
		for _, n := range names[i:] {
			if !strings.Contains(n, "PhoneNumber") && n != "TagResource" && n != "AssociateDefaultVocabulary" {
				t.Errorf("%s after the phone number, want only the vocabularies after it: %q", n, names)
			}
		}
	}
	for _, w := range target.writes {
		if in, ok := w.(*connect.UpdateUserRoutingProfileInput); ok && aws.ToString(in.RoutingProfileId) != targetID(testProfileID) {
			t.Errorf("user's routing profile %s, want the target's %s", aws.ToString(in.RoutingProfileId), targetID(testProfileID))
		}
		if in, ok := w.(*connect.UpdateUserSecurityProfilesInput); ok && !slices.Equal(in.SecurityProfileIds, []string{targetID(testSecProfileID)}) {
			t.Errorf("user's security profiles %q, want the target's", in.SecurityProfileIds)
		}
		if in, ok := w.(*connect.UpdateSecurityProfileInput); ok && (len(in.AllowedFlowModules) != 1 ||
			aws.ToString(in.AllowedFlowModules[0].FlowModuleId) != targetID(testModuleID)) {
			t.Errorf("security profile's flow modules %s, want the target's %s", dump(reflect.ValueOf(in.AllowedFlowModules)),
				targetID(testModuleID))
		}
		if in, ok := w.(*connect.UpdatePromptInput); ok && (in.S3Uri != nil || in.Name != nil) {
			t.Errorf("prompt's audio or name written, though the target's are the backup's: %s", describeCalls([]any{in}))
		}
		if in, ok := w.(*connect.AssociateUserProficienciesInput); ok && aws.ToString(in.UserId) != targetID(testUserID) {
			t.Errorf("proficiencies given to user %s, want the target's %s", aws.ToString(in.UserId), targetID(testUserID))
		}
		if in, ok := w.(*connect.AssociateRoutingProfileQueuesInput); ok && in.ManualAssignmentQueueConfigs != nil &&
			(len(in.ManualAssignmentQueueConfigs) != 1 ||
				aws.ToString(in.ManualAssignmentQueueConfigs[0].QueueReference.QueueId) != targetID(testQueueID)) {
			t.Errorf("routing profile's manual assignment queues %s, want the target's %s",
				dump(reflect.ValueOf(in.ManualAssignmentQueueConfigs)), targetID(testQueueID))
		}
		if in, ok := w.(*connect.UpdateTaskTemplateInput); ok && aws.ToString(in.TaskTemplateId) == targetID(testTaskTemplateID) &&
			(aws.ToString(in.ContactFlowId) != targetID(testFlowID) || aws.ToString(in.SelfAssignFlowId) != targetID(testFlowID) ||
				in.ContactHooks == nil || aws.ToString(in.ContactHooks.WrapUpFlowId) != targetID(testModuleID)) {
			t.Errorf("task template's flows %s", describeCalls([]any{in}))
		}
		if in, ok := w.(*connect.AssociateQueueQuickConnectsInput); ok {
			want := []string{targetID(testQuickID), targetID(testQueueQuickID)}
			if !slices.Equal(in.QuickConnectIds, want) {
				t.Errorf("queue's quick connects %q, want the target's %q", in.QuickConnectIds, want)
			}
		}
		// The rule's task action starts the target's flow and its notification goes to the target's user
		if in, ok := w.(*connect.UpdateRuleInput); ok && aws.ToString(in.Name) == "example-rule" {
			if got := ruleRefs(in.Actions); !slices.Equal(got, []string{targetID(testFlowID), targetID(testUserID)}) {
				t.Errorf("rule's flow and user %q, want the target's", got)
			}
		}
		// The active form is restored as a new version (the target's is locked), which is activated
		if in, ok := w.(*connect.UpdateEvaluationFormInput); ok && !aws.ToBool(in.CreateNewVersion) {
			t.Errorf("evaluation form %s updated in place, want a new version of the target's locked one",
				aws.ToString(in.EvaluationFormId))
		}
		if in, ok := w.(*connect.ActivateEvaluationFormInput); ok && (aws.ToString(in.EvaluationFormId) !=
			targetID(testEvaluationFormID) || in.EvaluationFormVersion != 2) {
			t.Errorf("activated evaluation form %s version %d, want the target's %s version 2",
				aws.ToString(in.EvaluationFormId), in.EvaluationFormVersion, targetID(testEvaluationFormID))
		}
	}
	// Only the backed-up form that was active is activated; the draft is left a draft
	if n := strings.Count(strings.Join(names, " "), "ActivateEvaluationForm"); n != 1 {
		t.Errorf("%d evaluation forms activated, want 1: %q", n, names)
	}
	// Rules after the forms an automated evaluation can name, the flows a task starts and the extraction definitions; test
	// cases after the flows; custom metrics after the queues
	for _, pair := range [][2]string{{"UpdateEvaluationForm", "UpdateRule"}, {"UpdateContactFlowContent", "UpdateRule"},
		{"UpdateContactFlowContent", "UpdateTestCase"}, {"UpdateQueueName", "UpdateMetricContent"},
		{"UpdateExtractionDefinition", "UpdateRule"}} {
		if i, j := slices.Index(names, pair[0]), slices.Index(names, pair[1]); i > j {
			t.Errorf("%s before %s: %q", pair[1], pair[0], names)
		}
	}
}

// ruleRefs lists the flow each task action of actions starts and the users each notification goes to, in order
func ruleRefs(actions []types.RuleAction) []string {
	var out []string
	for _, a := range actions {
		if a.TaskAction != nil {
			out = append(out, aws.ToString(a.TaskAction.ContactFlowId))
		}
		if a.SendNotificationAction != nil && a.SendNotificationAction.Recipient != nil {
			out = append(out, a.SendNotificationAction.Recipient.UserIds...)
		}
	}
	return out
}

// TestRestoreBackupCreateMissing restores the golden backup into an instance holding only what restore can't make:
// without --create-missing it changes nothing and names what's missing; with it, each object is made in dependency
// order and what refers to it names the new object
func TestRestoreBackupCreateMissing(t *testing.T) {
	target := targetFrom(t, notRestorable...)
	target.objects[HoursOfOperation] = targetChildHours()
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: goldenBackup, ConnectSvc: target}
	err := cr.RestoreBackup(context.Background())
	if !errors.Is(err, ErrUnmapped) || !strings.Contains(err.Error(), `queues "example-queue"`) ||
		!strings.Contains(err.Error(), "--create-missing") {
		t.Fatalf("RestoreBackup() = %v, want ErrUnmapped naming the missing queue", err)
	}
	if len(target.writes) != 0 {
		t.Fatalf("changed the instance: %q", target.writeNames())
	}

	cr = ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: goldenBackup, ConnectSvc: target,
		CreateMissing: true}
	if err := cr.RestoreBackup(context.Background()); err != nil {
		t.Fatal(err)
	}
	// A flow is first made with its content as backed up, saved, and mapped when it's published
	noSourceIDs(t, slices.DeleteFunc(slices.Clone(target.writes), func(w any) bool {
		_, ok := w.(*connect.CreateContactFlowInput)
		return ok
	}))
	var creates []string
	made := map[string]string{}
	for _, name := range target.writeNames() {
		if strings.HasPrefix(name, "Create") && name != "CreateHoursOfOperationOverride" {
			creates = append(creates, name)
		}
	}
	// One of each but the quick connects, of which the backup has three (the phone number one, naming no flow, before the
	// flow is published and the two naming it after), and of the agent statuses only the custom one
	// (the target has none at all; the instance's own two are skipped)
	want := []string{"CreateEmailAddress", "CreateEmailAddress", "CreateEmailAddress", "CreateAgentStatus",
		"CreatePredefinedAttribute", "CreatePredefinedAttribute", "CreateView",
		"CreateView", "CreateView", "CreateDataTable", "CreateDataTable", "CreateDataTableAttribute",
		"CreateDataTableAttribute", "CreateVocabulary", "CreateVocabulary", "CreateHoursOfOperation", "CreateUserHierarchyGroup", "CreateSecurityProfile",
		"CreateContactFlow", "CreateTaskTemplate", "CreateTaskTemplate", "CreateQueue", "CreateRoutingProfile",
		"CreateUser", "CreateQuickConnect", "CreateContactFlowModule", "CreateQuickConnect", "CreateQuickConnect",
		"CreateContactFlowModuleVersion", "CreateContactFlowModuleAlias", "CreateContactFlowVersion",
		"CreateContactFlowVersion", "CreateContactFlowAlias", "CreateContactFlowAlias",
		"CreateEvaluationForm", "CreateEvaluationForm", "CreateMetric", "CreateMetric", "CreateMetric",
		"CreateExtractionDefinition", "CreateExtractionDefinition", "CreateTestCase", "CreateTestCase", "CreateTestCase",
		"CreateRule", "CreateRule",
		"CreateWorkspace", "CreateWorkspace", "CreateWorkspacePage"} // its HOME page is there, so it's updated
	if !slices.Equal(creates, want) {
		t.Errorf("made %q, want %q", creates, want)
	}
	// The fake numbers what it makes in order, the hours' overrides among them
	n := 0
	var madeQuickConnects []string
	for _, w := range target.writes {
		name := reflect.TypeOf(w).Elem().Name()
		if strings.HasPrefix(name, "Create") {
			n++
			made[name] = fmt.Sprintf("22222222-2222-2222-2222-%012d", n)
			if name == "CreateQuickConnectInput" {
				madeQuickConnects = append(madeQuickConnects, made[name])
			}
		}
	}
	if len(madeQuickConnects) != 3 {
		t.Fatalf("made %d quick connects, want 3: %q", len(madeQuickConnects), target.writeNames())
	}
	for _, w := range target.writes {
		switch in := w.(type) {
		case *connect.CreateContactFlowInput:
			if in.Status != types.ContactFlowStatusSaved {
				t.Errorf("flow made with status %q, want SAVED until it's published", in.Status)
			}
		case *connect.CreateAgentStatusInput:
			if aws.ToString(in.Name) != "example-agent-status" {
				t.Errorf("agent status %q made, want only the custom one", aws.ToString(in.Name))
			}
		case *connect.CreateHoursOfOperationInput:
			if len(in.ParentHoursOfOperationConfigs) != 0 {
				t.Error("hours made with their parents, before every hours exists")
			}
		case *connect.CreateUserInput:
			if got := aws.ToString(in.RoutingProfileId); got != made["CreateRoutingProfileInput"] {
				t.Errorf("user made with routing profile %s, want the one made, %s", got, made["CreateRoutingProfileInput"])
			}
			if !slices.Equal(in.SecurityProfileIds, []string{made["CreateSecurityProfileInput"]}) {
				t.Errorf("user made with security profiles %q, want the one made, %s", in.SecurityProfileIds,
					made["CreateSecurityProfileInput"])
			}
		case *connect.CreateTaskTemplateInput:
			// Made naming the flow made just before it (Connect refuses a template naming none), but not the wrap-up
			// module, made later
			if aws.ToString(in.Name) == "example-task-template" &&
				(aws.ToString(in.ContactFlowId) != made["CreateContactFlowInput"] || in.ContactHooks != nil) {
				t.Errorf("task template made as %s, want the flow made and no wrap-up module", describeCalls([]any{in}))
			}
		case *connect.UpdateTaskTemplateInput:
			if aws.ToString(in.Name) == "example-task-template" && (aws.ToString(in.ContactFlowId) != made["CreateContactFlowInput"] ||
				aws.ToString(in.SelfAssignFlowId) != made["CreateContactFlowInput"] || in.ContactHooks == nil ||
				aws.ToString(in.ContactHooks.WrapUpFlowId) != made["CreateContactFlowModuleInput"]) {
				t.Errorf("task template restored as %s, want the flow and module made, %s and %s", describeCalls([]any{in}),
					made["CreateContactFlowInput"], made["CreateContactFlowModuleInput"])
			}
		case *connect.CreateSecurityProfileInput:
			if len(in.AllowedFlowModules) != 0 {
				t.Error("security profile made with its flow modules, before they're made")
			}
		case *connect.UpdateSecurityProfileInput:
			if aws.ToString(in.SecurityProfileId) != made["CreateSecurityProfileInput"] || len(in.AllowedFlowModules) != 1 ||
				aws.ToString(in.AllowedFlowModules[0].FlowModuleId) != made["CreateContactFlowModuleInput"] {
				t.Errorf("security profile %s restored with flow modules %s, want the profile and module made, %s and %s",
					aws.ToString(in.SecurityProfileId), dump(reflect.ValueOf(in.AllowedFlowModules)),
					made["CreateSecurityProfileInput"], made["CreateContactFlowModuleInput"])
			}
		case *connect.CreateRoutingProfileInput:
			if got := aws.ToString(in.DefaultOutboundQueueId); got != made["CreateQueueInput"] {
				t.Errorf("routing profile made with outbound queue %s, want the one made, %s", got, made["CreateQueueInput"])
			}
		case *connect.UpdateContactFlowContentInput:
			if got := aws.ToString(in.ContactFlowId); got != made["CreateContactFlowInput"] {
				t.Errorf("flow content written to %s, want the flow made, %s", got, made["CreateContactFlowInput"])
			}
		case *connect.CreateRuleInput:
			if aws.ToString(in.Name) == "example-rule" {
				want := []string{made["CreateContactFlowInput"], made["CreateUserInput"]}
				if got := ruleRefs(in.Actions); !slices.Equal(got, want) {
					t.Errorf("rule made with flow and user %q, want the ones made, %q", got, want)
				}
			}
		case *connect.AssociateWorkspaceInput:
			want := []string{targetInstanceArn + "/agent/" + made["CreateUserInput"],
				targetInstanceArn + "/routing-profile/" + made["CreateRoutingProfileInput"]}
			if !slices.Equal(in.ResourceArns, want) {
				t.Errorf("workspace assigned to %q, want the user and routing profile made, %q", in.ResourceArns, want)
			}
		case *connect.CreateTestCaseInput:
			if got := aws.ToString(in.EntryPoint.ChatEntryPointParameters.FlowId); got != made["CreateContactFlowInput"] {
				t.Errorf("test case made to start at flow %s, want the one made, %s", got, made["CreateContactFlowInput"])
			}
		case *connect.UpdateMetricContentInput:
			// The edited metric's saved definition alone: the others were made whole
			if !strings.HasSuffix(aws.ToString(in.MetricId), metricSaved) {
				t.Errorf("metric %s, which this restore made, was restored again", aws.ToString(in.MetricId))
			}
		case *connect.UpdateRuleInput, *connect.UpdateEvaluationFormInput, *connect.UpdateExtractionDefinitionInput:
			t.Errorf("%T: a rule, form or extraction definition this restore made was restored again", in)
		case *connect.ActivateEvaluationFormInput:
			// The first form made, the active one (the backup's files are read in name order)
			if in.EvaluationFormVersion != 1 {
				t.Errorf("activated version %d of the form made, want 1", in.EvaluationFormVersion)
			}
		case *connect.CreateQuickConnectInput:
			c := in.QuickConnectConfig
			if u := c.UserConfig; u != nil && aws.ToString(u.UserId) != made["CreateUserInput"] {
				t.Errorf("user quick connect made for user %s, want the one made, %s", aws.ToString(u.UserId), made["CreateUserInput"])
			}
			if q := c.QueueConfig; q != nil && aws.ToString(q.QueueId) != made["CreateQueueInput"] {
				t.Errorf("queue quick connect made for queue %s, want the one made, %s", aws.ToString(q.QueueId), made["CreateQueueInput"])
			}
		case *connect.AssociateQueueQuickConnectsInput:
			// The user and queue quick connects, the second and third made (the backup's files are read in name order)
			if want := madeQuickConnects[1:]; !slices.Equal(in.QuickConnectIds, []string{want[1], want[0]}) {
				t.Errorf("queue's quick connects %q, want the ones made, %q", in.QuickConnectIds, want)
			}
		}
	}
	if !slices.Contains(target.writeNames(), "AssociateQueueQuickConnects") {
		t.Errorf("the queue made never got its quick connects: %q", target.writeNames())
	}
}

// TestRestoreBackupQuickConnectWaitsForFlow restores into an instance a stopped restore left with the flow only saved:
// the quick connects naming it are restored after it's published, whether they're there or have to be made, and the
// queue after them
func TestRestoreBackupQuickConnectWaitsForFlow(t *testing.T) {
	for _, there := range []bool{true, false} {
		t.Run(fmt.Sprintf("quick connects there %v", there), func(t *testing.T) {
			target := targetFrom(t, append(slices.Clone(restorable), notRestorable...)...)
			target.saved = map[string]bool{targetID(testFlowID): true}
			last := "UpdateQuickConnectConfig"
			if !there {
				target.objects[QuickConnects], last = nil, "CreateQuickConnect"
			}
			cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true,
				Source: goldenBackup, ConnectSvc: target, CreateMissing: true}
			if err := cr.RestoreBackup(context.Background()); err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, n := range target.writeNames() {
				if n == last || n == "UpdateContactFlowContent" || n == "AssociateQueueQuickConnects" {
					got = append(got, n)
				}
			}
			// Later writes of the flow's content (its versions) don't matter here
			want := []string{last, "UpdateContactFlowContent", last, last, "AssociateQueueQuickConnects"}
			if len(got) < len(want) || !slices.Equal(got[:len(want)], want) {
				t.Errorf("calls %q, want them to start %q", got, want)
			}
		})
	}
}

// TestRestoreBackupFlowNamesWaitingQuickConnect refuses, before anything changes, a flow naming a quick connect that
// can only be made once that flow is published. Where the instance has the flow published already, the quick connect
// is made before it, and the flow names the one made.
func TestRestoreBackupFlowNamesWaitingQuickConnect(t *testing.T) {
	root := copyGoldenBackup(t)
	files, err := filepath.Glob(filepath.Join(root, string(Flows), "*.json"))
	if err != nil || len(files) != 1 {
		t.Fatalf("the golden backup's flows: %q, %v; want one", files, err)
	}
	data, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	var flow map[string]any
	if err := json.Unmarshal(data, &flow); err != nil {
		t.Fatal(err)
	}
	flow["Content"] = `{"QuickConnect":"` + testInstanceArn + "/transfer-destination/" + testQuickID + `"}`
	if data, err = json.Marshal(flow); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(files[0], data, 0o600); err != nil {
		t.Fatal(err)
	}
	restore := func(elements ...ConnectElement) (*fakeTarget, error) {
		target := targetFrom(t, elements...)
		target.objects[HoursOfOperation] = targetChildHours()
		cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: root,
			ConnectSvc: target, CreateMissing: true}
		return target, cr.RestoreBackup(context.Background())
	}
	target, err := restore(notRestorable...)
	if !errors.Is(err, ErrUnmapped) || !strings.Contains(err.Error(), "quick connect "+testQuickID) {
		t.Errorf("RestoreBackup() = %v, want ErrUnmapped naming the quick connect", err)
	}
	if len(target.writes) != 0 {
		t.Errorf("changed the instance: %q", target.writeNames())
	}

	target, err = restore(append(slices.Clone(notRestorable), Flows)...)
	if err != nil {
		t.Fatalf("with the flow published in the instance: %v", err)
	}
	names := target.writeNames()
	if i, j := slices.Index(names, "CreateQuickConnect"), slices.Index(names, "UpdateContactFlowContent"); i < 0 || j < i {
		t.Errorf("quick connects made after the flow that names one: %q", names)
	}

	// In the backup's own instance a reference is otherwise kept as it is, whether or not what it names is there
	m := &mapper{source: instanceARN{id: testInstanceID}, target: instanceARN{id: testInstanceID},
		waiting: map[string]bool{testQuickID: true}}
	if _, err := m.refID(context.Background(), QuickConnects, aws.String(testQuickID), ""); !errors.Is(err, ErrUnmapped) {
		t.Errorf("in the same instance, refID() = %v, want ErrUnmapped", err)
	}
}

// TestRestoreBackupDryRun prints the calls a whole-backup restore would make and makes none
func TestRestoreBackupDryRun(t *testing.T) {
	target := targetFrom(t, notRestorable...)
	target.objects[HoursOfOperation] = targetChildHours()
	var out bytes.Buffer
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: goldenBackup, ConnectSvc: target,
		CreateMissing: true, DryRun: true, Out: &out}
	if err := cr.RestoreBackup(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(target.writes) != 0 {
		t.Errorf("a dry run changed the instance: %q", target.writeNames())
	}
	for _, want := range []string{"would call CreateQueue ", "would call UpdateContactFlowContent ",
		"would call CreateQuickConnect ", "would call CreateEvaluationForm ", "would call ActivateEvaluationForm ",
		"would call CreateRule ", "would call CreateMetric ", "would call CreateExtractionDefinition ",
		"would call CreateTestCase ", "would call CreateWorkspace ", "would call CreateWorkspacePage ",
		"would call CreateVocabulary ", "would call AssociateDefaultVocabulary ",
		"would call CreateEmailAddress ", "would call AssociateEmailAddressAlias ",
		"would call UpdateQueueOutboundEmailConfig ", "email addresses with backup ID " + testEmailID + ": backup ", `quick connects "example-quick-connect": backup ` + testQuickID + " → made as " + dryRunIDPrefix} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("dry run output has no %q:\n%s", want, out.String())
		}
	}
	// A user made isn't given its proficiencies again in place, nor an object made with its tags tagged again: only a task
	// template, made without, is (https://github.com/sethkor/connect-backup/issues/187)
	if n := strings.Count(out.String(), "would call AssociateUserProficiencies "); n != 1 {
		t.Errorf("dry run output has AssociateUserProficiencies %d times, want once:\n%s", n, out.String())
	}
	templates := 0
	for _, line := range strings.Split(out.String(), "\n") {
		if !strings.HasPrefix(line, "would call TagResource ") || !strings.Contains(line, "/"+dryRunIDPrefix) {
			continue
		}
		if strings.Contains(line, "/task-template/"+dryRunIDPrefix) {
			templates++
		} else {
			t.Errorf("the dry run makes an object with its tags and tags it again: %s", line)
		}
	}
	if templates != 1 {
		t.Errorf("dry run output tags a task template it makes %d times, want once:\n%s", templates, out.String())
	}
	for _, a := range testEmailAddresses() {
		if strings.Contains(out.String(), aws.ToString(a.EmailAddress)) {
			t.Errorf("dry run output names the email address %s", aws.ToString(a.EmailAddressId))
		}
	}
}

// TestRestoreBackupFromS3 restores a whole backup from S3, listing its folders there
func TestRestoreBackupFromS3(t *testing.T) {
	s3Fake := newFakeS3()
	err := filepath.WalkDir(goldenBackup, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(goldenBackup, p)
		if err != nil {
			return err
		}
		s3Fake.objects[testBucket+"\x00prefix/"+testInstanceID+"/"+filepath.ToSlash(rel)] = data
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	target := targetFrom(t, append(slices.Clone(restorable), notRestorable...)...)
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: "s3://" + testBucket + "/prefix/" + testInstanceID + "/",
		ConnectSvc: target, S3Svc: s3Fake}
	if err := cr.RestoreBackup(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(target.writeNames(), "UpdateQueueName") {
		t.Errorf("no queue restored from S3: %q", target.writeNames())
	}
}

// TestRestoreIntoAnotherInstanceAmbiguous refuses a name the target has twice, changing nothing
func TestRestoreIntoAnotherInstanceAmbiguous(t *testing.T) {
	target := targetFrom(t, append(slices.Clone(restorable), notRestorable...)...)
	target.objects[Queues] = append(target.objects[Queues], objectRef{id: targetID(testAgentQueueID), name: "example-queue", own: "example-queue"})
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: goldenBackup, ConnectSvc: target}
	err := cr.RestoreBackup(context.Background())
	if !errors.Is(err, ErrUnmapped) || !strings.Contains(err.Error(), `2 of queues "example-queue"`) {
		t.Errorf("RestoreBackup() = %v, want ErrUnmapped for the queue named twice", err)
	}
	if len(target.writes) != 0 {
		t.Errorf("changed the instance: %q", target.writeNames())
	}
}

// TestRestoreFlowIntoAnotherInstance restores one flow over the target's flow of its name, and refuses, saying how to
// make it, when there's none
func TestRestoreFlowIntoAnotherInstance(t *testing.T) {
	source := filepath.Join(goldenBackup, string(Flows), "example-flow.json")
	// Its content names a queue, a flow module, a prompt and a phone number
	names := []ConnectElement{Queues, FlowModules, Prompts, PhoneNumbers}
	target := targetFrom(t, append(slices.Clone(names), Flows)...)
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: source, Element: Flows, ConnectSvc: target}
	if err := cr.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got, want := target.writeNames(), []string{"UpdateContactFlowContent", "TagResource"}; !slices.Equal(got, want) {
		t.Fatalf("calls %q, want %q", got, want)
	}
	noSourceIDs(t, target.writes)
	if in := target.writes[0].(*connect.UpdateContactFlowContentInput); aws.ToString(in.ContactFlowId) != targetID(testFlowID) {
		t.Errorf("updated flow %s, want the target's %s", aws.ToString(in.ContactFlowId), targetID(testFlowID))
	}

	noFlow := targetFrom(t, names...)
	cr = ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: source, Element: Flows, ConnectSvc: noFlow}
	err := cr.Restore(context.Background())
	if !errors.Is(err, ErrUnmapped) || !strings.Contains(err.Error(), `--create "example-flow"`) {
		t.Errorf("Restore() = %v, want ErrUnmapped saying to use --create", err)
	}
	if len(noFlow.writes) != 0 {
		t.Errorf("changed the instance: %q", noFlow.writeNames())
	}
}

// TestMapContent maps the ARNs in a flow's content to the target, and leaves those outside the source instance alone
func TestMapContent(t *testing.T) {
	target := targetFrom(t, Queues, Flows, Users, PhoneNumbers, TaskTemplates, Views, DataTables)
	target.lambdas = []string{"arn:aws:lambda:eu-west-1:111111111111:function:example-fn"}
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: filepath.Join(goldenBackup, "flows", "x.json"),
		ConnectSvc: target}
	m := cr.mapper(aws.String(testInstanceArn))

	src := func(rest string) string { return testInstanceArn + rest }
	tgt := func(rest string) string { return targetInstanceArn + rest }
	content := strings.Join([]string{
		src("/queue/" + testQueueID),
		src("/queue/agent/" + testUserID),
		src("/contact-flow/"+testFlowID) + ":$SAVED",
		src("/phone-number/" + testPhoneID),
		src("/task-template/" + testTaskTemplateID),
		src("/view/"+testViewID) + ":$LATEST",
		src("/data-table/" + testDataTableID),
		src(""),
		"arn:aws:connect:us-east-1:000000000000:phone-number/" + testPhoneID,
		"arn:aws:lambda:us-east-1:000000000000:function:example-fn:live",
		"arn:aws:lambda:us-east-1:999999999999:function:shared-fn",
		testLexV2AliasArn,
	}, " ")
	want := strings.Join([]string{
		tgt("/queue/" + targetID(testQueueID)),
		tgt("/queue/agent/" + targetID(testUserID)),
		tgt("/contact-flow/"+targetID(testFlowID)) + ":$SAVED",
		tgt("/phone-number/" + targetID(testPhoneID)),
		tgt("/task-template/" + targetID(testTaskTemplateID)),
		tgt("/view/"+targetID(testViewID)) + ":$LATEST",
		tgt("/data-table/" + targetID(testDataTableID)),
		targetInstanceArn,
		"arn:aws:connect:eu-west-1:111111111111:phone-number/" + targetID(testPhoneID),
		"arn:aws:lambda:eu-west-1:111111111111:function:example-fn:live",
		"arn:aws:lambda:us-east-1:999999999999:function:shared-fn",
		testLexV2AliasArn,
	}, " ")
	got, err := m.mapContent(context.Background(), &content)
	if err != nil {
		t.Fatal(err)
	}
	if *got != want {
		t.Errorf("mapContent() =\n%s\nwant\n%s", *got, want)
	}

	// Every ARN that can't be mapped is reported together
	bad := src("/prompt/"+testPromptID) + " " + src("/vocabulary/"+testQueueID) +
		" arn:aws:lambda:us-east-1:000000000000:function:other-fn"
	_, err = m.mapContent(context.Background(), &bad)
	if !errors.Is(err, ErrUnmapped) {
		t.Fatalf("mapContent() = %v, want ErrUnmapped", err)
	}
	for _, want := range []string{"prompts", "vocabulary", "other-fn"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q doesn't name %s", err, want)
		}
	}
}

// TestMapContentOtherIDs checks an ARN of the backed-up instance whose ID restore can't match is refused into another
// instance, rather than sent with that instance's prefix and this one's ID, but for one worked out as the flow runs
func TestMapContentOtherIDs(t *testing.T) {
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: filepath.Join(goldenBackup, "flows", "x.json"),
		ConnectSvc: targetFrom(t, Queues)}
	m := cr.mapper(aws.String(testInstanceArn))
	for _, id := range []string{"/queue/basic-queue", "/queue/agent/example.user", "/view/form_1"} {
		content := `{"Id":"` + testInstanceArn + id + `"}`
		if got, err := m.mapContent(context.Background(), &content); !errors.Is(err, ErrUnmapped) || !strings.Contains(err.Error(), id) {
			t.Errorf("mapContent(%s) = %v, %v, want ErrUnmapped naming it", content, aws.ToString(got), err)
		}
	}
	for _, rest := range []string{"/queue/$.Attributes.queue", "/queue/*", "/queue/{{$.Attributes.queue}}",
		"/queue/agent/{{$.Attributes.agent}}", "/queue/basic-{{$.Attributes.queue}}", "/metric/CONTACTS_HANDLED", ""} {
		content := `{"Id":"` + testInstanceArn + rest + `"}`
		got, err := m.mapContent(context.Background(), &content)
		if want := `{"Id":"` + targetInstanceArn + rest + `"}`; err != nil || *got != want {
			t.Errorf("mapContent(%s) = %v, %v, want %s", content, aws.ToString(got), err, want)
		}
	}
}

// TestBackupRootOfRelativeSource checks a file named from inside its folder has the backup's root, not that folder, as its
// root
func TestBackupRootOfRelativeSource(t *testing.T) {
	flows := filepath.Join("backup", "flows", "Sales.json")
	for source, want := range map[string]string{"Sales.json": "..", filepath.Join("flows", "Sales.json"): ".", flows: "backup",
		filepath.Join("..", "Sales.json"): filepath.Join("..", ".."), "s3://bucket/a/flows/Sales.json": "s3://bucket/a"} {
		cr := ConnectRestore{Source: source}
		if got := cr.backupRoot(); got != want {
			t.Errorf("backupRoot() of %s = %s, want %s", source, got, want)
		}
	}
}

// TestReadSourceTooLarge checks a file larger than a backup writes is refused, from a folder and from S3
func TestReadSourceTooLarge(t *testing.T) {
	old := maxBackupFile
	t.Cleanup(func() { maxBackupFile = old })
	maxBackupFile = 10
	s3Fake := newFakeS3()
	cr := ConnectRestore{S3Svc: s3Fake}
	file := filepath.Join(t.TempDir(), "a.json")
	for size, ok := range map[int]bool{10: true, 11: false} {
		data := bytes.Repeat([]byte("x"), size)
		s3Fake.objects[testBucket+"\x00a.json"] = data
		if err := os.WriteFile(file, data, 0o600); err != nil {
			t.Fatal(err)
		}
		for _, source := range []string{file, "s3://" + testBucket + "/a.json"} {
			if got, err := cr.readSource(context.Background(), source); (err == nil) != ok || ok && len(got) != size {
				t.Errorf("%d bytes: readSource(%s) = %d bytes, %v", size, source, len(got), err)
			}
		}
	}
}

// TestMapHierarchyGroupByPath matches a group by its path of names, not its name alone
func TestMapHierarchyGroupByPath(t *testing.T) {
	target := &fakeTarget{objects: map[ConnectElement][]objectRef{UserHierarchyGroups: {
		{id: "a", own: "Sales"}, {id: "b", own: "Team"}, {id: "c", own: "Support"}, {id: "d", own: "Team"},
	}}, parents: map[string]string{"b": "a", "d": "c"}}
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: filepath.Join(goldenBackup, "flows", "x.json"),
		ConnectSvc: target}
	m := cr.mapper(aws.String(testInstanceArn))
	id, err := m.refID(context.Background(), UserHierarchyGroups, aws.String(testGroupID), "Support"+groupPathSep+"Team")
	if err != nil {
		t.Fatal(err)
	}
	if aws.ToString(id) != "d" {
		t.Errorf("group Support / Team mapped to %s, want d", aws.ToString(id))
	}
}

// connectReads are ConnectAPI's calls that change nothing, which a dry run makes. A new one is added here once its API
// reference says so: a name that starts with Get or Search doesn't.
var connectReads = []string{
	"DescribeAgentStatus", "DescribeAuthenticationProfile", "DescribeContactFlow", "DescribeContactFlowModule",
	"DescribeDataTable", "DescribeEmailAddress", "DescribeEvaluationForm", "DescribeExtractionDefinition",
	"DescribeHoursOfOperation", "DescribeInstance", "DescribeMetric", "DescribeNotification",
	"DescribePhoneNumber", "DescribePredefinedAttribute", "DescribePrompt", "DescribeQueue",
	"DescribeQuickConnect", "DescribeRoutingProfile", "DescribeRule", "DescribeSecurityProfile",
	"DescribeTestCase", "DescribeTrafficDistributionGroup", "DescribeUser", "DescribeUserHierarchyGroup",
	"DescribeUserHierarchyStructure", "DescribeView", "DescribeVocabulary", "DescribeWorkspace",
	"GetCrossRegionRouting", "GetPromptFile", "GetTaskTemplate", "GetTrafficDistribution", "ListAgentStatuses",
	"ListApprovedOrigins", "ListAttachedFilesConfigurations", "ListAuthenticationProfiles", "ListBots",
	"ListChildHoursOfOperations", "ListContactFlowAliases", "ListContactFlowModuleAliases",
	"ListContactFlowModuleVersions", "ListContactFlowModules", "ListContactFlowVersions", "ListContactFlows",
	"ListDataTableAttributes", "ListDataTablePrimaryValues", "ListDataTableValues", "ListDataTables",
	"ListDefaultVocabularies", "ListEvaluationForms", "ListExtractionDefinitions", "ListFlowAssociations",
	"ListHoursOfOperationOverrides", "ListHoursOfOperations", "ListInstanceAttributes",
	"ListInstanceStorageConfigs", "ListInstances", "ListIntegrationAssociations", "ListLambdaFunctions",
	"ListLexBots", "ListMetrics", "ListNotifications", "ListPhoneNumbersV2", "ListPredefinedAttributes",
	"ListPrompts", "ListQueueEmailAddresses", "ListQueueQuickConnects", "ListQueues", "ListQuickConnects",
	"ListRoutingProfileManualAssignmentQueues", "ListRoutingProfileQueues", "ListRoutingProfiles", "ListRules",
	"ListSecurityKeys", "ListSecurityProfileAIAgents", "ListSecurityProfileApplications",
	"ListSecurityProfileFlowModules", "ListSecurityProfilePermissions", "ListSecurityProfiles",
	"ListTaskTemplates", "ListTestCases", "ListTrafficDistributionGroupUsers", "ListTrafficDistributionGroups",
	"ListUseCases", "ListUserHierarchyGroups", "ListUserProficiencies", "ListUsers", "ListViewVersions",
	"ListViews", "ListWorkspaceMedia", "ListWorkspacePages", "ListWorkspaces", "SearchContactFlows",
	"SearchEmailAddresses", "SearchVocabularies", "SearchWorkspaceAssociations",
}

// TestDryRunMakesNoChange checks the dry run's client catches every Connect call that isn't a read (connectReads): one it
// missed would reach the embedded client, here nil, and panic
func TestDryRunMakesNoChange(t *testing.T) {
	d := &dryRunConnect{out: &bytes.Buffer{}}
	api := reflect.TypeOf((*ConnectAPI)(nil)).Elem()
	v := reflect.ValueOf(d)
	for i := 0; i < api.NumMethod(); i++ {
		method := api.Method(i)
		if slices.Contains(connectReads, method.Name) {
			continue
		}
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("a dry run would make %s", method.Name)
				}
			}()
			in := reflect.New(method.Type.In(1).Elem())
			v.MethodByName(method.Name).Call([]reflect.Value{reflect.ValueOf(context.Background()), in})
		}()
	}
}

// TestIsNotFound tells a backup file that isn't there from one that couldn't be read: only the first is skipped
func TestIsNotFound(t *testing.T) {
	cr := ConnectRestore{S3Svc: newFakeS3()}
	_, fileErr := cr.readSource(context.Background(), filepath.Join(t.TempDir(), "missing.json"))
	_, s3Err := cr.readSource(context.Background(), "s3://"+testBucket+"/missing.json")
	for _, tt := range []struct {
		err  error
		want bool
	}{{fileErr, true}, {s3Err, true}, {errors.New("access denied"), false}} {
		if got := isNotFound(tt.err); got != tt.want {
			t.Errorf("isNotFound(%v) = %v, want %v", tt.err, got, tt.want)
		}
	}
}

// TestRestoreBackupSkipsOldListFiles restores a backup written into a folder an older version used, which still holds
// that version's quick-connects/quick-connects.json and prompts/prompts.json lists: neither list is an object of its
// type, and each is passed over
func TestRestoreBackupSkipsOldListFiles(t *testing.T) {
	root := filepath.Join(t.TempDir(), testInstanceID)
	err := filepath.WalkDir(goldenBackup, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(goldenBackup, p)
		if err != nil {
			return err
		}
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(root, rel), 0o755)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(root, rel), data, 0o600)
	})
	if err != nil {
		t.Fatal(err)
	}
	old := `[{"Id":"` + testQuickID + `","Name":"example-quick-connect","QuickConnectType":"USER"}]`
	if err := os.WriteFile(filepath.Join(root, string(QuickConnects), "quick-connects.json"), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	oldPrompts := `[{"Id":"` + testPromptID + `","Name":"example-prompt"}]`
	if err := os.WriteFile(filepath.Join(root, string(Prompts), "prompts.json"), []byte(oldPrompts), 0o600); err != nil {
		t.Fatal(err)
	}
	target := targetFrom(t, append(slices.Clone(restorable), notRestorable...)...)
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: root, ConnectSvc: target}
	if err := cr.RestoreBackup(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(strings.Join(target.writeNames(), " "), "UpdateQuickConnectConfig"); n != 3 {
		t.Errorf("%d quick connects restored, want the backup's 3: %q", n, target.writeNames())
	}
	if n := strings.Count(strings.Join(target.writeNames(), " "), "UpdatePrompt"); n != 1 {
		t.Errorf("%d UpdatePrompt calls, want 1 (the prompt, not the list): %q", n, target.writeNames())
	}
}

// TestRestoreBackupSkipsPromptAudioNotInS3 restores a local backup whose prompt's audio differs from the target's, or
// that --create-missing would make: Connect reads audio only from S3, so the prompt is skipped and everything else
// restored, and the restore ends with ErrSkipped naming it. A flow naming a prompt the target lacks would refuse the
// restore, so the missing one's backup has none.
func TestRestoreBackupSkipsPromptAudioNotInS3(t *testing.T) {
	var withoutPrompts []ConnectElement
	for _, e := range append(slices.Clone(restorable), notRestorable...) {
		if e != Prompts {
			withoutPrompts = append(withoutPrompts, e)
		}
	}
	for _, tt := range []struct {
		name          string
		source        string
		target        *fakeTarget
		createMissing bool
	}{
		{"audio differs", goldenBackup, targetFrom(t, append(slices.Clone(restorable), notRestorable...)...), false},
		{"prompt missing", goldenEdited(t, map[string][2]string{"flows/example-flow.json": {
			`,\"PromptId\":\"` + testInstanceArn + "/prompt/" + testPromptID + `\"`, ""}}), targetFrom(t, withoutPrompts...), true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if tt.name == "audio differs" {
				tt.target.promptAudioPath = testOtherAudioPath
			}
			cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: tt.source,
				ConnectSvc: tt.target, CreateMissing: tt.createMissing}
			err := cr.RestoreBackup(context.Background())
			if !errors.Is(err, ErrSkipped) || !strings.Contains(err.Error(), `"example-prompt"`) {
				t.Fatalf("RestoreBackup() = %v, want ErrSkipped naming the prompt", err)
			}
			names := tt.target.writeNames()
			if slices.Contains(names, "UpdatePrompt") || slices.Contains(names, "CreatePrompt") {
				t.Errorf("the prompt was written: %q", names)
			}
			if !slices.Contains(names, "UpdateContactFlowContent") {
				t.Errorf("the rest wasn't restored, the flows included: %q", names)
			}

			// A dry run says so too, and fails the same way
			var out bytes.Buffer
			tt.target.writes = nil
			cr.DryRun, cr.Out = true, &out
			if err := cr.RestoreBackup(context.Background()); !errors.Is(err, ErrSkipped) {
				t.Errorf("dry run: RestoreBackup() = %v, want ErrSkipped", err)
			} else if strings.Contains(err.Error(), "is restored") {
				t.Errorf("dry run: RestoreBackup() = %v, which says something was restored", err)
			}
			if !strings.Contains(out.String(), "skipped: ") || !strings.Contains(out.String(), "example-prompt") {
				t.Errorf("dry run output doesn't name the prompt skipped:\n%s", out.String())
			}
		})
	}
}

// TestRestoreBackupSkipsPromptWithoutAudio restores a backup whose prompt has no audio file beside it (its download
// failed when it was backed up): the prompt is skipped and the rest restored, ending with ErrSkipped
func TestRestoreBackupSkipsPromptWithoutAudio(t *testing.T) {
	dir := filepath.Join(t.TempDir(), testInstanceID)
	if err := os.CopyFS(dir, os.DirFS(goldenBackup)); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "prompts", "example-prompt.wav")); err != nil {
		t.Fatal(err)
	}
	target := targetFrom(t, append(slices.Clone(restorable), notRestorable...)...)
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: dir, ConnectSvc: target}
	if err := cr.RestoreBackup(context.Background()); !errors.Is(err, ErrSkipped) || !strings.Contains(err.Error(), "no audio") {
		t.Fatalf("RestoreBackup() = %v, want ErrSkipped for the prompt without audio", err)
	}
	if names := target.writeNames(); slices.Contains(names, "UpdatePrompt") || !slices.Contains(names, "UpdateContactFlowContent") {
		t.Errorf("writes %q, want everything but the prompt", names)
	}
}

// TestRestoreBackupMapsQueueAndFlowReferences restores the golden backup, whose queue and flow refer to other objects and
// have tags, into another instance: each reference, and each ARN tagged, is the target's
func TestRestoreBackupMapsQueueAndFlowReferences(t *testing.T) {
	target := targetFrom(t, append(slices.Clone(restorable), notRestorable...)...)
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: goldenBackup, ConnectSvc: target}
	if err := cr.RestoreBackup(context.Background()); err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"hours": false, "caller": false, "content": false, "queue tags": false, "flow tags": false}
	content := flowNaming(targetInstanceArn, "arn:aws:connect:eu-west-1:111111111111:phone-number/"+targetID(testPhoneID), targetID)
	for _, w := range target.writes {
		switch in := w.(type) {
		case *connect.UpdateQueueHoursOfOperationInput:
			want["hours"] = aws.ToString(in.HoursOfOperationId) == targetID(testHoursID)
		case *connect.UpdateQueueOutboundCallerConfigInput:
			want["caller"] = aws.ToString(in.OutboundCallerConfig.OutboundCallerIdNumberId) == targetID(testPhoneID) &&
				aws.ToString(in.OutboundCallerConfig.OutboundFlowId) == targetID(testFlowID)
		case *connect.UpdateContactFlowContentInput:
			want["content"] = aws.ToString(in.Content) == content
		case *connect.TagResourceInput:
			switch aws.ToString(in.ResourceArn) {
			case targetInstanceArn + "/queue/" + targetID(testQueueID):
				want["queue tags"] = reflect.DeepEqual(in.Tags, testRestoredTags())
			case targetInstanceArn + "/contact-flow/" + targetID(testFlowID):
				want["flow tags"] = reflect.DeepEqual(in.Tags, testRestoredTags())
			}
		}
	}
	for what, ok := range want {
		if !ok {
			t.Errorf("the %s weren't restored as the target's: %s", what, describeCalls(target.writes))
		}
	}
}

// TestRestoreBackupTagsMadeObjectsOnce makes the golden backup's objects in another instance: those made with their tags
// aren't tagged again by the in-place pass (a task template, made without, is tagged once), and a user made isn't given
// its proficiencies twice
func TestRestoreBackupTagsMadeObjectsOnce(t *testing.T) {
	target := targetFrom(t, notRestorable...)
	target.objects[HoursOfOperation] = targetChildHours()
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: goldenBackup, ConnectSvc: target,
		CreateMissing: true}
	if err := cr.RestoreBackup(context.Background()); err != nil {
		t.Fatal(err)
	}
	const made = "/22222222-"
	templates, proficiencies := 0, 0
	for _, w := range target.writes {
		switch in := w.(type) {
		case *connect.CreateQueueInput:
			if !reflect.DeepEqual(in.Tags, testRestoredTags()) {
				t.Errorf("queue made with tags %v, want %v", in.Tags, testRestoredTags())
			}
		case *connect.TagResourceInput:
			if a := aws.ToString(in.ResourceArn); strings.Contains(a, "/task-template"+made) {
				templates++
			} else if strings.Contains(a, made) {
				t.Errorf("%s was made with its tags and tagged again", a)
			}
		case *connect.AssociateUserProficienciesInput:
			proficiencies++
		}
	}
	if templates != 1 || proficiencies != 1 {
		t.Errorf("%d task templates tagged and proficiencies associated %d times, want each once", templates, proficiencies)
	}
}

// TestMapHierarchyGroupNameWithSeparator tells a top-level group named "A / B" from the group "B" under "A"
func TestMapHierarchyGroupNameWithSeparator(t *testing.T) {
	target := &fakeTarget{objects: map[ConnectElement][]objectRef{UserHierarchyGroups: {
		{id: "a", own: "A"}, {id: "b", own: "B"}, {id: "ab", own: "A / B"},
	}}, parents: map[string]string{"b": "a"}}
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), Source: filepath.Join(goldenBackup, "flows", "x.json"),
		ConnectSvc: target}
	m := cr.mapper(aws.String(testInstanceArn))
	summary := func(id, name string) *types.HierarchyGroupSummary {
		return &types.HierarchyGroupSummary{Id: aws.String(id), Name: aws.String(name)}
	}
	for _, tt := range []struct {
		group types.HierarchyGroup
		want  string
	}{
		{types.HierarchyGroup{Id: aws.String("1"), Name: aws.String("A / B"),
			HierarchyPath: &types.HierarchyPath{LevelOne: summary("1", "A / B")}}, "ab"},
		{types.HierarchyGroup{Id: aws.String("2"), Name: aws.String("B"),
			HierarchyPath: &types.HierarchyPath{LevelOne: summary("3", "A"), LevelTwo: summary("2", "B")}}, "b"},
	} {
		id, err := m.refID(context.Background(), UserHierarchyGroups, tt.group.Id, groupPath(tt.group))
		if err != nil || aws.ToString(id) != tt.want {
			t.Errorf("group %q mapped to %s, %v, want %s", shownName(groupPath(tt.group)), aws.ToString(id), err, tt.want)
		}
	}
	// Messages show the path with " / "
	_, err := m.objectID(context.Background(), UserHierarchyGroups, aws.String("4"), "A"+groupPathSep+"C")
	if !errors.Is(err, ErrUnmapped) || !strings.Contains(err.Error(), `"A / C"`) || !strings.Contains(err.Error(), `--create "C"`) {
		t.Errorf("objectID() = %v, want ErrUnmapped naming the group A / C", err)
	}
}
