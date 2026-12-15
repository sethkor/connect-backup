package connect_backup

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

var update = flag.Bool("update", false, "rewrite the golden files in testdata/ from this run")

// goldenDir holds a backup of fakeConnect's instance, file for file, as FileWriter writes it
var goldenDir = filepath.Join("testdata", "golden")

// listFiles returns the files under root, as slash-separated paths relative to root, sorted
func listFiles(t *testing.T, root string) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(files)
	return files
}

// normalise drops carriage returns (a Windows checkout may add them) and one trailing newline from a golden file
func normalise(b []byte) []byte {
	b = bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
	return bytes.TrimSuffix(b, []byte("\n"))
}

// TestBackupGolden backs up the fake instance to a folder and compares every file with testdata/golden. The golden
// files pin the backup format: file names, folders and the JSON itself. After an intended change, rewrite them with
//
//	go test -run TestBackupGolden -update
//
// and review the diff.
func TestBackupGolden(t *testing.T) {
	out := t.TempDir()
	cb := ConnectBackup{
		Svc:             &fakeConnect{},
		TheWriter:       &FileWriter{BasePath: out},
		RawFlow:         true,
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
	}
	if err := cb.Backup(context.Background()); err != nil {
		t.Fatal(err)
	}

	got := listFiles(t, out)

	if *update {
		if err := os.RemoveAll(goldenDir); err != nil {
			t.Fatal(err)
		}
		for _, f := range got {
			b, err := os.ReadFile(filepath.Join(out, filepath.FromSlash(f)))
			if err != nil {
				t.Fatal(err)
			}
			dst := filepath.Join(goldenDir, filepath.FromSlash(f))
			if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(dst, append(b, '\n'), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return
	}

	want := listFiles(t, goldenDir)
	if !slices.Equal(got, want) {
		t.Errorf("backup files differ from %s\ngot:  %q\nwant: %q", goldenDir, got, want)
	}

	for _, f := range got {
		wantBody, err := os.ReadFile(filepath.Join(goldenDir, filepath.FromSlash(f)))
		if err != nil {
			continue // reported above
		}
		gotBody, err := os.ReadFile(filepath.Join(out, filepath.FromSlash(f)))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(gotBody, normalise(wantBody)) {
			t.Errorf("%s differs from its golden file\ngot:  %s\nwant: %s", f, gotBody, normalise(wantBody))
		}
	}
}

// TestBackupUnknownInstance checks that an instance ID the account doesn't have is an error and writes nothing
// (https://github.com/sethkor/connect-backup/issues/60: it exited 0)
func TestBackupUnknownInstance(t *testing.T) {
	out := t.TempDir()
	cb := ConnectBackup{
		Svc:             &fakeConnect{},
		TheWriter:       &FileWriter{BasePath: out},
		ConnectInstance: types.Instance{Id: aws.String("00000000-0000-0000-0000-0000000000ff")},
	}
	if err := cb.Backup(context.Background()); err == nil {
		t.Error("Backup() of an unknown instance gave no error")
	}
	if files := listFiles(t, out); len(files) != 0 {
		t.Errorf("wrote %q", files)
	}
}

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

var errWriteFailed = errors.New("write failed")

// failingWriter fails every write
type failingWriter struct{}

func (failingWriter) init(string) error                    { return nil }
func (failingWriter) write(interface{}) error              { return errWriteFailed }
func (failingWriter) writeList(string, interface{}) error  { return errWriteFailed }
func (failingWriter) writeFlowString(string, string) error { return errWriteFailed }
