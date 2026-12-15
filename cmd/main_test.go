package main

import (
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go/aws"
	"github.com/aws/aws-sdk-go/service/connect"
	"github.com/aws/aws-sdk-go/service/connect/connectiface"
)

const testInstanceID = "00000000-0000-0000-0000-000000000000"

var errBoom = errors.New("boom: the Connect call failed")

// fakeConnect answers rename-flows's calls; describeErr and renameErr make them fail. A call it doesn't implement
// panics through the nil embedded interface.
type fakeConnect struct {
	connectiface.ConnectAPI
	describeErr, renameErr error
	renamed                []string
}

func (f *fakeConnect) DescribeInstance(_ *connect.DescribeInstanceInput) (*connect.DescribeInstanceOutput, error) {
	if f.describeErr != nil {
		return nil, f.describeErr
	}
	return &connect.DescribeInstanceOutput{Instance: &connect.Instance{Id: aws.String(testInstanceID)}}, nil
}

func (f *fakeConnect) ListContactFlowsPages(_ *connect.ListContactFlowsInput, fn func(*connect.ListContactFlowsOutput, bool) bool) error {
	fn(&connect.ListContactFlowsOutput{ContactFlowSummaryList: []*connect.ContactFlowSummary{
		{Id: aws.String("00000000-0000-0000-0000-000000000001"), Name: aws.String("Default agent hold")},
		{Id: aws.String("00000000-0000-0000-0000-000000000002"), Name: aws.String("example-flow")},
	}}, true)
	return nil
}

func (f *fakeConnect) UpdateContactFlowName(in *connect.UpdateContactFlowNameInput) (*connect.UpdateContactFlowNameOutput, error) {
	if f.renameErr != nil {
		return nil, f.renameErr
	}
	f.renamed = append(f.renamed, aws.StringValue(in.Name))
	return &connect.UpdateContactFlowNameOutput{}, nil
}

// TestRenameFlows checks rename-flows returns its failures, so main exits non-zero: a failed rename used to exit 0
// (https://github.com/sethkor/connect-backup/issues/60)
func TestRenameFlows(t *testing.T) {
	id := aws.String(testInstanceID)

	fake := &fakeConnect{}
	if err := renameFlows(fake, id, "~", false); err != nil {
		t.Fatalf("renameFlows() = %v", err)
	}
	if len(fake.renamed) != 1 || fake.renamed[0] != "~Default agent hold" {
		t.Errorf("renamed %q, want only the demo flow", fake.renamed)
	}

	if err := renameFlows(&fakeConnect{renameErr: errBoom}, id, "~", true); !errors.Is(err, errBoom) {
		t.Errorf("a failed rename: renameFlows() = %v, want it to wrap %v", err, errBoom)
	}
	if err := renameFlows(&fakeConnect{describeErr: errBoom}, id, "~", true); !errors.Is(err, errBoom) {
		t.Errorf("an unknown instance: renameFlows() = %v, want it to wrap %v", err, errBoom)
	}
}
