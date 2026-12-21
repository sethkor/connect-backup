package connect_backup

import (
	"context"
	"errors"
	"log"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

func (cb ConnectBackup) backupQueues(ctx context.Context) error {
	log.Println("Backing up Queue")
	var errs []error

	err := eachPage(ctx, connect.NewListQueuesPaginator(cb.Svc, &connect.ListQueuesInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(output *connect.ListQueuesOutput) {

		for _, v := range output.QueueSummaryList {
			if v.QueueType != types.QueueTypeAgent {
				name := aws.ToString(v.Name)
				result, err := cb.Svc.DescribeQueue(ctx, &connect.DescribeQueueInput{
					InstanceId: cb.ConnectInstance.Id,
					QueueId:    v.Id,
				})

				if err != nil {
					errs = append(errs, cb.describeFailed(Queues, err, "describe queue %q", name))
					continue
				}

				errs = append(errs, cb.done(Queues, wrapf(cb.TheWriter.write(*result.Queue), "write queue %q", name)))
			}
		}
	})
	if err != nil {
		errs = append(errs, cb.done(Queues, wrapf(err, "list queues")))
	}
	return errors.Join(errs...)
}
