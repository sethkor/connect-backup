package connect_backup

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// TestBackupQuickConnectsReadBack backs up the fake instance and reads back each quick connect's file, which holds
// the quick connect as Connect described it, destination and flow included, and the queue's file, which holds every
// page of the queue's quick connects
func TestBackupQuickConnectsReadBack(t *testing.T) {
	base := t.TempDir()
	cb := ConnectBackup{
		Svc:             &fakeConnect{},
		TheWriter:       &FileWriter{BasePath: base},
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
	}
	if err := cb.Backup(context.Background()); err != nil {
		t.Fatal(err)
	}
	read := func(t *testing.T, folder ConnectElement, name string, v interface{}) {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(base, testInstanceID, string(folder), name+jsonExtn))
		if err != nil {
			t.Fatal(err)
		}
		if err := decodeBackup(data, v); err != nil {
			t.Fatal(err)
		}
	}

	for _, want := range testQuickConnects() {
		t.Run(aws.ToString(want.Name), func(t *testing.T) {
			var got types.QuickConnect
			read(t, QuickConnects, aws.ToString(want.Name), &got)
			if !reflect.DeepEqual(got, want) {
				t.Errorf("quick connect read back\ngot:  %s\nwant: %s", dump(reflect.ValueOf(got)), dump(reflect.ValueOf(want)))
			}
		})
	}

	t.Run("queue", func(t *testing.T) {
		var got queueBackup
		read(t, Queues, "example-queue", &got)
		if aws.ToString(got.Queue.QueueId) != testQueueID {
			t.Errorf("queue ID = %q, want %q", aws.ToString(got.Queue.QueueId), testQueueID)
		}
		want := slices.Concat(testQueueQuickConnectPages()...)
		if !reflect.DeepEqual(got.QuickConnects, want) {
			t.Errorf("queue's quick connects read back\ngot:  %s\nwant: %s",
				dump(reflect.ValueOf(got.QuickConnects)), dump(reflect.ValueOf(want)))
		}
	})
}

// TestBackupQuickConnectNoAnswer checks a describe that answers without a quick connect or a queue fails it, counted
// as failed and written nowhere, and the backup goes on with everything else
func TestBackupQuickConnectNoAnswer(t *testing.T) {
	tests := []struct {
		name   string
		fake   *fakeConnect
		kind   ConnectElement
		failed int
	}{
		{"quick connect", &fakeConnect{noQuickConnect: true}, QuickConnects, len(testQuickConnects())},
		{"queue", &fakeConnect{noQueue: true}, Queues, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out := t.TempDir()
			cb := ConnectBackup{
				Svc:             tt.fake,
				TheWriter:       &FileWriter{BasePath: out},
				RawFlow:         true,
				ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
				tally:           newTally(),
			}
			if err := cb.Backup(context.Background()); err == nil {
				t.Fatal("Backup() = nil, want the failure")
			}
			if cb.tally.failed[tt.kind] != tt.failed || cb.tally.skipped[tt.kind] != 0 {
				t.Errorf("%s: %d failed, %d skipped, want %d and 0",
					tt.kind, cb.tally.failed[tt.kind], cb.tally.skipped[tt.kind], tt.failed)
			}
			if got, want := listFiles(t, out), goldenWithout(t, string(tt.kind)+"/"); !slices.Equal(got, want) {
				t.Errorf("files written\ngot:  %q\nwant: %q", got, want)
			}
		})
	}
}

// TestBackupQuickConnectDeleted checks quick connects deleted between being listed and described are skipped, not
// failed: the backup succeeds without them
func TestBackupQuickConnectDeleted(t *testing.T) {
	out := t.TempDir()
	cb := ConnectBackup{
		Svc: failing("DescribeQuickConnect",
			&types.ResourceNotFoundException{Message: aws.String("the resource was not found")}),
		TheWriter:       &FileWriter{BasePath: out},
		RawFlow:         true,
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
		tally:           newTally(),
	}
	if err := cb.Backup(context.Background()); err != nil {
		t.Fatalf("Backup() = %v, want nil: the quick connects are skipped", err)
	}
	if n := len(testQuickConnects()); cb.tally.skipped[QuickConnects] != n || cb.tally.failed[QuickConnects] != 0 {
		t.Errorf("quick connects: %d skipped, %d failed, want %d and 0",
			cb.tally.skipped[QuickConnects], cb.tally.failed[QuickConnects], n)
	}
	if got, want := listFiles(t, out), goldenWithout(t, "quick-connects/"); !slices.Equal(got, want) {
		t.Errorf("files written\ngot:  %q\nwant: %q", got, want)
	}
}
