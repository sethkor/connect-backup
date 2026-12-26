package connect_backup

import (
	"context"
	"io/fs"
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

// backupEmail backs the fake instance src up and returns the folder of its files, its counts and Backup's error
func backupEmail(t *testing.T, src *fakeConnect) (string, *tally, error) {
	t.Helper()
	out := t.TempDir()
	cb := ConnectBackup{Svc: src, TheWriter: &FileWriter{BasePath: out}, RawFlow: true,
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)}, tally: newTally()}
	err := cb.Backup(context.Background())
	return out, cb.tally, err
}

// readBackup reads one file of the backup under out into v
func readBackup(t *testing.T, out string, element ConnectElement, name string, v any) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(out, testInstanceID, string(element), name+jsonExtn))
	if err != nil {
		t.Fatal(err)
	}
	if err := decodeBackup(data, v); err != nil {
		t.Fatal(err)
	}
}

// TestBackupEmailAddressesReadBack reads back every address's file, alias and tags included, from every page of the
// search, and the queue's file, which names both pages of its addresses, each with the address itself
func TestBackupEmailAddressesReadBack(t *testing.T) {
	out, _, err := backupEmail(t, &fakeConnect{})
	if err != nil {
		t.Fatal(err)
	}
	all := testEmailAddresses()
	for _, want := range all {
		var got emailAddressBackup
		readBackup(t, out, EmailAddresses, aws.ToString(want.EmailAddress), &got)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("email address read back\ngot:  %s\nwant: %s", dump(reflect.ValueOf(got)), dump(reflect.ValueOf(want)))
		}
	}

	var q queueBackup
	readBackup(t, out, Queues, "example-queue", &q)
	pages := testQueueEmailAddressPages()
	want := []queueEmailAddress{{pages[0][0], all[0].EmailAddress}, {pages[1][0], all[2].EmailAddress}}
	if !reflect.DeepEqual(q.EmailAddresses, want) {
		t.Errorf("queue's email addresses read back\ngot:  %s\nwant: %s", dump(reflect.ValueOf(q.EmailAddresses)),
			dump(reflect.ValueOf(want)))
	}
}

// TestBackupNoEmailAddresses checks an instance with no email addresses backs up without asking for a queue's, which
// Connect might refuse where the email channel isn't set up
func TestBackupNoEmailAddresses(t *testing.T) {
	src := failing("ListQueueEmailAddresses", errBoom)
	src.noEmailAddresses = true
	out, _, err := backupEmail(t, src)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := listFiles(t, out), goldenWithout(t, "email-addresses/"); !slices.Equal(got, want) {
		t.Errorf("files written\ngot:  %q\nwant: %q", got, want)
	}
	var q queueBackup
	readBackup(t, out, Queues, "example-queue", &q)
	if q.EmailAddresses == nil || len(q.EmailAddresses) != 0 {
		t.Errorf("queue's email addresses %v, want an empty list", q.EmailAddresses)
	}
}

// TestBackupQueueEmailAddressesUnknown checks a queue whose email addresses can't be listed is written without them,
// not with none, and with its quick connects: denied the search, no queue counts as failed; denied the queue's own
// list, it does
func TestBackupQueueEmailAddressesUnknown(t *testing.T) {
	denied := &types.AccessDeniedException{Message: aws.String("not authorized")}
	for method, failed := range map[string]int{"SearchEmailAddresses": 0, "ListQueueEmailAddresses": 1} {
		t.Run(method, func(t *testing.T) {
			out, counts, err := backupEmail(t, failing(method, denied))
			if err == nil || !strings.Contains(err.Error(), "not authorized") {
				t.Fatalf("Backup() = %v, want the denied call", err)
			}
			if n := strings.Count(err.Error(), "not authorized"); n != 1 {
				t.Errorf("the denied call is reported %d times, want 1: %v", n, err)
			}
			if counts.failed[Queues] != failed {
				t.Errorf("%d queues failed, want %d", counts.failed[Queues], failed)
			}
			var q queueBackup
			readBackup(t, out, Queues, "example-queue", &q)
			if q.Queue == nil || len(q.QuickConnects) == 0 || q.EmailAddresses != nil {
				t.Errorf("queue file %s, want the queue and its quick connects, without EmailAddresses",
					dump(reflect.ValueOf(q)))
			}
		})
	}
}

// TestBackupQueueEmailAddressesWithoutQuickConnects checks a queue whose quick connects can't be listed still has its
// email addresses
func TestBackupQueueEmailAddressesWithoutQuickConnects(t *testing.T) {
	out, _, err := backupEmail(t, failing("ListQueueQuickConnects", errBoom))
	if err == nil {
		t.Fatal("Backup() gave no error")
	}
	var q queueBackup
	readBackup(t, out, Queues, "example-queue", &q)
	if q.QuickConnects != nil || len(q.EmailAddresses) != 2 {
		t.Errorf("queue file %s, want no QuickConnects and both email addresses", dump(reflect.ValueOf(q)))
	}
}

// TestBackupEmailAddressDescribe checks an address deleted since it was listed is skipped, and an answer without an
// address is a failure
func TestBackupEmailAddressDescribe(t *testing.T) {
	n := len(testEmailAddresses())
	_, counts, err := backupEmail(t, failing("DescribeEmailAddress",
		&types.ResourceNotFoundException{Message: aws.String("not found")}))
	if err != nil || counts.skipped[EmailAddresses] != n || counts.failed[EmailAddresses] != 0 {
		t.Errorf("deleted: Backup() = %v, %d skipped, %d failed, want nil, %d and 0", err,
			counts.skipped[EmailAddresses], counts.failed[EmailAddresses], n)
	}
	_, counts, err = backupEmail(t, &fakeConnect{noEmailAddressInAnswer: true})
	if err == nil || counts.failed[EmailAddresses] != n {
		t.Errorf("no address: Backup() = %v, %d failed, want an error and %d", err, counts.failed[EmailAddresses], n)
	}
}

// emailPathErrWriter fails every write as a file write fails: with the file's path, which holds the address
type emailPathErrWriter struct{ failingWriter }

func (emailPathErrWriter) write(interface{}) error {
	return &fs.PathError{Op: "open", Path: filepath.Join("backup", "email-addresses", "support@example.com.json"),
		Err: fs.ErrPermission}
}

// TestBackupEmailAddressErrorsHaveNoAddress checks a failure names an address by its ID: addresses stay out of the logs
func TestBackupEmailAddressErrorsHaveNoAddress(t *testing.T) {
	for name, cb := range map[string]ConnectBackup{
		"describe": {Svc: failing("DescribeEmailAddress", errBoom), TheWriter: emailPathErrWriter{}},
		"write":    {Svc: &fakeConnect{}, TheWriter: emailPathErrWriter{}},
	} {
		cb.ConnectInstance = types.Instance{Id: aws.String(testInstanceID)}
		err := cb.backupEmailAddresses(context.Background())
		if err == nil || !strings.Contains(err.Error(), testEmailID) || strings.Contains(err.Error(), "@") {
			t.Errorf("%s: error %v, want the address's ID and no address", name, err)
		}
	}
}

// countedSearches counts the searches for the instance's email addresses, each by its first page
type countedSearches struct {
	*fakeConnect
	searches int
}

func (f *countedSearches) SearchEmailAddresses(ctx context.Context, in *connect.SearchEmailAddressesInput, _ ...func(*connect.Options)) (*connect.SearchEmailAddressesOutput, error) {
	if in.NextToken == nil {
		f.searches++
	}
	return f.fakeConnect.SearchEmailAddresses(ctx, in)
}

// TestBackupSearchesEmailAddressesOnce checks an instance's backup searches for its email addresses once, for their files
// and its queues', and the next instance's backup again
func TestBackupSearchesEmailAddressesOnce(t *testing.T) {
	fake := &countedSearches{fakeConnect: &fakeConnect{}}
	cb := ConnectBackup{Svc: fake, TheWriter: &FileWriter{BasePath: t.TempDir()}}
	for want := 1; want <= 2; want++ {
		if err := cb.backupOneInstance(context.Background(), aws.String(testInstanceID)); err != nil {
			t.Fatal(err)
		}
		if fake.searches != want {
			t.Errorf("%d searches after %d instances", fake.searches, want)
		}
	}
}
