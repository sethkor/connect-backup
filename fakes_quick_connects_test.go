package connect_backup

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// testPhoneNumber is the phone quick connect's number: all zeros, so it's no one's
const testPhoneNumber = "+10000000000"

// testQuickConnects are the fake instance's quick connects, one of each type the tests cover, as DescribeQuickConnect
// answers for them
func testQuickConnects() []types.QuickConnect {
	quick := func(id, name string, config types.QuickConnectConfig) types.QuickConnect {
		return types.QuickConnect{
			Description:        aws.String("example quick connect description"),
			Name:               aws.String(name),
			QuickConnectARN:    aws.String(testInstanceArn + "/transfer-destination/" + id),
			QuickConnectConfig: &config,
			QuickConnectId:     aws.String(id),
		}
	}
	return []types.QuickConnect{
		quick(testQuickID, "example-quick-connect", types.QuickConnectConfig{
			QuickConnectType: types.QuickConnectTypeUser,
			UserConfig:       &types.UserQuickConnectConfig{ContactFlowId: aws.String(testFlowID), UserId: aws.String(testUserID)},
		}),
		quick(testQueueQuickID, "example-queue-quick-connect", types.QuickConnectConfig{
			QuickConnectType: types.QuickConnectTypeQueue,
			QueueConfig:      &types.QueueQuickConnectConfig{ContactFlowId: aws.String(testFlowID), QueueId: aws.String(testQueueID)},
		}),
		quick(testPhoneQuickID, "example-phone-quick-connect", types.QuickConnectConfig{
			QuickConnectType: types.QuickConnectTypePhoneNumber,
			PhoneConfig:      &types.PhoneNumberQuickConnectConfig{PhoneNumber: aws.String(testPhoneNumber)},
		}),
	}
}

// quickConnectSummary is q as ListQuickConnects and ListQueueQuickConnects list it
func quickConnectSummary(q types.QuickConnect) types.QuickConnectSummary {
	return types.QuickConnectSummary{
		Arn:              q.QuickConnectARN,
		Id:               q.QuickConnectId,
		Name:             q.Name,
		QuickConnectType: q.QuickConnectConfig.QuickConnectType,
	}
}

// quickConnectList is the fake's quick connects: quickConnects, or testQuickConnects
func (f *fakeConnect) quickConnectList() []types.QuickConnect {
	if f.quickConnects != nil {
		return f.quickConnects
	}
	return testQuickConnects()
}

func (f *fakeConnect) ListQuickConnects(_ context.Context, _ *connect.ListQuickConnectsInput, _ ...func(*connect.Options)) (*connect.ListQuickConnectsOutput, error) {
	if err := f.errs["ListQuickConnects"]; err != nil {
		return nil, err
	}
	var list []types.QuickConnectSummary
	for _, q := range f.quickConnectList() {
		list = append(list, quickConnectSummary(q))
	}
	return &connect.ListQuickConnectsOutput{QuickConnectSummaryList: list}, nil
}

// DescribeQuickConnect describes the listed quick connect with the ID asked for
func (f *fakeConnect) DescribeQuickConnect(_ context.Context, in *connect.DescribeQuickConnectInput, _ ...func(*connect.Options)) (*connect.DescribeQuickConnectOutput, error) {
	if err := f.errs["DescribeQuickConnect"]; err != nil {
		return nil, err
	}
	if f.noQuickConnect {
		return &connect.DescribeQuickConnectOutput{}, nil
	}
	for _, q := range f.quickConnectList() {
		if aws.ToString(q.QuickConnectId) == aws.ToString(in.QuickConnectId) {
			return &connect.DescribeQuickConnectOutput{QuickConnect: &q}, nil
		}
	}
	return nil, &types.ResourceNotFoundException{Message: aws.String("fake: no such quick connect")}
}

// testNewQuickConnectID is the quick connect CreateQuickConnect makes
const testNewQuickConnectID = "00000000-0000-0000-0000-000000000050"

// The quick connect restore calls record their inputs in calls and fail with errs's error for their name

func (f *fakeConnect) CreateQuickConnect(_ context.Context, in *connect.CreateQuickConnectInput, _ ...func(*connect.Options)) (*connect.CreateQuickConnectOutput, error) {
	f.calls = append(f.calls, in)
	if err := f.errs["CreateQuickConnect"]; err != nil {
		return nil, err
	}
	return &connect.CreateQuickConnectOutput{QuickConnectId: aws.String(testNewQuickConnectID)}, nil
}

func (f *fakeConnect) UpdateQuickConnectName(_ context.Context, in *connect.UpdateQuickConnectNameInput, _ ...func(*connect.Options)) (*connect.UpdateQuickConnectNameOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.UpdateQuickConnectNameOutput{}, f.errs["UpdateQuickConnectName"]
}

func (f *fakeConnect) UpdateQuickConnectConfig(_ context.Context, in *connect.UpdateQuickConnectConfigInput, _ ...func(*connect.Options)) (*connect.UpdateQuickConnectConfigOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.UpdateQuickConnectConfigOutput{}, f.errs["UpdateQuickConnectConfig"]
}
