package main

import (
	"context"
	"errors"
	"net/url"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
	"github.com/sethkor/connect-backup"
)

const testInstanceID = "00000000-0000-0000-0000-000000000000"

var errBoom = errors.New("boom: the Connect call failed")

// fakeConnect answers rename-flows's calls; describeErr and renameErr make them fail. A call it doesn't implement
// panics through the nil embedded interface.
type fakeConnect struct {
	connect_backup.ConnectAPI
	describeErr, renameErr error
	renamed                []string
}

func (f *fakeConnect) DescribeInstance(_ context.Context, _ *connect.DescribeInstanceInput, _ ...func(*connect.Options)) (*connect.DescribeInstanceOutput, error) {
	if f.describeErr != nil {
		return nil, f.describeErr
	}
	return &connect.DescribeInstanceOutput{Instance: &types.Instance{Id: aws.String(testInstanceID)}}, nil
}

func (f *fakeConnect) ListContactFlows(_ context.Context, _ *connect.ListContactFlowsInput, _ ...func(*connect.Options)) (*connect.ListContactFlowsOutput, error) {
	return &connect.ListContactFlowsOutput{ContactFlowSummaryList: []types.ContactFlowSummary{
		{Id: aws.String("00000000-0000-0000-0000-000000000001"), Name: aws.String("Default agent hold")},
		{Id: aws.String("00000000-0000-0000-0000-000000000002"), Name: aws.String("example-flow")},
	}}, nil
}

func (f *fakeConnect) UpdateContactFlowName(_ context.Context, in *connect.UpdateContactFlowNameInput, _ ...func(*connect.Options)) (*connect.UpdateContactFlowNameOutput, error) {
	if f.renameErr != nil {
		return nil, f.renameErr
	}
	f.renamed = append(f.renamed, aws.ToString(in.Name))
	return &connect.UpdateContactFlowNameOutput{}, nil
}

// TestRenameFlows checks rename-flows returns its failures, so main exits non-zero: a failed rename used to exit 0
// (https://github.com/sethkor/connect-backup/issues/60)
func TestRenameFlows(t *testing.T) {
	id := aws.String(testInstanceID)

	fake := &fakeConnect{}
	if err := renameFlows(context.Background(), fake, id, "~", false); err != nil {
		t.Fatalf("renameFlows() = %v", err)
	}
	if len(fake.renamed) != 1 || fake.renamed[0] != "~Default agent hold" {
		t.Errorf("renamed %q, want only the demo flow", fake.renamed)
	}

	if err := renameFlows(context.Background(), &fakeConnect{renameErr: errBoom}, id, "~", true); !errors.Is(err, errBoom) {
		t.Errorf("a failed rename: renameFlows() = %v, want it to wrap %v", err, errBoom)
	}
	if err := renameFlows(context.Background(), &fakeConnect{describeErr: errBoom}, id, "~", true); !errors.Is(err, errBoom) {
		t.Errorf("an unknown instance: renameFlows() = %v, want it to wrap %v", err, errBoom)
	}
}

// TestRestoreTypeEnum checks restore --type takes exactly the types Restore handles, and refuses the user hierarchy
// types it can't restore yet (https://github.com/sethkor/connect-backup/issues/106)
func TestRestoreTypeEnum(t *testing.T) {
	for _, name := range connect_backup.RestoreTypeNames() {
		if cmd, err := app.Parse([]string{"restore", "--type", name, "backup.json"}); err != nil || cmd != "restore" {
			t.Errorf("restore --type %s: Parse() = %q, %v, want restore", name, cmd, err)
		}
	}
	for _, name := range []string{"flow", string(connect_backup.UserHierarchyGroups), string(connect_backup.UserHierarchyStructure)} {
		if _, err := app.Parse([]string{"restore", "--type", name, "backup.json"}); err == nil {
			t.Errorf("restore --type %s: Parse() gave no error", name)
		}
	}
}

// TestCheckBackupFlags checks --bucket-owner-full-control is refused unless the backup goes to S3
// (https://github.com/sethkor/connect-backup/issues/105)
func TestCheckBackupFlags(t *testing.T) {
	dest := &url.URL{Scheme: "s3", Host: "example-bucket"}
	tests := []struct {
		name    string
		file    string
		s3      *url.URL
		owner   bool
		wantErr bool
	}{
		{"stdout", "", nil, false, false},
		{"s3", "", dest, false, false},
		{"s3 with the ACL", "", dest, true, false},
		{"stdout with the ACL", "", nil, true, true},
		{"file with the ACL", "backup", nil, true, true},
		{"file and s3 with the ACL", "backup", dest, true, true},
	}
	for _, tt := range tests {
		if err := checkBackupFlags(tt.file, tt.s3, tt.owner); (err != nil) != tt.wantErr {
			t.Errorf("%s: checkBackupFlags() = %v, want error %v", tt.name, err, tt.wantErr)
		}
	}
}
