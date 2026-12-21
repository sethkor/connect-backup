package connect_backup

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// TestBackupLexV2Fails checks a failed ListBots (Lex V2) is reported and doesn't stop the V1 bots being written
// (https://github.com/sethkor/connect-backup/issues/59)
func TestBackupLexV2Fails(t *testing.T) {
	out := t.TempDir()
	fw := &FileWriter{BasePath: out}
	if err := fw.init(testInstanceID); err != nil {
		t.Fatal(err)
	}
	denied := errors.New("AccessDeniedException: not authorized to perform connect:ListBots")
	cb := ConnectBackup{
		Svc:             &fakeConnect{listBotsErr: denied},
		TheWriter:       fw,
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
	}
	if err := cb.backupLex(context.Background()); !errors.Is(err, denied) {
		t.Errorf("backupLex() = %v, want it to wrap %v", err, denied)
	}
	common := filepath.Join(out, testInstanceID, "common")
	if _, err := os.Stat(filepath.Join(common, "lex-bots.json")); err != nil {
		t.Errorf("V1 bots not written: %v", err)
	}
	if _, err := os.Stat(filepath.Join(common, "lex-v2-bots.json")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("lex-v2-bots.json: %v, want it absent", err)
	}
}

// TestBackupLexWriteError checks a failed write is returned, not dropped (it was, and nothing reported it)
func TestBackupLexWriteError(t *testing.T) {
	cb := ConnectBackup{
		Svc:             &fakeConnect{},
		TheWriter:       &failingWriter{},
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
	}
	if err := cb.backupLex(context.Background()); !errors.Is(err, errWriteFailed) {
		t.Errorf("backupLex() = %v, want it to wrap %v", err, errWriteFailed)
	}
}
