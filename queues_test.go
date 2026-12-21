package connect_backup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// testRestoreQueue is a backed-up queue, with every field restore sends set
func testRestoreQueue() *types.Queue {
	return &types.Queue{
		Description:        aws.String("example queue description"),
		HoursOfOperationId: aws.String(testHoursID),
		MaxContacts:        aws.Int32(7),
		Name:               aws.String("example-queue"),
		OutboundCallerConfig: &types.OutboundCallerConfig{
			OutboundCallerIdName:     aws.String("Example"),
			OutboundCallerIdNumberId: aws.String(testPhoneID),
			OutboundFlowId:           aws.String(testFlowID),
		},
		QueueId: aws.String(testQueueID),
		Status:  types.QueueStatusDisabled,
	}
}

// writeQueueSource writes a queue file holding data, marshalled as JSON, and returns its path
func writeQueueSource(t *testing.T, data interface{}) string {
	t.Helper()
	b, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(t.TempDir(), testInstanceID, string(Queues), "example-queue.json")
	if err := os.MkdirAll(filepath.Dir(source), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return source
}

func quickConnectIDs(qcs []types.QuickConnectSummary) []string {
	var ids []string
	for _, q := range qcs {
		ids = append(ids, aws.ToString(q.Id))
	}
	return ids
}

// TestRestoreQueueQuickConnects restores a queue in place whose quick connects changed since the backup: the one
// added since is removed and the one removed since is put back
func TestRestoreQueueQuickConnects(t *testing.T) {
	all := testQuickConnects()
	backedUp := []types.QuickConnectSummary{quickConnectSummary(all[0]), quickConnectSummary(all[1])}
	source := writeQueueSource(t, queueBackup{Queue: testRestoreQueue(), QuickConnects: backedUp})
	dst := &fakeConnect{queueQuickConnectPages: [][]types.QuickConnectSummary{
		{quickConnectSummary(all[1])}, {quickConnectSummary(all[2])},
	}}
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: source, Element: Queues, ConnectSvc: dst}
	if err := cr.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	id, q := aws.String(testInstanceID), aws.String(testQueueID)
	want := []interface{}{
		&connect.DisassociateQueueQuickConnectsInput{InstanceId: id, QueueId: q, QuickConnectIds: []string{testPhoneQuickID}},
		&connect.AssociateQueueQuickConnectsInput{InstanceId: id, QueueId: q, QuickConnectIds: []string{testQuickID}},
	}
	if got := dst.calls[len(dst.calls)-2:]; !reflect.DeepEqual(got, want) {
		t.Errorf("quick connect calls differ\ngot:  %s\nwant: %s", describeCalls(got), describeCalls(want))
	}
}

// TestRestoreQueueQuickConnectsInChunks creates a queue with more quick connects than one call takes: they're added
// 50 at a time
func TestRestoreQueueQuickConnectsInChunks(t *testing.T) {
	var backedUp []types.QuickConnectSummary
	for i := range 120 {
		backedUp = append(backedUp, types.QuickConnectSummary{Id: aws.String(fmt.Sprintf("qc-%03d", i))})
	}
	source := writeQueueSource(t, queueBackup{Queue: testRestoreQueue(), QuickConnects: backedUp})
	dst := &fakeConnect{}
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: source, Element: Queues,
		NewName: "example-copy", ConnectSvc: dst}
	if err := cr.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	var sizes []int
	var ids []string
	for _, c := range dst.calls {
		if in, ok := c.(*connect.AssociateQueueQuickConnectsInput); ok {
			if aws.ToString(in.QueueId) != testNewQueueID {
				t.Errorf("quick connects added to %q, want the new queue", aws.ToString(in.QueueId))
			}
			sizes = append(sizes, len(in.QuickConnectIds))
			ids = append(ids, in.QuickConnectIds...)
		}
	}
	if !reflect.DeepEqual(sizes, []int{50, 50, 20}) || !reflect.DeepEqual(ids, quickConnectIDs(backedUp)) {
		t.Errorf("AssociateQueueQuickConnects sizes %v, ids %q, want 50, 50, 20 of every backed-up one", sizes, ids)
	}
}

// TestRestoreQueueNoCallerConfig restores in place a queue backed up with no outbound caller config: it gets an
// empty one, clearing any set since
func TestRestoreQueueNoCallerConfig(t *testing.T) {
	queue := testRestoreQueue()
	queue.OutboundCallerConfig = nil
	source := writeQueueSource(t, queueBackup{Queue: queue, QuickConnects: []types.QuickConnectSummary{}})
	dst := &fakeConnect{queueQuickConnectPages: [][]types.QuickConnectSummary{{}}}
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: source, Element: Queues, ConnectSvc: dst}
	if err := cr.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, c := range dst.calls {
		if in, ok := c.(*connect.UpdateQueueOutboundCallerConfigInput); ok {
			if !reflect.DeepEqual(in.OutboundCallerConfig, &types.OutboundCallerConfig{}) {
				t.Errorf("outbound caller config %s, want an empty one", dump(reflect.ValueOf(in.OutboundCallerConfig)))
			}
			return
		}
	}
	t.Error("no UpdateQueueOutboundCallerConfig call")
}

// TestRestoreQueueRefusesOldFiles checks a queue file without the v0.6.0 shape (the bare queue, as before v0.6.0) is
// refused before any call: taken as is, it would remove every quick connect
func TestRestoreQueueRefusesOldFiles(t *testing.T) {
	for name, data := range map[string]interface{}{
		"bare queue":  testRestoreQueue(),
		"no queue ID": queueBackup{Queue: &types.Queue{Name: aws.String("x")}, QuickConnects: []types.QuickConnectSummary{}},
		"quick connect with no ID": queueBackup{Queue: testRestoreQueue(),
			QuickConnects: []types.QuickConnectSummary{{Name: aws.String("x")}}},
	} {
		for _, newName := range []string{"", "example-copy"} {
			dst := &fakeConnect{}
			cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: writeQueueSource(t, data),
				Element: Queues, NewName: newName, ConnectSvc: dst}
			if err := cr.Restore(context.Background()); err == nil {
				t.Errorf("%s %q: Restore() gave no error", name, newName)
			}
			if len(dst.calls) != 0 {
				t.Errorf("%s %q: calls %s, want none", name, newName, describeCalls(dst.calls))
			}
		}
	}
}

// TestRestoreQueueStopsAtFirstError checks a failed call stops the restore with its error, for each call
func TestRestoreQueueStopsAtFirstError(t *testing.T) {
	errBoom := errors.New("boom")
	all := testQuickConnects()
	source := writeQueueSource(t, queueBackup{Queue: testRestoreQueue(),
		QuickConnects: []types.QuickConnectSummary{quickConnectSummary(all[0])}})
	tests := []struct {
		method, newName string
		calls           int
	}{
		{"UpdateQueueName", "", 1},
		{"UpdateQueueHoursOfOperation", "", 2},
		{"UpdateQueueMaxContacts", "", 3},
		{"UpdateQueueOutboundCallerConfig", "", 4},
		{"UpdateQueueStatus", "", 5},
		{"ListQueueQuickConnects", "", 5},
		{"DisassociateQueueQuickConnects", "", 6},
		{"AssociateQueueQuickConnects", "", 7},
		{"CreateQueue", "example-copy", 1},
		{"UpdateQueueStatus", "example-copy", 2},
		{"AssociateQueueQuickConnects", "example-copy", 3},
	}
	for _, tt := range tests {
		dst := &fakeConnect{errs: map[string]error{tt.method: errBoom},
			queueQuickConnectPages: [][]types.QuickConnectSummary{{quickConnectSummary(all[2])}}}
		cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: source, Element: Queues,
			NewName: tt.newName, ConnectSvc: dst}
		if err := cr.Restore(context.Background()); !errors.Is(err, errBoom) {
			t.Errorf("%s %q failing: Restore() = %v, want it to wrap %v", tt.method, tt.newName, err, errBoom)
		}
		if len(dst.calls) != tt.calls {
			t.Errorf("%s %q failing: calls %s, want %d", tt.method, tt.newName, describeCalls(dst.calls), tt.calls)
		}
	}
}

func TestSetDifference(t *testing.T) {
	tests := []struct{ a, b, want []string }{
		{nil, nil, nil},
		{[]string{"x", "y", "x"}, nil, []string{"x", "y"}},
		{[]string{"x", "y", "z"}, []string{"y"}, []string{"x", "z"}},
		{[]string{"x"}, []string{"x", "y"}, nil},
	}
	for _, tt := range tests {
		if got := setDifference(tt.a, tt.b); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("setDifference(%q, %q) = %q, want %q", tt.a, tt.b, got, tt.want)
		}
	}
}

// TestRestoreQueueStatusCalls checks UpdateQueueStatus is called only when it's needed: a new queue is enabled, so
// an enabled one gets no call, and a backup with no status leaves the status alone in place
func TestRestoreQueueStatusCalls(t *testing.T) {
	for _, tt := range []struct {
		status  types.QueueStatus
		newName string
	}{
		{types.QueueStatusEnabled, "example-copy"},
		{"", ""},
	} {
		queue := testRestoreQueue()
		queue.Status = tt.status
		source := writeQueueSource(t, queueBackup{Queue: queue, QuickConnects: []types.QuickConnectSummary{}})
		dst := &fakeConnect{queueQuickConnectPages: [][]types.QuickConnectSummary{{}}}
		cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: source, Element: Queues,
			NewName: tt.newName, ConnectSvc: dst}
		if err := cr.Restore(context.Background()); err != nil {
			t.Fatal(err)
		}
		for _, c := range dst.calls {
			if _, ok := c.(*connect.UpdateQueueStatusInput); ok {
				t.Errorf("status %q, new name %q: UpdateQueueStatus called, want no call", tt.status, tt.newName)
			}
		}
	}
}

// TestBackupQueueQuickConnectsUnknown backs up a queue whose quick connects can't be listed: it's written without
// them and counted as failed, and restoring that file leaves the queue's quick connects as they are, in place and with
// --create (https://github.com/sethkor/connect-backup/issues/144)
func TestBackupQueueQuickConnectsUnknown(t *testing.T) {
	errBoom := errors.New("boom")
	out := t.TempDir()
	cb := ConnectBackup{
		Svc:             failing("ListQueueQuickConnects", errBoom),
		TheWriter:       &FileWriter{BasePath: out},
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
		tally:           newTally(),
	}
	if err := cb.Backup(context.Background()); !errors.Is(err, errBoom) {
		t.Fatalf("Backup() = %v, want it to wrap %v", err, errBoom)
	}
	if cb.tally.failed[Queues] != 1 || cb.tally.written[Queues] != 0 {
		t.Errorf("queues: %d failed, %d written, want 1 and 0", cb.tally.failed[Queues], cb.tally.written[Queues])
	}
	source := filepath.Join(out, testInstanceID, string(Queues), "example-queue.json")
	data, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		t.Fatal(err)
	}
	if _, ok := top["QuickConnects"]; ok || top["Queue"] == nil {
		t.Errorf("queue file %s, want the queue with no QuickConnects", data)
	}

	for _, newName := range []string{"", "example-copy"} {
		// A list of the queue's quick connects fails the restore: it mustn't be made
		dst := &fakeConnect{errs: map[string]error{"ListQueueQuickConnects": errBoom}}
		cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: source, Element: Queues,
			NewName: newName, ConnectSvc: dst}
		if err := cr.Restore(context.Background()); err != nil {
			t.Fatalf("new name %q: %v", newName, err)
		}
		for _, c := range dst.calls {
			switch c.(type) {
			case *connect.AssociateQueueQuickConnectsInput, *connect.DisassociateQueueQuickConnectsInput:
				t.Errorf("new name %q: %s, want the quick connects left alone", newName, describeCalls([]interface{}{c}))
			}
		}
		if len(dst.calls) == 0 {
			t.Errorf("new name %q: nothing restored", newName)
		}
	}
}

// TestRestoreQueueCreateThenFail checks a --create that fails after CreateQueue names the queue it made and its ID:
// run again, it would fail on the name, and an in-place restore of the file would write to the backed-up queue
// (https://github.com/sethkor/connect-backup/issues/159)
func TestRestoreQueueCreateThenFail(t *testing.T) {
	errBoom := errors.New("boom")
	all := testQuickConnects()
	source := writeQueueSource(t, queueBackup{Queue: testRestoreQueue(),
		QuickConnects: []types.QuickConnectSummary{quickConnectSummary(all[0])}})
	for _, method := range []string{"UpdateQueueStatus", "AssociateQueueQuickConnects"} {
		dst := &fakeConnect{errs: map[string]error{method: errBoom}}
		cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: source, Element: Queues,
			NewName: "example-copy", ConnectSvc: dst}
		err := cr.Restore(context.Background())
		if !errors.Is(err, errBoom) || !strings.Contains(err.Error(), testNewQueueID) ||
			!strings.Contains(err.Error(), `"example-copy" was created`) {
			t.Errorf("%s failing: Restore() = %v, want it to name the queue made, %s", method, err, testNewQueueID)
		}
	}
	// A failed CreateQueue made nothing, so names nothing
	dst := &fakeConnect{errs: map[string]error{"CreateQueue": errBoom}}
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: source, Element: Queues,
		NewName: "example-copy", ConnectSvc: dst}
	if err := cr.Restore(context.Background()); err == nil || strings.Contains(err.Error(), "was created") {
		t.Errorf("CreateQueue failing: Restore() = %v, want an error saying nothing was created", err)
	}
}

// TestRestoreQueueStub checks a stub (RestoreBackup's first pass) makes the queue without its quick connects, which
// it doesn't map: they may not exist yet
func TestRestoreQueueStub(t *testing.T) {
	all := testQuickConnects()
	source := writeQueueSource(t, queueBackup{Queue: testRestoreQueue(),
		QuickConnects: []types.QuickConnectSummary{quickConnectSummary(all[0])}})
	dst := &fakeConnect{}
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: source, Element: Queues,
		NewName: "example-copy", ConnectSvc: dst, stub: true}
	if err := cr.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, c := range dst.calls {
		if _, ok := c.(*connect.AssociateQueueQuickConnectsInput); ok {
			t.Errorf("a stub got its quick connects: %s", describeCalls(dst.calls))
		}
	}
	if _, ok := dst.calls[0].(*connect.CreateQueueInput); !ok {
		t.Errorf("calls %s, want CreateQueue first", describeCalls(dst.calls))
	}
}
