package connect_backup

import (
	"context"
	"encoding/json"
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

// writeQuickConnectSource writes a quick connect file holding data, marshalled as JSON, and returns its path
func writeQuickConnectSource(t *testing.T, data interface{}) string {
	t.Helper()
	b, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(t.TempDir(), testInstanceID, string(QuickConnects), "example-quick-connect.json")
	if err := os.MkdirAll(filepath.Dir(source), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return source
}

// TestRestoreQuickConnectRefusesBadFiles checks a quick connect file without its ID, name or config is refused before
// any call (https://github.com/sethkor/connect-backup/issues/112)
func TestRestoreQuickConnectRefusesBadFiles(t *testing.T) {
	q := testQuickConnects()[0]
	noID, noName, noConfig := q, q, q
	noID.QuickConnectId, noName.Name, noConfig.QuickConnectConfig = nil, nil, nil
	for name, data := range map[string]types.QuickConnect{"no ID": noID, "no name": noName, "no config": noConfig} {
		for _, newName := range []string{"", "example-copy"} {
			dst := &fakeConnect{}
			cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: writeQuickConnectSource(t, data),
				Element: QuickConnects, NewName: newName, ConnectSvc: dst}
			if err := cr.Restore(context.Background()); err == nil {
				t.Errorf("%s %q: Restore() gave no error", name, newName)
			}
			if len(dst.calls) != 0 {
				t.Errorf("%s %q: calls %s, want none", name, newName, describeCalls(dst.calls))
			}
		}
	}
}

// TestRestoreQuickConnectStopsAtFirstError checks a failed call stops the restore with its error, for each call
func TestRestoreQuickConnectStopsAtFirstError(t *testing.T) {
	errBoom := errors.New("boom")
	q := testQuickConnects()[0]
	q.Tags = testTags()
	source := writeQuickConnectSource(t, q)
	for _, tt := range []struct {
		method, newName string
		calls           int
	}{
		{"UpdateQuickConnectName", "", 1},
		{"UpdateQuickConnectConfig", "", 2},
		{"CreateQuickConnect", "example-copy", 1},
	} {
		dst := &fakeConnect{errs: map[string]error{tt.method: errBoom}}
		cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: source, Element: QuickConnects,
			NewName: tt.newName, ConnectSvc: dst}
		if err := cr.Restore(context.Background()); !errors.Is(err, errBoom) {
			t.Errorf("%s %q failing: Restore() = %v, want it to wrap %v", tt.method, tt.newName, err, errBoom)
		}
		if len(dst.calls) != tt.calls {
			t.Errorf("%s %q failing: calls %s, want %d", tt.method, tt.newName, describeCalls(dst.calls), tt.calls)
		}
	}
}

// TestRestoreQuickConnectIntoAnotherInstance restores the golden backup's user quick connect over the target's quick
// connect of its name: its user and flow are the target's of the same names. Without the user in the target, it's
// refused before any change, naming the user.
func TestRestoreQuickConnectIntoAnotherInstance(t *testing.T) {
	source := filepath.Join(goldenBackup, string(QuickConnects), "example-quick-connect.json")
	target := targetFrom(t, QuickConnects, Users, Flows)
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: source, Element: QuickConnects,
		ConnectSvc: target}
	if err := cr.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	want := []any{
		&connect.UpdateQuickConnectNameInput{InstanceId: aws.String(targetInstanceID),
			QuickConnectId: aws.String(targetID(testQuickID)), Name: aws.String("example-quick-connect"),
			Description: aws.String("example quick connect description")},
		&connect.UpdateQuickConnectConfigInput{InstanceId: aws.String(targetInstanceID),
			QuickConnectId: aws.String(targetID(testQuickID)), QuickConnectConfig: &types.QuickConnectConfig{
				QuickConnectType: types.QuickConnectTypeUser,
				UserConfig: &types.UserQuickConnectConfig{UserId: aws.String(targetID(testUserID)),
					ContactFlowId: aws.String(targetID(testFlowID))},
			}},
	}
	if !reflect.DeepEqual(target.writes, want) {
		t.Errorf("calls differ\ngot:  %s\nwant: %s", describeCalls(target.writes), describeCalls(want))
	}

	target = targetFrom(t, QuickConnects, Flows)
	cr = ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: source, Element: QuickConnects,
		ConnectSvc: target}
	err := cr.Restore(context.Background())
	if !errors.Is(err, ErrUnmapped) || !strings.Contains(err.Error(), `users "example.user"`) {
		t.Errorf("Restore() = %v, want ErrUnmapped naming the user", err)
	}
	if len(target.writes) != 0 {
		t.Errorf("changed the instance: %q", target.writeNames())
	}
}

// TestMapQuickConnectConfig maps each kind of destination into another instance: a queue's queue and flow, a flow's
// flow, and a phone number's number, which is left as it is
func TestMapQuickConnectConfig(t *testing.T) {
	source := filepath.Join(goldenBackup, string(QuickConnects), "example-quick-connect.json")
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: source,
		ConnectSvc: targetFrom(t, Queues, Flows)}
	m := cr.mapper(aws.String(testInstanceArn + "/transfer-destination/" + testQuickID))
	flow, mappedFlow := aws.String(testFlowID), aws.String(targetID(testFlowID))
	for _, tt := range []struct{ in, want types.QuickConnectConfig }{
		{
			types.QuickConnectConfig{QuickConnectType: types.QuickConnectTypeQueue,
				QueueConfig: &types.QueueQuickConnectConfig{QueueId: aws.String(testQueueID), ContactFlowId: flow}},
			types.QuickConnectConfig{QuickConnectType: types.QuickConnectTypeQueue,
				QueueConfig: &types.QueueQuickConnectConfig{QueueId: aws.String(targetID(testQueueID)), ContactFlowId: mappedFlow}},
		},
		{
			types.QuickConnectConfig{QuickConnectType: types.QuickConnectTypeFlow,
				FlowConfig: &types.FlowQuickConnectConfig{ContactFlowId: flow}},
			types.QuickConnectConfig{QuickConnectType: types.QuickConnectTypeFlow,
				FlowConfig: &types.FlowQuickConnectConfig{ContactFlowId: mappedFlow}},
		},
		{
			types.QuickConnectConfig{QuickConnectType: types.QuickConnectTypePhoneNumber,
				PhoneConfig: &types.PhoneNumberQuickConnectConfig{PhoneNumber: aws.String(testPhoneNumber)}},
			types.QuickConnectConfig{QuickConnectType: types.QuickConnectTypePhoneNumber,
				PhoneConfig: &types.PhoneNumberQuickConnectConfig{PhoneNumber: aws.String(testPhoneNumber)}},
		},
	} {
		got, err := cr.mapQuickConnectConfig(context.Background(), m, tt.in)
		if err != nil {
			t.Errorf("%s: %v", tt.in.QuickConnectType, err)
			continue
		}
		if !reflect.DeepEqual(*got, tt.want) {
			t.Errorf("%s: got %s, want %s", tt.in.QuickConnectType, dump(reflect.ValueOf(got)), dump(reflect.ValueOf(tt.want)))
		}
	}
}
