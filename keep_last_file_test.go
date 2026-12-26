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
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// incompleteItems are the calls whose failure leaves part of an item out, each with the items they're for
var incompleteItems = map[string]ConnectElement{
	"ListUserProficiencies":             Users,
	"ListViewVersions":                  Views,
	"ListQueueQuickConnects":            Queues,
	"ListQueueEmailAddresses":           Queues,
	"SearchEmailAddresses":              Queues,
	"ListTrafficDistributionGroupUsers": TrafficDistributionGroups,
	"ListContactFlows":                  PhoneNumbers, // their flows' names
	"ListDataTableAttributes":           DataTables,
	"ListDataTablePrimaryValues":        DataTables,
	"ListDataTableValues":               DataTables,
	"ListWorkspacePages":                Workspaces,
	"ListWorkspaceMedia":                Workspaces,
	"SearchWorkspaceAssociations":       Workspaces,
	"ListUseCases":                      IntegrationAssociations,
}

// itemsPath is where kind's items are in an instance's backup: the start of each one's path
func itemsPath(kind ConnectElement) string {
	if kind == IntegrationAssociations {
		return common + "/integration-associations.json"
	}
	return string(kind) + "/"
}

// backupTo backs the fake instance up with w, and returns the counts and Backup's error
func backupTo(w Writer, svc ConnectAPI) (*tally, error) {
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
				names, err := filepath.Glob(filepath.Join(out, testInstanceID) + "/" + itemsPath(kind) + "*")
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
			folder := path.Join("prefix", testInstanceID) + "/" + itemsPath(kind)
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
	refused := &types.ResourceNotFoundException{Message: aws.String("refused")}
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

// TestUnroutedPhoneNumberReplacesLastFile checks a number that's no longer routed to a flow has nothing missing when the
// flows can't be listed for their names: its file is replaced
func TestUnroutedPhoneNumberReplacesLastFile(t *testing.T) {
	out := t.TempDir()
	if _, err := backupTo(&FileWriter{BasePath: out}, &fakeConnect{}); err != nil {
		t.Fatal(err)
	}
	// One association, of another number, so the flows are listed
	other := [][]types.FlowAssociationSummary{{{FlowId: aws.String(testFlowID), ResourceId: aws.String(testOtherPhoneID)}}}
	counts, err := backupTo(&FileWriter{BasePath: out}, &fakeConnect{flowAssociationPages: other,
		errs: map[string]error{"ListContactFlows": errBoom}})
	if !errors.Is(err, errBoom) || errors.Is(err, errKept) || counts.written[PhoneNumbers] != 1 {
		t.Errorf("Backup() = %v, %d numbers written, want %v, no file kept, and 1", err, counts.written[PhoneNumbers], errBoom)
	}
	var got phoneNumberBackup
	readBackup(t, out, PhoneNumbers, testPhoneNumber, &got)
	if got.PhoneNumber == nil || got.FlowAssociation != nil {
		t.Errorf("the number's file has flow %v, want the number with none", got.FlowAssociation)
	}
}

// secondFlowPageFails lists the fake's flows on a first page, and fails on the next
type secondFlowPageFails struct{ *fakeConnect }

func (f secondFlowPageFails) ListContactFlows(ctx context.Context, in *connect.ListContactFlowsInput, _ ...func(*connect.Options)) (*connect.ListContactFlowsOutput, error) {
	if in.NextToken != nil {
		return nil, errBoom
	}
	out, err := f.fakeConnect.ListContactFlows(ctx, in)
	if err == nil {
		out.NextToken = aws.String("2")
	}
	return out, err
}

// TestNamedPhoneNumberReplacesLastFile checks a number whose flow was listed before the flows' list failed has nothing
// missing: its file is replaced
func TestNamedPhoneNumberReplacesLastFile(t *testing.T) {
	out := t.TempDir()
	if _, err := backupTo(&FileWriter{BasePath: out}, &fakeConnect{}); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(out, testInstanceID, string(PhoneNumbers), testPhoneNumber+".json")
	want, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte("old"), backupFileMode); err != nil {
		t.Fatal(err)
	}
	counts, err := backupTo(&FileWriter{BasePath: out}, secondFlowPageFails{&fakeConnect{}})
	if !errors.Is(err, errBoom) || errors.Is(err, errKept) || counts.written[PhoneNumbers] != 1 {
		t.Errorf("Backup() = %v, %d numbers written, want %v, no file kept, and 1", err, counts.written[PhoneNumbers], errBoom)
	}
	got, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("the number's file holds\n%s\nwant\n%s", got, want)
	}
}
