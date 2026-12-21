package connect_backup

import (
	"context"
	"errors"
	"log"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// queueBackup is one queue's backup file: the queue as DescribeQueue returns it, and the quick connects its agents
// can transfer to, every page of ListQueueQuickConnects. QuickConnects is always written, "[]" when the queue has
// none, so a restore can tell a queue with no quick connects from a file that left them out. Each is named by ID,
// name and type, as in the quick-connects/ folder, so a restore into another instance can match it by name.
type queueBackup struct {
	Queue         *types.Queue
	QuickConnects []types.QuickConnectSummary
}

// backupQueues writes each standard queue, with its quick connects, to one file named for the queue. A queue whose
// describe or quick connect list fails isn't written: without its quick connects it would restore as a queue with
// none.
func (cb ConnectBackup) backupQueues(ctx context.Context) error {
	log.Println("Backing up Queue")
	var errs []error

	err := eachPage(ctx, connect.NewListQueuesPaginator(cb.Svc, &connect.ListQueuesInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(output *connect.ListQueuesOutput) {

		for _, v := range output.QueueSummaryList {
			if v.QueueType != types.QueueTypeAgent {
				name := aws.ToString(v.Name)
				queue, err := cb.queue(ctx, v.Id)
				if err != nil {
					errs = append(errs, cb.describeFailed(Queues, err, "queue %q", name))
					continue
				}

				errs = append(errs, cb.done(Queues, wrapf(cb.TheWriter.write(*queue), "write queue %q", name)))
			}
		}
	})
	if err != nil {
		errs = append(errs, cb.done(Queues, wrapf(err, "list queues")))
	}
	return errors.Join(errs...)
}

// queue describes the queue id and lists its quick connects
func (cb ConnectBackup) queue(ctx context.Context, id *string) (*queueBackup, error) {
	in := cb.ConnectInstance.Id
	described, err := cb.Svc.DescribeQueue(ctx, &connect.DescribeQueueInput{InstanceId: in, QueueId: id})
	if err != nil {
		return nil, wrapf(err, "describe")
	}
	if described.Queue == nil || described.Queue.Name == nil {
		return nil, errors.New("describe: no queue name in the answer")
	}
	b := &queueBackup{Queue: described.Queue, QuickConnects: []types.QuickConnectSummary{}}
	err = eachPage(ctx, connect.NewListQueueQuickConnectsPaginator(cb.Svc,
		&connect.ListQueueQuickConnectsInput{InstanceId: in, QueueId: id},
	), func(o *connect.ListQueueQuickConnectsOutput) {
		b.QuickConnects = append(b.QuickConnects, o.QuickConnectSummaryList...)
	})
	if err != nil {
		return nil, wrapf(err, "list quick connects")
	}
	return b, nil
}
