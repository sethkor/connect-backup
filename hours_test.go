package connect_backup

import (
	"context"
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

// readHours backs up svc's instance into a new folder and gives the hours file's content
func readHours(t *testing.T, svc ConnectAPI) []byte {
	t.Helper()
	base := t.TempDir()
	cb := ConnectBackup{
		Svc:             svc,
		TheWriter:       &FileWriter{BasePath: base},
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
	}
	if err := cb.Backup(context.Background()); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(base, testInstanceID, string(HoursOfOperation), "example-hours"+jsonExtn))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// TestBackupHoursReadBack backs up the fake instance and reads back the hours file, which holds the hours, every page
// of their overrides and their child hours
func TestBackupHoursReadBack(t *testing.T) {
	var got hoursBackup
	if err := decodeBackup(readHours(t, &fakeConnect{}), &got); err != nil {
		t.Fatal(err)
	}
	if got.HoursOfOperation == nil || aws.ToString(got.HoursOfOperation.HoursOfOperationId) != testHoursID {
		t.Errorf("hours = %s, want ID %q", dump(reflect.ValueOf(got.HoursOfOperation)), testHoursID)
	}
	if want := slices.Concat(testHoursOverridePages()...); !reflect.DeepEqual(got.Overrides, want) {
		t.Errorf("overrides read back\ngot:  %s\nwant: %s", dump(reflect.ValueOf(got.Overrides)), dump(reflect.ValueOf(want)))
	}
	if want := testChildHours(); !reflect.DeepEqual(got.ChildHours, want) {
		t.Errorf("child hours read back\ngot:  %s\nwant: %s", dump(reflect.ValueOf(got.ChildHours)), dump(reflect.ValueOf(want)))
	}
}

// noOverridesOrChildren is the fake instance with hours that have no overrides and no child hours
type noOverridesOrChildren struct{ *fakeConnect }

func (noOverridesOrChildren) ListHoursOfOperationOverrides(context.Context, *connect.ListHoursOfOperationOverridesInput, ...func(*connect.Options)) (*connect.ListHoursOfOperationOverridesOutput, error) {
	return &connect.ListHoursOfOperationOverridesOutput{}, nil
}

func (noOverridesOrChildren) ListChildHoursOfOperations(context.Context, *connect.ListChildHoursOfOperationsInput, ...func(*connect.Options)) (*connect.ListChildHoursOfOperationsOutput, error) {
	return &connect.ListChildHoursOfOperationsOutput{}, nil
}

// TestBackupHoursEmptyLists checks hours with no overrides or child hours are written with both lists empty, "[]", not
// left out, so a restore can tell them from a file that left them out
func TestBackupHoursEmptyLists(t *testing.T) {
	data := string(readHours(t, noOverridesOrChildren{&fakeConnect{}}))
	for _, want := range []string{`"Overrides":[]`, `"ChildHours":[]`} {
		if !strings.Contains(data, want) {
			t.Errorf("hours file %s has no %s", data, want)
		}
	}
}

// TestBackupHoursNoAnswer checks a describe that answers without hours fails them, counted as failed and written
// nowhere, and the backup goes on with everything else
func TestBackupHoursNoAnswer(t *testing.T) {
	out := t.TempDir()
	cb := ConnectBackup{
		Svc:             &fakeConnect{noHours: true},
		TheWriter:       &FileWriter{BasePath: out},
		RawFlow:         true,
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
		tally:           newTally(),
	}
	if err := cb.Backup(context.Background()); err == nil {
		t.Fatal("Backup() = nil, want the failure")
	}
	if cb.tally.failed[HoursOfOperation] != 1 || cb.tally.skipped[HoursOfOperation] != 0 {
		t.Errorf("%s: %d failed, %d skipped, want 1 and 0",
			HoursOfOperation, cb.tally.failed[HoursOfOperation], cb.tally.skipped[HoursOfOperation])
	}
	if got, want := listFiles(t, out), goldenWithout(t, string(HoursOfOperation)+"/"); !slices.Equal(got, want) {
		t.Errorf("files written\ngot:  %q\nwant: %q", got, want)
	}
}
