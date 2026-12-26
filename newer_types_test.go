package connect_backup

import (
	"bytes"
	"errors"
	"log"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
	"github.com/aws/smithy-go"
)

// newerTypes are the types of https://github.com/sethkor/connect-backup/issues/127: each one's list and describe calls,
// and how many of its items the fake has
var newerTypes = []struct {
	kind           ConnectElement
	list, describe string
	items          int
}{
	{DataTables, "ListDataTables", "DescribeDataTable", len(testDataTables())},
	{Metrics, "ListMetrics", "DescribeMetric", len(testMetrics())},
	{Notifications, "ListNotifications", "DescribeNotification", len(testNotifications())},
	{Workspaces, "ListWorkspaces", "DescribeWorkspace", len(testWorkspaces())},
	{TestCases, "ListTestCases", "DescribeTestCase", len(testTestCases())},
	{ExtractionDefinitions, "ListExtractionDefinitions", "DescribeExtractionDefinition", len(testExtractionDefinitions())},
}

// checkNewer checks the backup under out holds every golden file but those under missing, and kind's counts
func checkNewer(t *testing.T, out string, cb ConnectBackup, kind ConnectElement, missing []string, wantWritten, wantFailed, wantSkipped int) {
	t.Helper()
	if got, want := listFiles(t, out), goldenWithout(t, missing...); !slices.Equal(got, want) {
		t.Errorf("files written\ngot:  %q\nwant: %q", got, want)
	}
	if w, f, s := cb.tally.of(kind); w != wantWritten || f != wantFailed || s != wantSkipped {
		t.Errorf("%s: %d written, %d failed, %d skipped, want %d, %d and %d", kind, w, f, s, wantWritten, wantFailed, wantSkipped)
	}
}

// TestBackupNewerTypesMissing checks an instance or Region without one of the features backs up without it, saying so,
// with a warning when Connect only calls the request invalid, and that a denied list, which may be a role that lacks the
// permission, is a failure
func TestBackupNewerTypesMissing(t *testing.T) {
	for _, nt := range newerTypes {
		folder := []string{string(nt.kind) + "/"}
		for _, refused := range []smithy.APIError{
			&types.InvalidRequestException{Message: aws.String("not available")},
			&types.InvalidParameterException{Message: aws.String("not available")},
			&types.ResourceNotFoundException{Message: aws.String("not found")},
			&smithy.GenericAPIError{Code: "UnknownOperationException", Message: "unknown"},
		} {
			t.Run(string(nt.kind)+" "+refused.ErrorCode(), func(t *testing.T) {
				var logs bytes.Buffer
				log.SetOutput(&logs)
				t.Cleanup(func() { log.SetOutput(os.Stderr) })
				out, cb, err := backupFake(t, failing(nt.list, refused))
				if err != nil {
					t.Fatalf("Backup() = %v, want nil: the type is skipped", err)
				}
				warned := strings.Contains(logs.String(), "The backup has no "+string(nt.kind)+":")
				if want := strings.HasPrefix(refused.ErrorCode(), "Invalid"); warned != want {
					t.Errorf("warned: %t, want %t:\n%s", warned, want, logs.String())
				}
				checkNewer(t, out, cb, nt.kind, folder, 0, 0, 1)
			})
		}
		t.Run(string(nt.kind)+" denied", func(t *testing.T) {
			out, cb, err := backupFake(t, failing(nt.list, &types.AccessDeniedException{Message: aws.String("not authorized")}))
			if !errors.As(err, new(*types.AccessDeniedException)) || PermissionHint(err, "") == "" {
				t.Fatalf("Backup() = %v, want the denied call, with a hint", err)
			}
			checkNewer(t, out, cb, nt.kind, folder, 0, 1, 0)
		})
	}
}

// TestBackupNewerTypesLaterPageRefused checks a list refused after its first page is a failure, not a missing feature,
// and that the items it gave are backed up
func TestBackupNewerTypesLaterPageRefused(t *testing.T) {
	for _, tt := range []struct {
		kind  ConnectElement
		list  string
		first string // the first page's one item's file
	}{
		{DataTables, "ListDataTables", "example-table"},
		{Metrics, "ListMetrics", testMetricID},
		{Notifications, "ListNotifications", testNotificationID},
		{Workspaces, "ListWorkspaces", "example-workspace"},
		{TestCases, "ListTestCases", testCaseID},
		{ExtractionDefinitions, "ListExtractionDefinitions", "example-extraction"},
	} {
		t.Run(string(tt.kind), func(t *testing.T) {
			out, cb, err := backupFake(t, failing(tt.list+" later page", &types.InvalidRequestException{Message: aws.String("bad token")}))
			if !errors.As(err, new(*types.InvalidRequestException)) {
				t.Errorf("Backup() = %v, want the refusal", err)
			}
			var missing []string
			first := string(tt.kind) + "/" + tt.first + jsonExtn
			for _, f := range goldenWithout(t) {
				if f = strings.TrimPrefix(f, testInstanceID+"/"); strings.HasPrefix(f, string(tt.kind)+"/") && f != first {
					missing = append(missing, f)
				}
			}
			checkNewer(t, out, cb, tt.kind, missing, 1, 1, 0)
		})
	}
}

// TestBackupNewerTypesDescribe checks an item deleted since it was listed is skipped, and that a describe that's denied
// or answers without the item is a failure
func TestBackupNewerTypesDescribe(t *testing.T) {
	for _, nt := range newerTypes {
		folder := []string{string(nt.kind) + "/"}
		t.Run(string(nt.kind)+" deleted", func(t *testing.T) {
			out, cb, err := backupFake(t, failing(nt.describe, &types.ResourceNotFoundException{Message: aws.String("not found")}))
			if err != nil {
				t.Fatalf("Backup() = %v, want nil: the items are skipped", err)
			}
			checkNewer(t, out, cb, nt.kind, folder, 0, 0, nt.items)
		})
		t.Run(string(nt.kind)+" denied", func(t *testing.T) {
			out, cb, err := backupFake(t, failing(nt.describe, &types.AccessDeniedException{Message: aws.String("not authorized")}))
			if !errors.As(err, new(*types.AccessDeniedException)) {
				t.Fatalf("Backup() = %v, want the denied call", err)
			}
			checkNewer(t, out, cb, nt.kind, folder, 0, nt.items, 0)
		})
		t.Run(string(nt.kind)+" no answer", func(t *testing.T) {
			_, cb, err := backupFake(t, &fakeConnect{noNewerTypeInAnswer: true})
			if err == nil {
				t.Fatal("Backup() = nil, want an error")
			}
			if _, failed, _ := cb.tally.of(nt.kind); failed != nt.items {
				t.Errorf("%d failed, want %d", failed, nt.items)
			}
		})
	}
}

// TestDescribeBoth checks which of an item's contents describeBoth keeps, and which refusals it takes for one that isn't
// there. gone is an item deleted once its saved content was read.
func TestDescribeBoth(t *testing.T) {
	refused := &types.InvalidRequestException{Message: aws.String("refused")}
	notFound := &types.ResourceNotFoundException{Message: aws.String("not found")}
	type answer struct {
		content string
		err     error
	}
	for name, tt := range map[string]struct {
		saved, published answer
		gone, listed     bool
		newest, last     string // the contents kept
		refused, err     error
	}{
		"published":                       {saved: answer{content: "a"}, published: answer{content: "a"}, listed: true, newest: "a"},
		"edited":                          {saved: answer{content: "b"}, published: answer{content: "a"}, listed: true, newest: "b", last: "a"},
		"never published":                 {saved: answer{content: "a"}, published: answer{err: refused}, newest: "a"},
		"never published, not found":      {saved: answer{content: "a"}, published: answer{err: notFound}, newest: "a"},
		"nothing saved":                   {saved: answer{err: notFound}, published: answer{content: "a"}, listed: true, newest: "a"},
		"published, but refused":          {saved: answer{content: "b"}, published: answer{err: refused}, listed: true, newest: "b", refused: refused},
		"deleted":                         {saved: answer{err: notFound}, published: answer{err: notFound}, listed: true, err: notFound},
		"deleted after its saved content": {saved: answer{content: "a"}, published: answer{err: notFound}, gone: true, listed: true, err: notFound},
		"both refused":                    {saved: answer{err: refused}, published: answer{err: refused}, listed: true, err: refused},
		"one refused, one not found":      {saved: answer{err: notFound}, published: answer{err: refused}, listed: true, err: refused},
		"one not found, one refused":      {saved: answer{err: refused}, published: answer{err: notFound}, listed: true, err: refused},
		"saved fails":                     {saved: answer{err: errBoom}, published: answer{content: "a"}, listed: true, err: errBoom},
		"published fails":                 {saved: answer{content: "a"}, published: answer{err: errBoom}, listed: true, err: errBoom},
	} {
		t.Run(name, func(t *testing.T) {
			calls := 0
			both, err := describeBoth(func(saved bool) (*string, error) {
				calls++
				a := tt.published
				if saved {
					a = tt.saved
					if tt.gone && calls > 1 {
						a.err = notFound
					}
				}
				if a.err != nil {
					return nil, a.err
				}
				return &a.content, nil
			}, tt.listed, func(a, b string) bool { return a == b })
			if !errors.Is(err, tt.err) || !errors.Is(both.refused, tt.refused) {
				t.Fatalf("error %v, refused %v, want %v and %v", err, both.refused, tt.err, tt.refused)
			}
			if (both.unpublished != nil) != strings.HasPrefix(name, "never published") {
				t.Errorf("unpublished: %v", both.unpublished)
			}
			if aws.ToString(both.newest) != tt.newest || aws.ToString(both.published) != tt.last {
				t.Errorf("newest %q, published %q, want %q and %q", aws.ToString(both.newest), aws.ToString(both.published), tt.newest, tt.last)
			}
		})
	}
}

// TestUnionsListed checks every union the newer types hold is listed in unions
func TestUnionsListed(t *testing.T) {
	checkUnionsListed(t, dataTableBackup{}, metricBackup{}, types.Notification{}, workspaceBackup{}, testCaseBackup{},
		types.ExtractionDefinition{})
}
