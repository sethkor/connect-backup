package connect_backup

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// Fixture IDs for the hours restore tests
const (
	testNewHoursID      = "00000000-0000-0000-0000-000000000109"
	testParentHoursID   = "00000000-0000-0000-0000-00000000010a"
	testExtraOverrideID = "00000000-0000-0000-0000-00000000010b"
	testOtherChildID    = "00000000-0000-0000-0000-00000000010c"
	testChildHours2ID   = "00000000-0000-0000-0000-00000000010d"
)

// fakeHours is what a fakeConnect's hours calls answer with in place of the defaults: each field that's nil keeps its
// default. An empty overrides or children answers with none.
type fakeHours struct {
	hours     *types.HoursOfOperation
	overrides [][]types.HoursOfOperationOverride
	children  [][]types.HoursOfOperationsIdentifier
}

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
	if f.hoursFake != nil && f.hoursFake.hours != nil {
		h := *f.hoursFake.hours
		return &connect.DescribeHoursOfOperationOutput{HoursOfOperation: &h}, nil
	}
	return &connect.DescribeHoursOfOperationOutput{HoursOfOperation: &types.HoursOfOperation{
		HoursOfOperationArn: aws.String(testInstanceArn + "/operating-hours/" + testHoursID),
		HoursOfOperationId:  aws.String(testHoursID),
		Name:                aws.String("example-hours"),
		TimeZone:            aws.String("UTC"),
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
	pages := testHoursOverridePages()
	if f.hoursFake != nil && f.hoursFake.overrides != nil {
		if pages = f.hoursFake.overrides; len(pages) == 0 {
			return &connect.ListHoursOfOperationOverridesOutput{}, nil
		}
	}
	page, next, err := pageOf(pages, in.NextToken)
	if err != nil {
		return nil, err
	}
	return &connect.ListHoursOfOperationOverridesOutput{HoursOfOperationOverrideList: page, NextToken: next}, nil
}

// testChildHoursPages are the hours of operation that inherit from the hours, in two pages, as the overrides are
func testChildHoursPages() [][]types.HoursOfOperationsIdentifier {
	return [][]types.HoursOfOperationsIdentifier{
		{{Id: aws.String(testChildHoursID), Name: aws.String("example-child-hours")}},
		{{Id: aws.String(testChildHours2ID), Name: aws.String("example-other-child-hours")}},
	}
}

func (f *fakeConnect) ListChildHoursOfOperations(_ context.Context, in *connect.ListChildHoursOfOperationsInput, _ ...func(*connect.Options)) (*connect.ListChildHoursOfOperationsOutput, error) {
	if err := f.errs["ListChildHoursOfOperations"]; err != nil {
		return nil, err
	}
	pages := testChildHoursPages()
	if f.hoursFake != nil && f.hoursFake.children != nil {
		if pages = f.hoursFake.children; len(pages) == 0 {
			return &connect.ListChildHoursOfOperationsOutput{}, nil
		}
	}
	page, next, err := pageOf(pages, in.NextToken)
	if err != nil {
		return nil, err
	}
	return &connect.ListChildHoursOfOperationsOutput{ChildHoursOfOperationsSummaryList: page, NextToken: next}, nil
}

// The hours restore calls record their inputs in calls and fail with errs, under the method's name

func (f *fakeConnect) CreateHoursOfOperation(_ context.Context, in *connect.CreateHoursOfOperationInput, _ ...func(*connect.Options)) (*connect.CreateHoursOfOperationOutput, error) {
	f.calls = append(f.calls, in)
	if err := f.errs["CreateHoursOfOperation"]; err != nil {
		return nil, err
	}
	return &connect.CreateHoursOfOperationOutput{HoursOfOperationId: aws.String(testNewHoursID)}, nil
}

func (f *fakeConnect) UpdateHoursOfOperation(_ context.Context, in *connect.UpdateHoursOfOperationInput, _ ...func(*connect.Options)) (*connect.UpdateHoursOfOperationOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.UpdateHoursOfOperationOutput{}, f.errs["UpdateHoursOfOperation"]
}

func (f *fakeConnect) CreateHoursOfOperationOverride(_ context.Context, in *connect.CreateHoursOfOperationOverrideInput, _ ...func(*connect.Options)) (*connect.CreateHoursOfOperationOverrideOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.CreateHoursOfOperationOverrideOutput{}, f.errs["CreateHoursOfOperationOverride"]
}

func (f *fakeConnect) UpdateHoursOfOperationOverride(_ context.Context, in *connect.UpdateHoursOfOperationOverrideInput, _ ...func(*connect.Options)) (*connect.UpdateHoursOfOperationOverrideOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.UpdateHoursOfOperationOverrideOutput{}, f.errs["UpdateHoursOfOperationOverride"]
}

func (f *fakeConnect) DeleteHoursOfOperationOverride(_ context.Context, in *connect.DeleteHoursOfOperationOverrideInput, _ ...func(*connect.Options)) (*connect.DeleteHoursOfOperationOverrideOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.DeleteHoursOfOperationOverrideOutput{}, f.errs["DeleteHoursOfOperationOverride"]
}

func (f *fakeConnect) AssociateHoursOfOperations(_ context.Context, in *connect.AssociateHoursOfOperationsInput, _ ...func(*connect.Options)) (*connect.AssociateHoursOfOperationsOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.AssociateHoursOfOperationsOutput{}, f.errs["AssociateHoursOfOperations"]
}

func (f *fakeConnect) DisassociateHoursOfOperations(_ context.Context, in *connect.DisassociateHoursOfOperationsInput, _ ...func(*connect.Options)) (*connect.DisassociateHoursOfOperationsOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.DisassociateHoursOfOperationsOutput{}, f.errs["DisassociateHoursOfOperations"]
}
