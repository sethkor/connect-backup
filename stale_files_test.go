package connect_backup

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
)

// TestRestoreBackupStaleFile backs up over a folder that holds a renamed queue's old file and a deleted queue's, then
// restores the whole of it: only the current queue is made (https://github.com/sethkor/connect-backup/issues/264,
// https://github.com/sethkor/connect-backup/issues/269)
func TestRestoreBackupStaleFile(t *testing.T) {
	root := goldenEdited(t, nil)
	data, err := os.ReadFile(filepath.Join(root, string(Queues), "example-queue.json"))
	if err != nil {
		t.Fatal(err)
	}
	renamed := strings.ReplaceAll(string(data), `"Name":"example-queue"`, `"Name":"z-old-queue"`)
	deleted := strings.NewReplacer(`"Name":"example-queue"`, `"Name":"z-deleted-queue"`, testQueueID,
		"00000000-0000-0000-0000-0000000000ee").Replace(string(data))
	later := time.Now().Add(time.Hour)
	for name, text := range map[string]string{"z-old-queue.json": renamed, "z-deleted-queue.json": deleted} {
		file := filepath.Join(root, string(Queues), name)
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(file, later, later); err != nil {
			t.Fatal(err)
		}
	}
	target := targetFrom(t, notRestorable...)
	target.objects[HoursOfOperation] = targetChildHours()
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: root,
		ConnectSvc: target, CreateMissing: true}
	if err := cr.RestoreBackup(context.Background()); err != nil {
		t.Fatal(err)
	}
	var made []string
	for _, w := range target.writes {
		if q, ok := w.(*connect.CreateQueueInput); ok {
			made = append(made, aws.ToString(q.Name))
		}
	}
	if !slices.Equal(made, []string{"example-queue"}) {
		t.Errorf("made queues %q, want example-queue alone", made)
	}
}
