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
