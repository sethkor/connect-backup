package connect_backup

import (
	"context"
	"errors"
	"log"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// hoursBackup is one hours of operation's backup file: the hours as DescribeHoursOfOperation returns them (the hours
// they inherit from, if any, are in HoursOfOperation.ParentHoursOfOperations), their overrides (holidays and other
// one-off or recurring changes), every page of ListHoursOfOperationOverrides, and the hours that inherit from them,
// every page of ListChildHoursOfOperations. Overrides and ChildHours are always written, "[]" when there are none, so
// a restore can tell hours with none from a file that left them out. Each child is named by ID and name, so a restore
// into another instance can match it by name.
type hoursBackup struct {
	HoursOfOperation *types.HoursOfOperation
	Overrides        []types.HoursOfOperationOverride
	ChildHours       []types.HoursOfOperationsIdentifier
}

// backupHours writes each hours of operation, with its overrides and child hours, to one file named for the hours.
// Hours whose describe or either list fails aren't written: without their overrides they would restore as hours with
// none.
func (cb ConnectBackup) backupHours(ctx context.Context) error {
	log.Println("Backing up Hours")
	var errs []error

	err := eachPage(ctx, connect.NewListHoursOfOperationsPaginator(cb.Svc, &connect.ListHoursOfOperationsInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(output *connect.ListHoursOfOperationsOutput) {

		for _, v := range output.HoursOfOperationSummaryList {
			name := aws.ToString(v.Name)
			hours, err := cb.hours(ctx, v.Id)
			if err != nil {
				errs = append(errs, cb.describeFailed(HoursOfOperation, err, "hours of operation %q", name))
				continue
			}

			errs = append(errs, cb.done(HoursOfOperation,
				wrapf(cb.TheWriter.write(*hours), "write hours of operation %q", name)))
		}
	})
	if err != nil {
		errs = append(errs, cb.done(HoursOfOperation, wrapf(err, "list hours of operation")))
	}
	return errors.Join(errs...)
}

// hours describes the hours of operation id and lists their overrides and child hours
func (cb ConnectBackup) hours(ctx context.Context, id *string) (*hoursBackup, error) {
	in := cb.ConnectInstance.Id
	described, err := cb.Svc.DescribeHoursOfOperation(ctx, &connect.DescribeHoursOfOperationInput{
		InstanceId: in, HoursOfOperationId: id,
	})
	if err != nil {
		return nil, wrapf(err, "describe")
	}
	if described.HoursOfOperation == nil || described.HoursOfOperation.Name == nil {
		return nil, errors.New("describe: no hours of operation name in the answer")
	}
	b := &hoursBackup{
		HoursOfOperation: described.HoursOfOperation,
		Overrides:        []types.HoursOfOperationOverride{},
		ChildHours:       []types.HoursOfOperationsIdentifier{},
	}
	err = eachPage(ctx, connect.NewListHoursOfOperationOverridesPaginator(cb.Svc,
		&connect.ListHoursOfOperationOverridesInput{InstanceId: in, HoursOfOperationId: id},
	), func(o *connect.ListHoursOfOperationOverridesOutput) {
		b.Overrides = append(b.Overrides, o.HoursOfOperationOverrideList...)
	})
	if err != nil {
		return nil, wrapf(err, "list overrides")
	}
	err = eachPage(ctx, connect.NewListChildHoursOfOperationsPaginator(cb.Svc,
		&connect.ListChildHoursOfOperationsInput{InstanceId: in, HoursOfOperationId: id},
	), func(o *connect.ListChildHoursOfOperationsOutput) {
		b.ChildHours = append(b.ChildHours, o.ChildHoursOfOperationsSummaryList...)
	})
	if err != nil {
		return nil, wrapf(err, "list child hours")
	}
	return b, nil
}
