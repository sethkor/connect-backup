package connect_backup

import (
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// TestBackupTestCasesReadBack reads each test case's file back: the published content of one that's published, the saved
// content of one that never was, and both of one edited since
func TestBackupTestCasesReadBack(t *testing.T) {
	out, cb, err := backupFake(t, &fakeConnect{})
	if err != nil {
		t.Fatal(err)
	}
	checkNewer(t, out, cb, TestCases, nil, len(testTestCases()), 0, 0)
	for id, want := range map[string]struct {
		status    types.TestCaseStatus
		published bool
	}{
		testCaseID:       {types.TestCaseStatusPublished, false},
		testSavedCaseID:  {types.TestCaseStatusSaved, false},
		testEditedCaseID: {types.TestCaseStatusSaved, true},
	} {
		var got testCaseBackup
		readBackup(t, out, TestCases, id, &got)
		if aws.ToString(got.Id) != id || got.Status != want.status || (got.Published != nil) != want.published {
			t.Errorf("test case %s: read back %+v", id, got)
		}
		if got.Published != nil && (got.Published.Status != types.TestCaseStatusPublished ||
			aws.ToString(got.Published.Content) == aws.ToString(got.Content)) {
			t.Errorf("test case %s: published content read back as %+v", id, got.Published)
		}
	}
}

// TestBackupTestCasePublishedRefused checks a test case listed as published, whose published content Connect refuses, is
// a failure
func TestBackupTestCasePublishedRefused(t *testing.T) {
	refused := &types.InvalidRequestException{Message: aws.String("refused")}
	out, cb, err := backupFake(t, failing("DescribeTestCase published", refused))
	if !errors.Is(err, refused) {
		t.Errorf("Backup() = %v, want %v", err, refused)
	}
	checkNewer(t, out, cb, TestCases, nil, 1, 2, 0)
}
