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

// TestBackupAgentStatusesReadBack backs up the fake instance and reads back each agent status's file, which holds
// the status as Connect described it, Type included, for the instance's own statuses as well as the custom one
func TestBackupAgentStatusesReadBack(t *testing.T) {
	base := t.TempDir()
	cb := ConnectBackup{
		Svc:             &fakeConnect{},
		TheWriter:       &FileWriter{BasePath: base},
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
	}
	if err := cb.Backup(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, want := range testAgentStatuses() {
		t.Run(aws.ToString(want.Name), func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join(base, testInstanceID, string(AgentStatuses), aws.ToString(want.Name)+jsonExtn))
			if err != nil {
				t.Fatal(err)
			}
			var got types.AgentStatus
			if err := decodeBackup(data, &got); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("agent status read back\ngot:  %s\nwant: %s", dump(reflect.ValueOf(got)), dump(reflect.ValueOf(want)))
			}
		})
	}
}

// TestBackupAgentStatusNoAnswer checks a describe that answers without an agent status, or with one that has no
// name, fails it, counted as failed and written nowhere, and the backup goes on with everything else
func TestBackupAgentStatusNoAnswer(t *testing.T) {
	for name, fake := range map[string]*fakeConnect{
		"no status": {noAgentStatus: true},
		"no name":   {noAgentStatusName: true},
	} {
		t.Run(name, func(t *testing.T) {
			out := t.TempDir()
			cb := ConnectBackup{
				Svc:             fake,
				TheWriter:       &FileWriter{BasePath: out},
				RawFlow:         true,
				ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
				tally:           newTally(),
			}
			if err := cb.Backup(context.Background()); err == nil {
				t.Fatal("Backup() = nil, want the failure")
			}
			if n := len(testAgentStatuses()); cb.tally.failed[AgentStatuses] != n || cb.tally.skipped[AgentStatuses] != 0 {
				t.Errorf("agent statuses: %d failed, %d skipped, want %d and 0",
					cb.tally.failed[AgentStatuses], cb.tally.skipped[AgentStatuses], n)
			}
			if got, want := listFiles(t, out), goldenWithout(t, "agent-statuses/"); !slices.Equal(got, want) {
				t.Errorf("files written\ngot:  %q\nwant: %q", got, want)
			}
		})
	}
}

// TestBackupAgentStatusDeleted checks agent statuses gone between being listed and described are skipped, not
// failed: the backup succeeds without them
func TestBackupAgentStatusDeleted(t *testing.T) {
	out := t.TempDir()
	cb := ConnectBackup{
		Svc: failing("DescribeAgentStatus",
			&types.ResourceNotFoundException{Message: aws.String("the resource was not found")}),
		TheWriter:       &FileWriter{BasePath: out},
		RawFlow:         true,
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
		tally:           newTally(),
	}
	if err := cb.Backup(context.Background()); err != nil {
		t.Fatalf("Backup() = %v, want nil: the agent statuses are skipped", err)
	}
	if n := len(testAgentStatuses()); cb.tally.skipped[AgentStatuses] != n || cb.tally.failed[AgentStatuses] != 0 {
		t.Errorf("agent statuses: %d skipped, %d failed, want %d and 0",
			cb.tally.skipped[AgentStatuses], cb.tally.failed[AgentStatuses], n)
	}
	if got, want := listFiles(t, out), goldenWithout(t, "agent-statuses/"); !slices.Equal(got, want) {
		t.Errorf("files written\ngot:  %q\nwant: %q", got, want)
	}
}

// goldenAgentStatus is the golden backup's file for the agent status named name
func goldenAgentStatus(name string) string {
	return filepath.Join(goldenBackup, string(AgentStatuses), name+jsonExtn)
}

// TestRestoreAgentStatusSkipsSystemStatuses leaves the instance's own Available and Offline alone, in place and with
// --create: restore can neither make nor change them
func TestRestoreAgentStatusSkipsSystemStatuses(t *testing.T) {
	for _, name := range []string{"Available", "Offline"} {
		for _, newName := range []string{"", "example-copy"} {
			dst := &fakeConnect{}
			cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: goldenAgentStatus(name),
				Element: AgentStatuses, NewName: newName, ConnectSvc: dst}
			if err := cr.Restore(context.Background()); err != nil {
				t.Errorf("%s %q: %v", name, newName, err)
			}
			if len(dst.calls) != 0 {
				t.Errorf("%s %q: calls %s, want none", name, newName, describeCalls(dst.calls))
			}
		}
	}
}

// TestRestoreAgentStatusIntoAnotherInstance restores the custom status over the one of its name in another instance,
// and refuses, naming --create, when there's none there
func TestRestoreAgentStatusIntoAnotherInstance(t *testing.T) {
	target := targetFrom(t, AgentStatuses)
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: goldenAgentStatus("example-agent-status"),
		Element: AgentStatuses, ConnectSvc: target}
	if err := cr.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if names := target.writeNames(); !slices.Equal(names, []string{"UpdateAgentStatus", "TagResource"}) {
		t.Fatalf("calls %q, want the status updated and tagged", names)
	}
	if in := target.writes[0].(*connect.UpdateAgentStatusInput); aws.ToString(in.AgentStatusId) != targetID(testCustomStatusID) {
		t.Errorf("updated %s, want the target's %s", aws.ToString(in.AgentStatusId), targetID(testCustomStatusID))
	}

	empty := targetFrom(t)
	cr = ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: goldenAgentStatus("example-agent-status"),
		Element: AgentStatuses, ConnectSvc: empty}
	if err := cr.Restore(context.Background()); !errors.Is(err, ErrUnmapped) || !strings.Contains(err.Error(), "--create") {
		t.Errorf("Restore() = %v, want ErrUnmapped naming --create", err)
	}
	if len(empty.writes) != 0 {
		t.Errorf("changed the instance: %q", empty.writeNames())
	}
}

// TestRestoreAgentStatusUpdateFails reports a failed update, and tags nothing
func TestRestoreAgentStatusUpdateFails(t *testing.T) {
	dst := &fakeConnect{errs: map[string]error{"UpdateAgentStatus": errBoom}}
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: goldenAgentStatus("example-agent-status"),
		Element: AgentStatuses, ConnectSvc: dst}
	if err := cr.Restore(context.Background()); !errors.Is(err, errBoom) {
		t.Errorf("Restore() = %v, want the update's failure", err)
	}
	if len(dst.calls) != 1 {
		t.Errorf("calls %s, want the update alone", describeCalls(dst.calls))
	}
}
