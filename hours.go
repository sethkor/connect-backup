package connect_backup

import (
	"context"
	"errors"
	"log"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
)

func (cb ConnectBackup) backupHours(ctx context.Context) error {
	log.Println("Backing up Hours")
	var errs []error

	err := eachPage(ctx, connect.NewListHoursOfOperationsPaginator(cb.Svc, &connect.ListHoursOfOperationsInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(output *connect.ListHoursOfOperationsOutput) {

		for _, v := range output.HoursOfOperationSummaryList {
			name := aws.ToString(v.Name)
			result, err := cb.Svc.DescribeHoursOfOperation(ctx, &connect.DescribeHoursOfOperationInput{
				InstanceId:         cb.ConnectInstance.Id,
				HoursOfOperationId: v.Id,
			})
			if err != nil {
				errs = append(errs, cb.describeFailed(HoursOfOperation, err, "describe hours of operation %q", name))
				continue
			}

			errs = append(errs, cb.done(HoursOfOperation,
				wrapf(cb.TheWriter.write(*result.HoursOfOperation), "write hours of operation %q", name)))
		}
	})
	if err != nil {
		errs = append(errs, cb.done(HoursOfOperation, wrapf(err, "list hours of operation")))
	}
	return errors.Join(errs...)
}
