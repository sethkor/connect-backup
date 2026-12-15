package main

import (
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go/aws"
	"github.com/aws/aws-sdk-go/service/connect"
	"github.com/aws/aws-sdk-go/service/connect/connectiface"
	"github.com/sethkor/connect-backup"
)

var errBoom = errors.New("boom: the Connect call failed")

// fakeConnect lists one instance, or fails with listErr. A call it doesn't implement panics through the nil
// embedded interface.
type fakeConnect struct {
	connectiface.ConnectAPI
	listErr error
}

func (f *fakeConnect) ListInstancesPages(_ *connect.ListInstancesInput, fn func(*connect.ListInstancesOutput, bool) bool) error {
	if f.listErr != nil {
		return f.listErr
	}
	fn(&connect.ListInstancesOutput{InstanceSummaryList: []*connect.InstanceSummary{{
		Id:            aws.String("00000000-0000-0000-0000-000000000000"),
		InstanceAlias: aws.String("example-instance"),
	}}}, true)
	return nil
}

// TestRunBackupFails checks a failed backup fails the invocation: it used to answer "Processing Successful"
// (https://github.com/sethkor/connect-backup/issues/60)
func TestRunBackupFails(t *testing.T) {
	tests := []struct {
		name string
		svc  *fakeConnect
		id   string
	}{
		{"list instances fails", &fakeConnect{listErr: errBoom}, ""},
		{"instance not found", &fakeConnect{}, "00000000-0000-0000-0000-0000000000ff"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp, err := runBackup(connect_backup.ConnectBackup{
				Svc:             tt.svc,
				TheWriter:       &connect_backup.StdoutWriter{},
				ConnectInstance: connect.Instance{Id: aws.String(tt.id)},
			})
			if err == nil {
				t.Fatal("runBackup() gave no error")
			}
			if tt.svc.listErr != nil && !errors.Is(err, tt.svc.listErr) {
				t.Errorf("runBackup() = %v, want it to wrap %v", err, tt.svc.listErr)
			}
			if resp.Answer == "Processing Successful" {
				t.Errorf("answer %q after a failure", resp.Answer)
			}
		})
	}
}
