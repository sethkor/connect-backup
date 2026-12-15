package main

import (
	"context"
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
	"github.com/sethkor/connect-backup"
)

var errBoom = errors.New("boom: the Connect call failed")

// fakeConnect lists one instance, or fails with listErr. A call it doesn't implement panics through the nil
// embedded interface.
type fakeConnect struct {
	connect_backup.ConnectAPI
	listErr error
}

func (f *fakeConnect) ListInstances(_ context.Context, _ *connect.ListInstancesInput, _ ...func(*connect.Options)) (*connect.ListInstancesOutput, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return &connect.ListInstancesOutput{InstanceSummaryList: []types.InstanceSummary{{
		Id:            aws.String("00000000-0000-0000-0000-000000000000"),
		InstanceAlias: aws.String("example-instance"),
	}}}, nil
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
			resp, err := runBackup(context.Background(), connect_backup.ConnectBackup{
				Svc:             tt.svc,
				TheWriter:       &connect_backup.StdoutWriter{},
				ConnectInstance: types.Instance{Id: aws.String(tt.id)},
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

// TestBoolSetting checks the event's value wins, then the environment variable, and false is the default
// (https://github.com/sethkor/connect-backup/issues/78)
func TestBoolSetting(t *testing.T) {
	yes, no := true, false
	tests := []struct {
		name  string
		event *bool
		env   string
		want  bool
	}{
		{"neither set", nil, "", false},
		{"env true", nil, "true", true},
		{"env false", nil, "false", false},
		{"env not a bool", nil, "yes please", false},
		{"event true over env false", &yes, "false", true},
		{"event false over env true", &no, "true", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("BUCKET_OWNER_FULL_CONTROL", tt.env)
			if got := boolSetting("BucketOwnerFullControl", tt.event, "BUCKET_OWNER_FULL_CONTROL"); got != tt.want {
				t.Errorf("boolSetting() = %v, want %v", got, tt.want)
			}
		})
	}
}
