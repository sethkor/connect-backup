package connect_backup

import (
	"context"
	"errors"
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

// TestBackupTaskTemplatesReadBack reads back each task template's file: every member GetTaskTemplate gave
func TestBackupTaskTemplatesReadBack(t *testing.T) {
	out, cb, err := backupFake(t, &fakeConnect{})
	if err != nil {
		t.Fatal(err)
	}
	if n := len(testTaskTemplates()); cb.tally.written[TaskTemplates] != n {
		t.Errorf("task templates written = %d, want %d", cb.tally.written[TaskTemplates], n)
	}
	for _, want := range testTaskTemplates() {
		t.Run(aws.ToString(want.Name), func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join(out, testInstanceID, string(TaskTemplates),
				aws.ToString(want.Name)+jsonExtn))
			if err != nil {
				t.Fatal(err)
			}
			var got taskTemplateBackup
			if err := decodeBackup(data, &got); err != nil {
				t.Fatal(err)
			}
			if aws.ToString(got.Id) != aws.ToString(want.Id) || aws.ToString(got.Arn) != aws.ToString(want.Arn) ||
				aws.ToString(got.ContactFlowId) != aws.ToString(want.ContactFlowId) || got.Status != want.Status ||
				aws.ToString(got.Description) != aws.ToString(want.Description) ||
				!reflect.DeepEqual(got.Fields, want.Fields) || !reflect.DeepEqual(got.Constraints, want.Constraints) ||
				!reflect.DeepEqual(got.Defaults, want.Defaults) || !reflect.DeepEqual(got.Tags, want.Tags) {
				t.Errorf("task template read back\ngot:  %s\nwant: %s", dump(reflect.ValueOf(got)),
					dump(reflect.ValueOf(*want)))
			}
		})
	}
}

// TestBackupTaskTemplateNoAnswer checks a GetTaskTemplate that answers without a template fails each one, counted as
// failed and written nowhere, and the backup goes on
func TestBackupTaskTemplateNoAnswer(t *testing.T) {
	out, cb, err := backupFake(t, &fakeConnect{noTaskTemplate: true})
	if err == nil || !strings.Contains(err.Error(), "Connect returned no task template") {
		t.Fatalf("Backup() = %v, want an error saying Connect returned no task template", err)
	}
	if n := len(testTaskTemplates()); cb.tally.failed[TaskTemplates] != n {
		t.Errorf("task templates: %d failed, want %d", cb.tally.failed[TaskTemplates], n)
	}
	if got, want := listFiles(t, out), goldenWithout(t, "task-templates/"); !slices.Equal(got, want) {
		t.Errorf("files written\ngot:  %q\nwant: %q", got, want)
	}
}

// TestBackupTaskTemplateDeleted checks task templates gone between being listed and got are skipped, not failed: the
// backup succeeds without them
func TestBackupTaskTemplateDeleted(t *testing.T) {
	out, cb, err := backupFake(t, failing("GetTaskTemplate",
		&types.ResourceNotFoundException{Message: aws.String("the resource was not found")}))
	if err != nil {
		t.Fatalf("Backup() = %v, want nil: the task templates are skipped", err)
	}
	if n := len(testTaskTemplates()); cb.tally.skipped[TaskTemplates] != n || cb.tally.failed[TaskTemplates] != 0 {
		t.Errorf("task templates: %d skipped, %d failed, want %d and 0", cb.tally.skipped[TaskTemplates],
			cb.tally.failed[TaskTemplates], n)
	}
	if got, want := listFiles(t, out), goldenWithout(t, "task-templates/"); !slices.Equal(got, want) {
		t.Errorf("files written\ngot:  %q\nwant: %q", got, want)
	}
}

// TestRestoreTaskTemplateIntoAnotherInstance restores the golden task template into an instance holding a template and
// a flow of the same names: it's updated there, naming the target's flow. Without the flow there, it's refused before
// any change, naming the flow.
func TestRestoreTaskTemplateIntoAnotherInstance(t *testing.T) {
	source := filepath.Join(goldenBackup, string(TaskTemplates), "example-task-template.json")
	target := targetFrom(t, TaskTemplates, Flows, FlowModules)
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: source, Element: TaskTemplates,
		ConnectSvc: target}
	if err := cr.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if names := target.writeNames(); !slices.Equal(names, []string{"UpdateTaskTemplate", "TagResource"}) {
		t.Fatalf("calls %q, want the template updated and tagged", names)
	}
	in := target.writes[0].(*connect.UpdateTaskTemplateInput)
	if aws.ToString(in.TaskTemplateId) != targetID(testTaskTemplateID) || aws.ToString(in.ContactFlowId) != targetID(testFlowID) ||
		aws.ToString(in.SelfAssignFlowId) != targetID(testFlowID) || in.ContactHooks == nil ||
		aws.ToString(in.ContactHooks.WrapUpFlowId) != targetID(testModuleID) {
		t.Errorf("updated as %s, want the target's template %s naming its flow %s and module %s", describeCalls([]any{in}),
			targetID(testTaskTemplateID), targetID(testFlowID), targetID(testModuleID))
	}

	noFlow := targetFrom(t, TaskTemplates, FlowModules)
	cr = ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: source, Element: TaskTemplates,
		ConnectSvc: noFlow}
	err := cr.Restore(context.Background())
	if !errors.Is(err, ErrUnmapped) || !strings.Contains(err.Error(), "example-flow") {
		t.Errorf("Restore() = %v, want ErrUnmapped naming the flow", err)
	}
	if len(noFlow.writes) != 0 {
		t.Errorf("changed the instance: %q", noFlow.writeNames())
	}
}

// TestRestoreTaskTemplateStub checks a whole-backup restore's stub of a task template is made naming its flows but not
// its wrap-up module, and tagged
func TestRestoreTaskTemplateStub(t *testing.T) {
	fake := &fakeConnect{}
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), ConnectSvc: fake, Element: TaskTemplates,
		Source:  filepath.Join(goldenBackup, string(TaskTemplates), "example-task-template.json"),
		NewName: "example-task-template", stub: true}
	if err := cr.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(fake.calls) != 2 {
		t.Fatalf("calls %s, want the template made and tagged", describeCalls(fake.calls))
	}
	in, ok := fake.calls[0].(*connect.CreateTaskTemplateInput)
	if !ok || aws.ToString(in.ContactFlowId) != testFlowID || aws.ToString(in.SelfAssignFlowId) != testFlowID ||
		in.ContactHooks != nil || len(in.Fields) == 0 {
		t.Errorf("stub made as %s, want its fields and flows, no wrap-up module", describeCalls(fake.calls[:1]))
	}
}

// TestRestoreTaskTemplateFails checks a file without an ID or name is refused, and a failed update is returned
func TestRestoreTaskTemplateFails(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(bad, []byte(`{"Name":"x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), ConnectSvc: &fakeConnect{}, Element: TaskTemplates,
		Source: bad}
	if err := cr.Restore(context.Background()); err == nil || !strings.Contains(err.Error(), "no Id and Name") {
		t.Errorf("Restore() = %v, want a refusal naming the missing Id", err)
	}
	cr = ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Element: TaskTemplates,
		ConnectSvc: failing("UpdateTaskTemplate", errBoom),
		Source:     filepath.Join(goldenBackup, string(TaskTemplates), "example-task-template.json")}
	if err := cr.Restore(context.Background()); !errors.Is(err, errBoom) {
		t.Errorf("Restore() = %v, want it to wrap %v", err, errBoom)
	}
}
