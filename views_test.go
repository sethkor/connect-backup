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

// readViewFile reads the backup's file of the view of that name
func readViewFile(t *testing.T, out, name string) viewBackup {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(out, testInstanceID, string(Views), name+jsonExtn))
	if err != nil {
		t.Fatal(err)
	}
	var got viewBackup
	if err := decodeBackup(data, &got); err != nil {
		t.Fatal(err)
	}
	return got
}

// TestBackupViewsReadBack reads back each view's file: the view's newest content as DescribeView gave it for $SAVED,
// its members at the top of the file, its published content under Published when the newest is only saved and there
// is one, and its versions
func TestBackupViewsReadBack(t *testing.T) {
	out, cb, err := backupFake(t, &fakeConnect{})
	if err != nil {
		t.Fatal(err)
	}
	if n := len(testViews()); cb.tally.written[Views] != n {
		t.Errorf("views written = %d, want %d", cb.tally.written[Views], n)
	}
	for _, fv := range testFakeViews() {
		want := fv.saved
		t.Run(aws.ToString(want.Name), func(t *testing.T) {
			got := readViewFile(t, out, aws.ToString(want.Name))
			if !reflect.DeepEqual(got.View, want) {
				t.Errorf("view read back\ngot:  %s\nwant: %s", dump(reflect.ValueOf(got.View)), dump(reflect.ValueOf(want)))
			}
			// A published view's newest content is its published content: Published is left out for it
			wantPublished := fv.published
			if want.Status == types.ViewStatusPublished {
				wantPublished = nil
			}
			if !reflect.DeepEqual(got.Published, wantPublished) {
				t.Errorf("view's published content\ngot:  %s\nwant: %s", dump(reflect.ValueOf(got.Published)),
					dump(reflect.ValueOf(wantPublished)))
			}
			// "[]" for the saved view, which has none: Concat gives nil for that
			wantVersions := slices.Concat(testViewVersions(aws.ToString(want.Id))...)
			if got.Versions == nil || len(got.Versions) != len(wantVersions) ||
				(len(wantVersions) > 0 && !reflect.DeepEqual(got.Versions, wantVersions)) {
				t.Errorf("view's versions\ngot:  %+v\nwant: %+v", got.Versions, wantVersions)
			}
		})
	}
}

// TestBackupViewNoAnswer checks a DescribeView that answers without a view fails each one, counted as failed and
// written nowhere, and the backup goes on
func TestBackupViewNoAnswer(t *testing.T) {
	out, cb, err := backupFake(t, &fakeConnect{noView: true})
	if err == nil || !strings.Contains(err.Error(), "Connect returned no view") {
		t.Fatalf("Backup() = %v, want an error saying Connect returned no view", err)
	}
	if n := len(testViews()); cb.tally.failed[Views] != n {
		t.Errorf("views: %d failed, want %d", cb.tally.failed[Views], n)
	}
	if got, want := listFiles(t, out), goldenWithout(t, "views/"); !slices.Equal(got, want) {
		t.Errorf("files written\ngot:  %q\nwant: %q", got, want)
	}
}

// TestBackupViewPublishedFails checks a view whose published content can't be described is counted as failed and
// written nowhere, and the backup goes on: written without it, its restore would lose the published content
func TestBackupViewPublishedFails(t *testing.T) {
	out, cb, err := backupFake(t, &fakeConnect{errs: map[string]error{"DescribeView published": errBoom}})
	if err == nil || !strings.Contains(err.Error(), `describe view "example-edited-view"'s published content`) {
		t.Fatalf("Backup() = %v, want the failure, naming the view", err)
	}
	if cb.tally.failed[Views] != 1 || cb.tally.written[Views] != len(testViews())-1 {
		t.Errorf("views: %d failed, %d written, want 1 and %d", cb.tally.failed[Views], cb.tally.written[Views],
			len(testViews())-1)
	}
	if got, want := listFiles(t, out), goldenWithout(t, "views/example-edited-view.json"); !slices.Equal(got, want) {
		t.Errorf("files written\ngot:  %q\nwant: %q", got, want)
	}
}

// TestBackupViewVersionsUnknown checks a view whose versions can't be listed is still written, without Versions, and
// counted as failed
func TestBackupViewVersionsUnknown(t *testing.T) {
	out, cb, err := backupFake(t, failing("ListViewVersions", errBoom))
	if err == nil || !strings.Contains(err.Error(), `list view "example-view"'s versions`) {
		t.Fatalf("Backup() = %v, want the failure, naming the view", err)
	}
	if n := len(testViews()); cb.tally.failed[Views] != n || cb.tally.written[Views] != 0 {
		t.Errorf("views: %d failed, %d written, want %d and 0", cb.tally.failed[Views], cb.tally.written[Views], n)
	}
	for _, want := range testViews() {
		got := readViewFile(t, out, aws.ToString(want.Name))
		if got.Versions != nil || !reflect.DeepEqual(got.View, want) {
			t.Errorf("view %s written without its versions: got %s", aws.ToString(want.Name), dump(reflect.ValueOf(got)))
		}
	}
}

// TestBackupViewDeleted checks views gone between being listed and described, or before their versions are listed,
// are skipped, not failed: the backup succeeds without them
func TestBackupViewDeleted(t *testing.T) {
	notFound := &types.ResourceNotFoundException{Message: aws.String("the resource was not found")}
	for _, method := range []string{"DescribeView", "ListViewVersions"} {
		t.Run(method, func(t *testing.T) {
			out, cb, err := backupFake(t, failing(method, notFound))
			if err != nil {
				t.Fatalf("Backup() = %v, want nil: the views are skipped", err)
			}
			if n := len(testViews()); cb.tally.skipped[Views] != n || cb.tally.failed[Views] != 0 {
				t.Errorf("views: %d skipped, %d failed, want %d and 0", cb.tally.skipped[Views], cb.tally.failed[Views], n)
			}
			if got, want := listFiles(t, out), goldenWithout(t, "views/"); !slices.Equal(got, want) {
				t.Errorf("files written\ngot:  %q\nwant: %q", got, want)
			}
		})
	}
}
