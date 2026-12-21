package connect_backup

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// testAgentStatuses are the fake instance's agent statuses, as DescribeAgentStatus answers for them: the two every
// instance has, Available and Offline, and a custom one
func testAgentStatuses() []types.AgentStatus {
	status := func(id, name string, order int32, state types.AgentStatusState, kind types.AgentStatusType) types.AgentStatus {
		return types.AgentStatus{
			AgentStatusARN: aws.String(testInstanceArn + "/agent-state/" + id),
			AgentStatusId:  aws.String(id),
			DisplayOrder:   aws.Int32(order),
			Name:           aws.String(name),
			State:          state,
			Type:           kind,
		}
	}
	custom := status(testCustomStatusID, "example-agent-status", 3, types.AgentStatusStateEnabled,
		types.AgentStatusTypeCustom)
	custom.Description = aws.String("example agent status description")
	custom.Tags = map[string]string{"team": "example"}
	return []types.AgentStatus{
		status(testAvailableStatusID, "Available", 1, types.AgentStatusStateEnabled, types.AgentStatusTypeRoutable),
		status(testOfflineStatusID, "Offline", 2, types.AgentStatusStateEnabled, types.AgentStatusTypeOffline),
		custom,
	}
}

// testAgentStatusPages are the agent statuses as ListAgentStatuses lists them, in two pages, so the backup must
// follow NextToken to get them all
func testAgentStatusPages() [][]types.AgentStatusSummary {
	var list []types.AgentStatusSummary
	for _, s := range testAgentStatuses() {
		list = append(list, types.AgentStatusSummary{Arn: s.AgentStatusARN, Id: s.AgentStatusId, Name: s.Name, Type: s.Type})
	}
	return [][]types.AgentStatusSummary{list[:2], list[2:]}
}

func (f *fakeConnect) ListAgentStatuses(_ context.Context, in *connect.ListAgentStatusesInput, _ ...func(*connect.Options)) (*connect.ListAgentStatusesOutput, error) {
	if err := f.errs["ListAgentStatuses"]; err != nil {
		return nil, err
	}
	page, next, err := pageOf(testAgentStatusPages(), in.NextToken)
	if err != nil {
		return nil, err
	}
	return &connect.ListAgentStatusesOutput{AgentStatusSummaryList: page, NextToken: next}, nil
}

// DescribeAgentStatus describes the listed agent status with the ID asked for
func (f *fakeConnect) DescribeAgentStatus(_ context.Context, in *connect.DescribeAgentStatusInput, _ ...func(*connect.Options)) (*connect.DescribeAgentStatusOutput, error) {
	if err := f.errs["DescribeAgentStatus"]; err != nil {
		return nil, err
	}
	if f.noAgentStatus {
		return &connect.DescribeAgentStatusOutput{}, nil
	}
	for _, s := range testAgentStatuses() {
		if aws.ToString(s.AgentStatusId) == aws.ToString(in.AgentStatusId) {
			if f.noAgentStatusName {
				s.Name = nil
			}
			return &connect.DescribeAgentStatusOutput{AgentStatus: &s}, nil
		}
	}
	return nil, &types.ResourceNotFoundException{Message: aws.String("fake: no such agent status")}
}

// testNewStatusID is the ID CreateAgentStatus gives the status it makes
const testNewStatusID = "00000000-0000-0000-0000-000000000018"

func (f *fakeConnect) CreateAgentStatus(_ context.Context, in *connect.CreateAgentStatusInput, _ ...func(*connect.Options)) (*connect.CreateAgentStatusOutput, error) {
	f.calls = append(f.calls, in)
	if err := f.errs["CreateAgentStatus"]; err != nil {
		return nil, err
	}
	return &connect.CreateAgentStatusOutput{AgentStatusId: aws.String(testNewStatusID)}, nil
}

func (f *fakeConnect) UpdateAgentStatus(_ context.Context, in *connect.UpdateAgentStatusInput, _ ...func(*connect.Options)) (*connect.UpdateAgentStatusOutput, error) {
	f.calls = append(f.calls, in)
	if err := f.errs["UpdateAgentStatus"]; err != nil {
		return nil, err
	}
	return &connect.UpdateAgentStatusOutput{}, nil
}
