package connect_backup

import (
	"bytes"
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

// quickConnectDefault is a QUICK_CONNECT field named name, and its default value
func quickConnectDefault(name, value string) (types.TaskTemplateField, types.TaskTemplateDefaultFieldValue) {
	id := &types.TaskTemplateFieldIdentifier{Name: aws.String(name)}
	return types.TaskTemplateField{Id: id, Type: types.TaskTemplateFieldTypeQuickConnect},
		types.TaskTemplateDefaultFieldValue{Id: id, DefaultValue: aws.String(value)}
}

// TestMapQuickConnectDefaults maps a QUICK_CONNECT field's default, an ID or an ARN, to the target's quick connect of
// the same name, and keeps any other value or field's default as it is. A quick connect with no match is left out, with
// a warning. A stub gets none of the QUICK_CONNECT fields' defaults, in the instance the backup came from too.
func TestMapQuickConnectDefaults(t *testing.T) {
	const unknown = "00000000-0000-0000-0000-0000000000ff"
	var fields []types.TaskTemplateField
	var values []types.TaskTemplateDefaultFieldValue
	for _, d := range [][2]string{{"by ID", testQuickID}, {"by ARN", testInstanceArn + "/transfer-destination/" + testQuickID},
		{"by name", "example-quick-connect"}, {"deleted", unknown}} {
		f, v := quickConnectDefault(d[0], d[1])
		fields, values = append(fields, f), append(values, v)
	}
	note := &types.TaskTemplateFieldIdentifier{Name: aws.String("note")}
	fields = append(fields, types.TaskTemplateField{Id: note, Type: types.TaskTemplateFieldTypeText})
	values = append(values, types.TaskTemplateDefaultFieldValue{Id: note, DefaultValue: aws.String(testQuickID)})

	for _, stub := range []bool{false, true} {
		var out bytes.Buffer
		cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), ConnectSvc: targetFrom(t, QuickConnects),
			Source: filepath.Join(goldenBackup, string(TaskTemplates), "x.json"), DryRun: true, Out: &out}
		got, err := cr.mapper(aws.String(testInstanceArn)).mapQuickConnectDefaults(context.Background(), "example", fields,
			values, stub)
		if err != nil {
			t.Fatal(err)
		}
		mapped := map[string]string{}
		for _, v := range got {
			mapped[aws.ToString(v.Id.Name)] = aws.ToString(v.DefaultValue)
		}
		want := map[string]string{"by ID": targetID(testQuickID),
			"by ARN":  targetInstanceArn + "/transfer-destination/" + targetID(testQuickID),
			"by name": "example-quick-connect", "note": testQuickID}
		if stub {
			want = map[string]string{"note": testQuickID}
		}
		if !reflect.DeepEqual(mapped, want) {
			t.Errorf("stub %v: defaults %q, want %q", stub, mapped, want)
		}
		if warned := strings.Contains(out.String(), `warning: task template "example": field "deleted"'s default`); warned == stub {
			t.Errorf("stub %v: warned %v, want %v:\n%s", stub, warned, !stub, out.String())
		}
	}
	same := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), ConnectSvc: &fakeConnect{}}
	got, err := same.mapper(aws.String(testInstanceArn)).mapQuickConnectDefaults(context.Background(), "example", fields,
		values, true)
	if err != nil || len(got) != 1 || aws.ToString(got[0].Id.Name) != "note" {
		t.Errorf("stub in the same instance: %d defaults, %v; want the note's alone", len(got), err)
	}
	if aws.ToString(values[0].DefaultValue) != testQuickID {
		t.Errorf("the backup's own value was changed to %s", aws.ToString(values[0].DefaultValue))
	}
}

// TestRestoreTaskTemplateQuickConnectMadeAgain restores a task template whose field's default names a quick connect the
// restore has made again: the default names the new one
func TestRestoreTaskTemplateQuickConnectMadeAgain(t *testing.T) {
	const madeID = "00000000-0000-0000-0000-0000000000fe"
	source := copyBackupWith(t, TaskTemplates, "example-task-template", func(b *taskTemplateBackup) {
		f, v := quickConnectDefault("assign", testQuickID)
		b.Fields = append(b.Fields, f)
		b.Defaults.DefaultFieldValues = append(b.Defaults.DefaultFieldValues, v)
	})
	dst := &fakeConnect{}
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: source, Element: TaskTemplates,
		ConnectSvc: dst}
	cr.mapper(nil).created[QuickConnects] = map[string]string{testQuickID: madeID}
	if err := cr.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	in, ok := dst.calls[0].(*connect.UpdateTaskTemplateInput)
	if !ok || len(in.Defaults.DefaultFieldValues) != 2 || aws.ToString(in.Defaults.DefaultFieldValues[0].DefaultValue) != "example" ||
		aws.ToString(in.Defaults.DefaultFieldValues[1].DefaultValue) != madeID {
		t.Errorf("restored as %s, want the note's default kept and the quick connect made, %s", describeCalls(dst.calls), madeID)
	}
}
