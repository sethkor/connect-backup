package connect_backup

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

func (f *fakeConnect) ListHoursOfOperations(_ context.Context, _ *connect.ListHoursOfOperationsInput, _ ...func(*connect.Options)) (*connect.ListHoursOfOperationsOutput, error) {
	if err := f.errs["ListHoursOfOperations"]; err != nil {
		return nil, err
	}
	return &connect.ListHoursOfOperationsOutput{HoursOfOperationSummaryList: []types.HoursOfOperationSummary{{
		Id: aws.String(testHoursID),
	}}}, nil
}

func (f *fakeConnect) DescribeHoursOfOperation(_ context.Context, _ *connect.DescribeHoursOfOperationInput, _ ...func(*connect.Options)) (*connect.DescribeHoursOfOperationOutput, error) {
	if err := f.errs["DescribeHoursOfOperation"]; err != nil {
		return nil, err
	}
	return &connect.DescribeHoursOfOperationOutput{HoursOfOperation: &types.HoursOfOperation{
		HoursOfOperationId: aws.String(testHoursID),
		Name:               aws.String("example-hours"),
		TimeZone:           aws.String("UTC"),
	}}, nil
}
