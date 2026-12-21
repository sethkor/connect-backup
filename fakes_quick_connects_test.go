package connect_backup

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

func (f *fakeConnect) ListQuickConnects(_ context.Context, _ *connect.ListQuickConnectsInput, _ ...func(*connect.Options)) (*connect.ListQuickConnectsOutput, error) {
	if err := f.errs["ListQuickConnects"]; err != nil {
		return nil, err
	}
	return &connect.ListQuickConnectsOutput{QuickConnectSummaryList: []types.QuickConnectSummary{{
		Id:               aws.String(testQuickID),
		Name:             aws.String("example-quick-connect"),
		QuickConnectType: types.QuickConnectTypeUser,
	}}}, nil
}
