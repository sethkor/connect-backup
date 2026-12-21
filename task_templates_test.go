package connect_backup

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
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
