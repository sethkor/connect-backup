package connect_backup

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

func (f *fakeConnect) ListQueues(_ context.Context, _ *connect.ListQueuesInput, _ ...func(*connect.Options)) (*connect.ListQueuesOutput, error) {
	if err := f.errs["ListQueues"]; err != nil {
		return nil, err
	}
	return &connect.ListQueuesOutput{QueueSummaryList: []types.QueueSummary{
		{Id: aws.String(testQueueID), Name: aws.String("example-queue"), QueueType: types.QueueTypeStandard},
		// Agent queues are skipped: DescribeQueue below would return the standard queue for it
		{Id: aws.String(testAgentQueueID), Name: aws.String("agent-queue"), QueueType: types.QueueTypeAgent},
	}}, nil
}

func (f *fakeConnect) DescribeQueue(_ context.Context, _ *connect.DescribeQueueInput, _ ...func(*connect.Options)) (*connect.DescribeQueueOutput, error) {
	if err := f.errs["DescribeQueue"]; err != nil {
		return nil, err
	}
	if f.noQueue {
		return &connect.DescribeQueueOutput{}, nil
	}
	return &connect.DescribeQueueOutput{Queue: &types.Queue{
		Name:    aws.String("example-queue"),
		QueueId: aws.String(testQueueID),
		Status:  types.QueueStatusEnabled,
	}}, nil
}

// testQueueQuickConnectPages are the queue's quick connects, the user and queue ones, in two pages, so the backup must
// follow NextToken to get them all
func testQueueQuickConnectPages() [][]types.QuickConnectSummary {
	all := testQuickConnects()
	return [][]types.QuickConnectSummary{{quickConnectSummary(all[0])}, {quickConnectSummary(all[1])}}
}

func (f *fakeConnect) ListQueueQuickConnects(_ context.Context, in *connect.ListQueueQuickConnectsInput, _ ...func(*connect.Options)) (*connect.ListQueueQuickConnectsOutput, error) {
	if err := f.errs["ListQueueQuickConnects"]; err != nil {
		return nil, err
	}
	page, next, err := pageOf(testQueueQuickConnectPages(), in.NextToken)
	if err != nil {
		return nil, err
	}
	return &connect.ListQueueQuickConnectsOutput{QuickConnectSummaryList: page, NextToken: next}, nil
}
