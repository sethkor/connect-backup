package connect_backup

import (
	"bytes"
	"context"
	"errors"
	"log"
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

// TestBackupViewsReadBack reads back each view's file: the view's newest content, its members at the top of the file
// (the published view's from the ID alone, the others' from $SAVED), its published content under Published when the
// newest is only saved and there is one, and its versions
func TestBackupViewsReadBack(t *testing.T) {
	out, cb, err := backupFake(t, &fakeConnect{})
	if err != nil {
		t.Fatal(err)
	}
	if n := len(testViews()); cb.tally.written[Views] != n {
		t.Errorf("views written = %d, want %d", cb.tally.written[Views], n)
	}
	for _, fv := range testFakeViews() {
		want, wantPublished := fv.file()
		t.Run(aws.ToString(want.Name), func(t *testing.T) {
			got := readViewFile(t, out, aws.ToString(want.Name))
			if !reflect.DeepEqual(got.View, want) {
				t.Errorf("view read back\ngot:  %s\nwant: %s", dump(reflect.ValueOf(got.View)), dump(reflect.ValueOf(want)))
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
// written nowhere, and the backup goes on: written without it, its restore would lose the published content. Both
// published views fail; the one never published is written.
func TestBackupViewPublishedFails(t *testing.T) {
	for name, failure := range map[string]error{
		"failed": errBoom,
		// Not what Connect answers for a view never published
		"invalid request": &types.InvalidRequestException{Message: aws.String("refused")},
	} {
		t.Run(name, func(t *testing.T) {
			out, cb, err := backupFake(t, failing("DescribeView published", failure))
			if !errors.Is(err, failure) || !strings.Contains(err.Error(), `describe view "example-edited-view"'s published content`) {
				t.Fatalf("Backup() = %v, want the failure, naming the view", err)
			}
			if cb.tally.failed[Views] != 2 || cb.tally.written[Views] != len(testViews())-2 {
				t.Errorf("views: %d failed, %d written, want 2 and %d", cb.tally.failed[Views], cb.tally.written[Views],
					len(testViews())-2)
			}
			got, want := listFiles(t, out), goldenWithout(t, "views/example-edited-view.json", "views/example-view.json")
			if !slices.Equal(got, want) {
				t.Errorf("files written\ngot:  %q\nwant: %q", got, want)
			}
		})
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

// TestRestoreViewSkipsOthers checks a view file that isn't a customer-managed view's is left alone, and one without
// content refused, both before any change
func TestRestoreViewSkipsOthers(t *testing.T) {
	dir := t.TempDir()
	for name, tt := range map[string]struct {
		body, want string
	}{
		"aws-managed": {`{"Id":"x","Name":"x","Type":"AWS_MANAGED","Content":{"Template":"{}"}}`, ""},
		"no content":  {`{"Id":"x","Name":"x"}`, "no Id, Name and Content"},
	} {
		t.Run(name, func(t *testing.T) {
			source := filepath.Join(dir, name+jsonExtn)
			if err := os.WriteFile(source, []byte(tt.body), 0o600); err != nil {
				t.Fatal(err)
			}
			fake := &fakeConnect{}
			cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), ConnectSvc: fake, Element: Views,
				Source: source}
			err := cr.Restore(context.Background())
			if tt.want == "" && err != nil || tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)) {
				t.Errorf("Restore() = %v, want %q", err, tt.want)
			}
			if len(fake.calls) != 0 {
				t.Errorf("calls %s, want none", describeCalls(fake.calls))
			}
		})
	}
}

// TestRestoreViewIntoAnotherInstance restores the golden edited view into an instance holding a view of its name: its
// published content is published, then its edits saved over it, on the target's view
func TestRestoreViewIntoAnotherInstance(t *testing.T) {
	target := targetFrom(t, Views)
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, ConnectSvc: target, Element: Views,
		Source: filepath.Join(goldenBackup, string(Views), "example-edited-view.json")}
	if err := cr.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if names := target.writeNames(); !slices.Equal(names, []string{"UpdateViewMetadata", "UpdateViewContent",
		"UpdateViewContent"}) {
		t.Fatalf("calls %q, want the metadata, then the published and the saved content", names)
	}
	var statuses []types.ViewStatus
	for _, w := range target.writes[1:] {
		in := w.(*connect.UpdateViewContentInput)
		if aws.ToString(in.ViewId) != targetID(testEditedViewID) {
			t.Errorf("content written to view %s, want the target's %s", aws.ToString(in.ViewId), targetID(testEditedViewID))
		}
		statuses = append(statuses, in.Status)
	}
	if !slices.Equal(statuses, []types.ViewStatus{types.ViewStatusPublished, types.ViewStatusSaved}) {
		t.Errorf("content statuses %q, want PUBLISHED then SAVED", statuses)
	}
}

// TestRestoreBackupViewNamesMissingTable restores a whole backup whose view names a data table by ARN into an instance
// that has neither: the table is made first, and the view is made naming it
func TestRestoreBackupViewNamesMissingTable(t *testing.T) {
	table := testInstanceArn + "/data-table/" + testDataTableID
	file := copyBackupWith(t, Views, "example-view", func(b *viewBackup) {
		b.Content.Template = aws.String(`{"Table":"` + table + `"}`)
	})
	target := targetFrom(t, slices.DeleteFunc(slices.Concat(restorable, notRestorable), func(e ConnectElement) bool {
		return e == DataTables || e == Views
	})...)
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, CreateMissing: true,
		Source: filepath.Dir(filepath.Dir(file)), ConnectSvc: target}
	if err := cr.RestoreBackup(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, w := range target.writes {
		if in, ok := w.(*connect.CreateViewInput); ok && aws.ToString(in.Name) == "example-view" {
			if got := aws.ToString(in.Content.Template); strings.Contains(got, table) ||
				!strings.Contains(got, targetInstanceArn+"/data-table/22222222-") {
				t.Errorf("the view was made with %s, want it naming the table made", got)
			}
			return
		}
	}
	t.Errorf("the view wasn't made: %q", target.writeNames())
}

// TestBackupViewPublishedRefused checks what a view whose published content Connect refuses to describe is taken for:
// with versions, which only published content gets, it's counted as failed and written with its saved content alone;
// without, it's taken as never published, and the log says so, unless the versions couldn't be listed
func TestBackupViewPublishedRefused(t *testing.T) {
	refused := &types.ResourceNotFoundException{Message: aws.String("not found")}
	var logs bytes.Buffer
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	out, cb, err := backupFake(t, failing("DescribeView published", refused))
	if !errors.Is(err, refused) || !strings.Contains(err.Error(), `view "example-view" has versions`) {
		t.Fatalf("Backup() = %v, want the refusal, naming the view that has versions", err)
	}
	if cb.tally.failed[Views] != 1 || cb.tally.written[Views] != len(testViews())-1 {
		t.Errorf("views: %d failed, %d written, want 1 and %d", cb.tally.failed[Views], cb.tally.written[Views],
			len(testViews())-1)
	}
	if got, want := listFiles(t, out), goldenWithout(t); !slices.Equal(got, want) {
		t.Errorf("files written\ngot:  %q\nwant: %q", got, want)
	}
	for _, name := range []string{"example-view", "example-edited-view"} {
		if got := readViewFile(t, out, name); got.Content == nil || got.Published != nil {
			t.Errorf("%s written with content %v and published content %v, want its saved content alone", name,
				got.Content != nil, got.Published != nil)
		}
	}
	if !strings.Contains(logs.String(), `View "example-edited-view": taken as never published`) {
		t.Errorf("the log doesn't say the view was taken as never published:\n%s", logs.String())
	}

	logs.Reset()
	_, _, err = backupFake(t, &fakeConnect{errs: map[string]error{"ListViewVersions": errBoom,
		"DescribeView published": refused}})
	if !errors.Is(err, errBoom) || strings.Contains(logs.String(), `View "example-edited-view": taken as never published`) {
		t.Errorf("versions not listed: Backup() = %v, want that failure, and nothing logged as never published:\n%s", err,
			logs.String())
	}
}

// TestRestoreViewSavedContentFails checks a restore whose second content call fails, after the published content went
// back, says so, naming the view, and doesn't tag it
func TestRestoreViewSavedContentFails(t *testing.T) {
	for newName, want := range map[string]string{
		"":             `view "example-edited-view": its published content is restored, its newer saved content isn't`,
		"example-copy": `view "example-copy" made: could not update view content (SAVED)`,
	} {
		dst := failing("UpdateViewContent SAVED", errBoom)
		cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), ConnectSvc: dst, Element: Views, NewName: newName,
			Source: copyBackupWith(t, Views, "example-edited-view", func(v *viewBackup) {
				v.Tags = map[string]string{"team": "example"}
			})}
		err := cr.Restore(context.Background())
		if !errors.Is(err, errBoom) || !strings.Contains(err.Error(), want) {
			t.Errorf("--create %q: Restore() = %v, want %q", newName, err, want)
		}
		last, ok := dst.calls[len(dst.calls)-1].(*connect.UpdateViewContentInput)
		if !ok || last.Status != types.ViewStatusSaved {
			t.Errorf("--create %q: calls %s, want the failed one last", newName, describeCalls(dst.calls))
		}
	}
}
