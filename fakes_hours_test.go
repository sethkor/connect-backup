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
	if f.noHours {
		return &connect.DescribeHoursOfOperationOutput{}, nil
	}
	return &connect.DescribeHoursOfOperationOutput{HoursOfOperation: &types.HoursOfOperation{
		HoursOfOperationId: aws.String(testHoursID),
		Name:               aws.String("example-hours"),
		TimeZone:           aws.String("UTC"),
	}}, nil
}

// testHoursOverridePages are the hours' overrides, a one-day closure and a one-day change of hours, in two pages, so
// the backup must follow NextToken to get them all
func testHoursOverridePages() [][]types.HoursOfOperationOverride {
	slice := func(h int32) *types.OverrideTimeSlice {
		return &types.OverrideTimeSlice{Hours: aws.Int32(h), Minutes: aws.Int32(0)}
	}
	return [][]types.HoursOfOperationOverride{{{
		HoursOfOperationOverrideId: aws.String(testOverrideID),
		HoursOfOperationId:         aws.String(testHoursID),
		Name:                       aws.String("example-closure"),
		Description:                aws.String("example closure description"),
		EffectiveFrom:              aws.String("2099-12-25"),
		EffectiveTill:              aws.String("2099-12-25"),
		OverrideType:               types.OverrideTypeClosed,
		Config:                     []types.HoursOfOperationOverrideConfig{{Day: types.OverrideDaysFriday, StartTime: slice(0), EndTime: slice(0)}},
	}}, {{
		HoursOfOperationOverrideId: aws.String(testOverride2ID),
		HoursOfOperationId:         aws.String(testHoursID),
		Name:                       aws.String("example-short-day"),
		EffectiveFrom:              aws.String("2099-12-24"),
		EffectiveTill:              aws.String("2099-12-24"),
		OverrideType:               types.OverrideTypeStandard,
		Config:                     []types.HoursOfOperationOverrideConfig{{Day: types.OverrideDaysThursday, StartTime: slice(9), EndTime: slice(12)}},
	}}}
}

func (f *fakeConnect) ListHoursOfOperationOverrides(_ context.Context, in *connect.ListHoursOfOperationOverridesInput, _ ...func(*connect.Options)) (*connect.ListHoursOfOperationOverridesOutput, error) {
	if err := f.errs["ListHoursOfOperationOverrides"]; err != nil {
		return nil, err
	}
	page, next, err := pageOf(testHoursOverridePages(), in.NextToken)
	if err != nil {
		return nil, err
	}
	return &connect.ListHoursOfOperationOverridesOutput{HoursOfOperationOverrideList: page, NextToken: next}, nil
}

// testChildHours are the hours of operation that inherit from the hours
func testChildHours() []types.HoursOfOperationsIdentifier {
	return []types.HoursOfOperationsIdentifier{{Id: aws.String(testChildHoursID), Name: aws.String("example-child-hours")}}
}

func (f *fakeConnect) ListChildHoursOfOperations(_ context.Context, _ *connect.ListChildHoursOfOperationsInput, _ ...func(*connect.Options)) (*connect.ListChildHoursOfOperationsOutput, error) {
	if err := f.errs["ListChildHoursOfOperations"]; err != nil {
		return nil, err
	}
	return &connect.ListChildHoursOfOperationsOutput{ChildHoursOfOperationsSummaryList: testChildHours()}, nil
}
