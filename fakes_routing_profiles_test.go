package connect_backup

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

func (f *fakeConnect) ListRoutingProfiles(_ context.Context, _ *connect.ListRoutingProfilesInput, _ ...func(*connect.Options)) (*connect.ListRoutingProfilesOutput, error) {
	if err := f.errs["ListRoutingProfiles"]; err != nil {
		return nil, err
	}
	return &connect.ListRoutingProfilesOutput{RoutingProfileSummaryList: []types.RoutingProfileSummary{{
		Id:   aws.String(testProfileID),
		Name: aws.String("example-routing-profile"),
	}}}, nil
}

func (f *fakeConnect) DescribeRoutingProfile(_ context.Context, _ *connect.DescribeRoutingProfileInput, _ ...func(*connect.Options)) (*connect.DescribeRoutingProfileOutput, error) {
	if err := f.errs["DescribeRoutingProfile"]; err != nil {
		return nil, err
	}
	if f.routingProfile != nil {
		return &connect.DescribeRoutingProfileOutput{RoutingProfile: f.routingProfile}, nil
	}
	return &connect.DescribeRoutingProfileOutput{RoutingProfile: &types.RoutingProfile{
		AgentAvailabilityTimer:             types.AgentAvailabilityTimerTimeSinceLastInbound,
		AssociatedManualAssignmentQueueIds: []string{testQueueID},
		DefaultOutboundQueueId:             aws.String(testQueueID),
		Name:                               aws.String("example-routing-profile"),
		RoutingProfileId:                   aws.String(testProfileID),
	}}, nil
}

func (f *fakeConnect) ListRoutingProfileQueues(_ context.Context, in *connect.ListRoutingProfileQueuesInput, _ ...func(*connect.Options)) (*connect.ListRoutingProfileQueuesOutput, error) {
	if err := f.errs["ListRoutingProfileQueues"]; err != nil {
		return nil, err
	}
	pages := f.profileQueuePages
	if pages == nil {
		pages = [][]types.RoutingProfileQueueConfigSummary{{{
			Channel:   types.ChannelVoice,
			Delay:     0,
			Priority:  aws.Int32(1),
			QueueId:   aws.String(testQueueID),
			QueueName: aws.String("example-queue"),
		}}}
	}
	page, next, err := pageOf(pages, in.NextToken)
	if err != nil {
		return nil, err
	}
	return &connect.ListRoutingProfileQueuesOutput{RoutingProfileQueueConfigSummaryList: page, NextToken: next}, nil
}

// ListRoutingProfileManualAssignmentQueues lists the profile's one manual assignment queue, the example queue for chat
func (f *fakeConnect) ListRoutingProfileManualAssignmentQueues(_ context.Context, _ *connect.ListRoutingProfileManualAssignmentQueuesInput, _ ...func(*connect.Options)) (*connect.ListRoutingProfileManualAssignmentQueuesOutput, error) {
	if err := f.errs["ListRoutingProfileManualAssignmentQueues"]; err != nil {
		return nil, err
	}
	return &connect.ListRoutingProfileManualAssignmentQueuesOutput{
		RoutingProfileManualAssignmentQueueConfigSummaryList: []types.RoutingProfileManualAssignmentQueueConfigSummary{{
			Channel:   types.ChannelChat,
			QueueArn:  aws.String(testInstanceArn + "/queue/" + testQueueID),
			QueueId:   aws.String(testQueueID),
			QueueName: aws.String("example-queue"),
		}},
	}, nil
}

func (f *fakeConnect) CreateRoutingProfile(_ context.Context, in *connect.CreateRoutingProfileInput, _ ...func(*connect.Options)) (*connect.CreateRoutingProfileOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.CreateRoutingProfileOutput{RoutingProfileId: aws.String(testNewProfileID)}, nil
}

func (f *fakeConnect) UpdateRoutingProfileName(_ context.Context, in *connect.UpdateRoutingProfileNameInput, _ ...func(*connect.Options)) (*connect.UpdateRoutingProfileNameOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.UpdateRoutingProfileNameOutput{}, nil
}

func (f *fakeConnect) UpdateRoutingProfileConcurrency(_ context.Context, in *connect.UpdateRoutingProfileConcurrencyInput, _ ...func(*connect.Options)) (*connect.UpdateRoutingProfileConcurrencyOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.UpdateRoutingProfileConcurrencyOutput{}, nil
}

func (f *fakeConnect) UpdateRoutingProfileDefaultOutboundQueue(_ context.Context, in *connect.UpdateRoutingProfileDefaultOutboundQueueInput, _ ...func(*connect.Options)) (*connect.UpdateRoutingProfileDefaultOutboundQueueOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.UpdateRoutingProfileDefaultOutboundQueueOutput{}, nil
}

func (f *fakeConnect) AssociateRoutingProfileQueues(_ context.Context, in *connect.AssociateRoutingProfileQueuesInput, _ ...func(*connect.Options)) (*connect.AssociateRoutingProfileQueuesOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.AssociateRoutingProfileQueuesOutput{}, f.errs["AssociateRoutingProfileQueues"]
}

func (f *fakeConnect) UpdateRoutingProfileQueues(_ context.Context, in *connect.UpdateRoutingProfileQueuesInput, _ ...func(*connect.Options)) (*connect.UpdateRoutingProfileQueuesOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.UpdateRoutingProfileQueuesOutput{}, nil
}

func (f *fakeConnect) UpdateRoutingProfileAgentAvailabilityTimer(_ context.Context, in *connect.UpdateRoutingProfileAgentAvailabilityTimerInput, _ ...func(*connect.Options)) (*connect.UpdateRoutingProfileAgentAvailabilityTimerOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.UpdateRoutingProfileAgentAvailabilityTimerOutput{}, f.errs["UpdateRoutingProfileAgentAvailabilityTimer"]
}
