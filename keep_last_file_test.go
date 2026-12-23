package connect_backup

import (
	"bytes"
	"context"
	"errors"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// incompleteItems are the calls whose failure leaves part of an item out, each with the folder of the items they're for
var incompleteItems = map[string]ConnectElement{
	"ListUserProficiencies":             Users,
	"ListViewVersions":                  Views,
	"ListQueueQuickConnects":            Queues,
	"ListQueueEmailAddresses":           Queues,
	"SearchEmailAddresses":              Queues,
	"ListTrafficDistributionGroupUsers": TrafficDistributionGroups,
}

// backupTo backs the fake instance up with w, and returns the counts and Backup's error
func backupTo(w Writer, svc *fakeConnect) (*tally, error) {
	cb := ConnectBackup{Svc: svc, TheWriter: w, ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
		tally: newTally()}
	return cb.tally, cb.Backup(context.Background())
}

// checkKept checks a second backup, whose call failed, kept every one of the first's items, and counted them so
func checkKept(t *testing.T, kind ConnectElement, before, after map[string][]byte, counts *tally, err error) {
	t.Helper()
	if !errors.Is(err, errBoom) || !errors.Is(err, errKept) {
		t.Errorf("Backup() = %v, want it to wrap %v and %v", err, errBoom, errKept)
	}
	if len(before) == 0 {
		t.Fatalf("the first backup wrote no %s", kind)
	}
	for name, want := range before {
		if !bytes.Equal(after[name], want) {
			t.Errorf("%s was replaced by an incomplete one:\n%s", name, after[name])
		}
	}
	if len(after) != len(before) {
		t.Errorf("%d files after, %d before", len(after), len(before))
	}
	if counts.written[kind] != 0 || counts.failed[kind] != len(before) {
		t.Errorf("%s: %d written, %d failed, want 0 and %d", kind, counts.written[kind], counts.failed[kind], len(before))
	}
}

// TestIncompleteItemKeepsLastFile checks an item missing one of its lists doesn't replace the last backup's file in a
// folder, and that the next backup that has it all does
func TestIncompleteItemKeepsLastFile(t *testing.T) {
	for method, kind := range incompleteItems {
		t.Run(method, func(t *testing.T) {
			out := t.TempDir()
			files := func() map[string][]byte {
				names, err := filepath.Glob(filepath.Join(out, testInstanceID, string(kind), "*"))
				if err != nil {
					t.Fatal(err)
				}
				m := map[string][]byte{}
				for _, name := range names {
					if m[name], err = os.ReadFile(name); err != nil {
						t.Fatal(err)
					}
				}
				return m
			}
			if _, err := backupTo(&FileWriter{BasePath: out}, &fakeConnect{}); err != nil {
				t.Fatal(err)
			}
			before := files()
			counts, err := backupTo(&FileWriter{BasePath: out}, failing(method, errBoom))
			checkKept(t, kind, before, files(), counts, err)

			// Whole again: the file is replaced, whatever it held
			for name := range before {
				if err := os.WriteFile(name, []byte("old"), backupFileMode); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := backupTo(&FileWriter{BasePath: out}, &fakeConnect{}); err != nil {
				t.Fatal(err)
			}
			for name, got := range files() {
				if !bytes.Equal(got, before[name]) {
					t.Errorf("%s wasn't written again by a complete backup: %s", name, got)
				}
			}
		})
	}
}

// TestIncompleteItemKeepsLastObject is TestIncompleteItemKeepsLastFile in S3, where a first backup's incomplete item
// is written too
func TestIncompleteItemKeepsLastObject(t *testing.T) {
	for method, kind := range incompleteItems {
		t.Run(method, func(t *testing.T) {
			folder := path.Join("prefix", testInstanceID, string(kind)) + "/"
			objects := func(f *fakeS3) map[string][]byte {
				m := map[string][]byte{}
				for k, v := range f.objects {
					if strings.HasPrefix(k, testBucket+"\x00"+folder) {
						m[k] = v
					}
				}
				return m
			}
			writer := func(f *fakeS3) *S3Writer {
				return &S3Writer{Destination: url.URL{Scheme: "s3", Host: testBucket, Path: "/prefix"}, S3Client: f}
			}

			f := newFakeS3()
			if _, err := backupTo(writer(f), &fakeConnect{}); err != nil {
				t.Fatal(err)
			}
			before := objects(f)
			counts, err := backupTo(writer(f), failing(method, errBoom))
			checkKept(t, kind, before, objects(f), counts, err)

			first := newFakeS3()
			if _, err := backupTo(writer(first), failing(method, errBoom)); !errors.Is(err, errBoom) || errors.Is(err, errKept) {
				t.Errorf("a first backup gave %v, want %v alone", err, errBoom)
			}
			if got := len(objects(first)); got != len(before) {
				t.Errorf("a first backup wrote %d incomplete %s, want %d", got, kind, len(before))
			}
		})
	}
}

// TestRefusedPublishedViewKeepsLastFile checks a view that has versions, but whose published content Connect refuses,
// doesn't replace the last backup's file, which has it
func TestRefusedPublishedViewKeepsLastFile(t *testing.T) {
	out := t.TempDir()
	if _, err := backupTo(&FileWriter{BasePath: out}, &fakeConnect{}); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(out, testInstanceID, string(Views), "example-view.json")
	before, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	refused := &types.InvalidRequestException{Message: aws.String("refused")}
	counts, err := backupTo(&FileWriter{BasePath: out}, failing("DescribeView published", refused))
	if !errors.Is(err, refused) || !errors.Is(err, errKept) || counts.failed[Views] != 1 {
		t.Errorf("Backup() = %v, %d views failed, want %v and %v, and 1", err, counts.failed[Views], refused, errKept)
	}
	after, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after, before) {
		t.Errorf("the view's file was replaced by an incomplete one:\n%s", after)
	}
}
