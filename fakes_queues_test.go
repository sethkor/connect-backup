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
	if f.queue != nil {
		return &connect.DescribeQueueOutput{Queue: f.queue}, nil
	}
	return &connect.DescribeQueueOutput{Queue: &types.Queue{
		HoursOfOperationId: aws.String(testHoursID),
		Name:               aws.String("example-queue"),
		OutboundCallerConfig: &types.OutboundCallerConfig{
			OutboundCallerIdNumberId: aws.String(testPhoneID),
			OutboundFlowId:           aws.String(testFlowID),
		},
		QueueArn: aws.String(testInstanceArn + "/queue/" + testQueueID),
		QueueId:  aws.String(testQueueID),
		Status:   types.QueueStatusEnabled,
		Tags:     testTags(),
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
	pages := testQueueQuickConnectPages()
	if f.queueQuickConnectPages != nil {
		pages = f.queueQuickConnectPages
	}
	page, next, err := pageOf(pages, in.NextToken)
	if err != nil {
		return nil, err
	}
	return &connect.ListQueueQuickConnectsOutput{QuickConnectSummaryList: page, NextToken: next}, nil
}

// testNewQueueID is the queue CreateQueue makes
const testNewQueueID = "00000000-0000-0000-0000-000000000030"

// The queue restore calls record their inputs in calls and fail with errs's error for their name

func (f *fakeConnect) CreateQueue(_ context.Context, in *connect.CreateQueueInput, _ ...func(*connect.Options)) (*connect.CreateQueueOutput, error) {
	f.calls = append(f.calls, in)
	if err := f.errs["CreateQueue"]; err != nil {
		return nil, err
	}
	return &connect.CreateQueueOutput{QueueId: aws.String(testNewQueueID)}, nil
}

func (f *fakeConnect) UpdateQueueName(_ context.Context, in *connect.UpdateQueueNameInput, _ ...func(*connect.Options)) (*connect.UpdateQueueNameOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.UpdateQueueNameOutput{}, f.errs["UpdateQueueName"]
}

func (f *fakeConnect) UpdateQueueHoursOfOperation(_ context.Context, in *connect.UpdateQueueHoursOfOperationInput, _ ...func(*connect.Options)) (*connect.UpdateQueueHoursOfOperationOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.UpdateQueueHoursOfOperationOutput{}, f.errs["UpdateQueueHoursOfOperation"]
}

func (f *fakeConnect) UpdateQueueMaxContacts(_ context.Context, in *connect.UpdateQueueMaxContactsInput, _ ...func(*connect.Options)) (*connect.UpdateQueueMaxContactsOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.UpdateQueueMaxContactsOutput{}, f.errs["UpdateQueueMaxContacts"]
}

func (f *fakeConnect) UpdateQueueOutboundCallerConfig(_ context.Context, in *connect.UpdateQueueOutboundCallerConfigInput, _ ...func(*connect.Options)) (*connect.UpdateQueueOutboundCallerConfigOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.UpdateQueueOutboundCallerConfigOutput{}, f.errs["UpdateQueueOutboundCallerConfig"]
}

func (f *fakeConnect) UpdateQueueStatus(_ context.Context, in *connect.UpdateQueueStatusInput, _ ...func(*connect.Options)) (*connect.UpdateQueueStatusOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.UpdateQueueStatusOutput{}, f.errs["UpdateQueueStatus"]
}

func (f *fakeConnect) AssociateQueueQuickConnects(_ context.Context, in *connect.AssociateQueueQuickConnectsInput, _ ...func(*connect.Options)) (*connect.AssociateQueueQuickConnectsOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.AssociateQueueQuickConnectsOutput{}, f.errs["AssociateQueueQuickConnects"]
}

func (f *fakeConnect) DisassociateQueueQuickConnects(_ context.Context, in *connect.DisassociateQueueQuickConnectsInput, _ ...func(*connect.Options)) (*connect.DisassociateQueueQuickConnectsOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.DisassociateQueueQuickConnectsOutput{}, f.errs["DisassociateQueueQuickConnects"]
}
