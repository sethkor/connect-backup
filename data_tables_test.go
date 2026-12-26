package connect_backup

import (
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// TestBackupDataTablesReadBack reads each table's file back: the columns, records and values of every page, and empty
// lists, not none, for a table with nothing in it
func TestBackupDataTablesReadBack(t *testing.T) {
	out, cb, err := backupFake(t, &fakeConnect{})
	if err != nil {
		t.Fatal(err)
	}
	checkNewer(t, out, cb, DataTables, nil, len(testDataTables()), 0, 0)

	var got dataTableBackup
	readBackup(t, out, DataTables, "example-table", &got)
	if aws.ToString(got.Id) != testDataTableID || len(got.Attributes) != 2 || len(got.PrimaryValues) != 2 || len(got.Values) != 3 {
		t.Fatalf("read back %+v", got)
	}
	if a := got.Attributes[0]; !a.Primary || got.Attributes[1].Validation == nil {
		t.Errorf("columns read back as %+v", got.Attributes)
	}
	if v := got.Values[0]; aws.ToString(v.Value) != "no" || v.PrimaryValues == nil || len(v.PrimaryValues) != 0 {
		t.Errorf("the default read back as %+v", v)
	}
	if v := got.Values[2]; len(v.PrimaryValues) != 1 || aws.ToString(v.PrimaryValues[0].Value) != "south" || aws.ToString(v.Value) != "no" {
		t.Errorf("the last value read back as %+v", v)
	}

	var empty dataTableBackup
	readBackup(t, out, DataTables, "example%2Fempty table", &empty)
	if aws.ToString(empty.Id) != testEmptyDataTableID || empty.Attributes == nil || empty.PrimaryValues == nil || empty.Values == nil {
		t.Errorf("the empty table read back as %+v", empty)
	}
}

// TestBackupDataTableListFails checks a table one of whose lists fails is written without it, not with none, and counted
// as failed (TestIncompleteItemKeepsLastFile checks the last backup's file is kept), and one deleted meanwhile is skipped,
// but not one that's still there
func TestBackupDataTableListFails(t *testing.T) {
	n := len(testDataTables())
	for method, missing := range map[string]func(dataTableBackup) bool{
		"ListDataTableAttributes":    func(b dataTableBackup) bool { return b.Attributes == nil && b.Values != nil },
		"ListDataTablePrimaryValues": func(b dataTableBackup) bool { return b.PrimaryValues == nil && b.Values != nil },
		"ListDataTableValues":        func(b dataTableBackup) bool { return b.Values == nil && b.Attributes != nil },
	} {
		t.Run(method, func(t *testing.T) {
			out, cb, err := backupFake(t, failing(method, errBoom))
			if !errors.Is(err, errBoom) {
				t.Errorf("Backup() = %v, want %v", err, errBoom)
			}
			checkNewer(t, out, cb, DataTables, nil, 0, n, 0)
			var got dataTableBackup
			readBackup(t, out, DataTables, "example-table", &got)
			if !missing(got) {
				t.Errorf("read back %+v, want the failed list alone left out", got)
			}
		})
		t.Run(method+" deleted", func(t *testing.T) {
			gone := &types.ResourceNotFoundException{Message: aws.String("not found")}
			out, cb, err := backupFake(t, &fakeConnect{errs: map[string]error{method: gone, "DescribeDataTable again": gone}})
			if err != nil {
				t.Errorf("Backup() = %v, want nil: the tables are skipped", err)
			}
			checkNewer(t, out, cb, DataTables, []string{"data-tables/"}, 0, 0, n)
			out, cb, err = backupFake(t, failing(method, gone))
			if !errors.Is(err, gone) {
				t.Errorf("Backup() = %v, want %v: the tables are still there", err, gone)
			}
			checkNewer(t, out, cb, DataTables, nil, 0, n, 0)
		})
	}
}
