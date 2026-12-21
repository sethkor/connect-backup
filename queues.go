package connect_backup

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"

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

// maxQuickConnectIds is the most quick connects AssociateQueueQuickConnects and DisassociateQueueQuickConnects take in
// one call
const maxQuickConnectIds = 50

// restoreQueue restores a queue file ({Queue, QuickConnects}) in place, by the queue's ID, or with --create as a new
// queue of that name. The hours of operation, the outbound flow and the quick connects are named by ID, so they must
// exist in the instance restored into: restoring into another instance is
// https://github.com/sethkor/connect-backup/issues/128. The queue's outbound email config isn't restored; its tags are
// added (tags.go).
func (cr *ConnectRestore) restoreQueue(ctx context.Context) error {
	var b queueBackup
	if err := cr.readJSON(ctx, cr.Source, &b); err != nil {
		return err
	}
	// A queue file from before v0.6.0 is the bare queue, with no Queue or QuickConnects in it. A nil QuickConnects
	// would remove every quick connect from the queue, so it's refused rather than taken as none.
	if b.Queue == nil || b.Queue.QueueId == nil || b.Queue.Name == nil {
		return fmt.Errorf("no Queue with a QueueId and Name in queue source %s (a backup from before v0.6.0?)", cr.Source)
	}
	if b.QuickConnects == nil {
		return fmt.Errorf("no QuickConnects in queue source %s (a backup from before v0.6.0?)", cr.Source)
	}
	q := b.Queue
	want := make([]string, 0, len(b.QuickConnects))
	for _, c := range b.QuickConnects {
		if c.Id == nil {
			return fmt.Errorf("a quick connect with no Id in queue source %s", cr.Source)
		}
		want = append(want, *c.Id)
	}

	svc := cr.connectAPI()
	in := cr.ConnectInstanceId
	// queueID is the queue written to: the backup's in place, or the one CreateQueue makes. current is the quick
	// connects it has now, none for a new queue.
	queueID := q.QueueId
	var current []string

	if cr.NewName != "" {
		// The outbound email config is left out. The quick connects are added below, 50 at a time, as for a queue
		// restored in place.
		out, err := svc.CreateQueue(ctx, &connect.CreateQueueInput{
			Description:          q.Description,
			HoursOfOperationId:   q.HoursOfOperationId,
			InstanceId:           in,
			MaxContacts:          q.MaxContacts,
			Name:                 aws.String(cr.NewName),
			OutboundCallerConfig: q.OutboundCallerConfig,
			Tags:                 restoredTags(q.Tags),
		})
		if err != nil {
			return fmt.Errorf("could not create queue: %w", err)
		}
		queueID = out.QueueId
		// A new queue is enabled
		if q.Status == types.QueueStatusDisabled {
			if _, err := svc.UpdateQueueStatus(ctx, &connect.UpdateQueueStatusInput{
				InstanceId: in, QueueId: queueID, Status: q.Status,
			}); err != nil {
				return fmt.Errorf("could not update queue status: %w", err)
			}
		}
	} else {
		if _, err := svc.UpdateQueueName(ctx, &connect.UpdateQueueNameInput{
			InstanceId: in, QueueId: queueID, Name: q.Name, Description: q.Description,
		}); err != nil {
			return fmt.Errorf("could not update queue name: %w", err)
		}
		if _, err := svc.UpdateQueueHoursOfOperation(ctx, &connect.UpdateQueueHoursOfOperationInput{
			InstanceId: in, QueueId: queueID, HoursOfOperationId: q.HoursOfOperationId,
		}); err != nil {
			return fmt.Errorf("could not update queue hours of operation: %w", err)
		}
		// No MaxContacts is no limit
		if _, err := svc.UpdateQueueMaxContacts(ctx, &connect.UpdateQueueMaxContactsInput{
			InstanceId: in, QueueId: queueID, MaxContacts: q.MaxContacts,
		}); err != nil {
			return fmt.Errorf("could not update queue max contacts: %w", err)
		}
		// A queue backed up with no outbound caller config gets an empty one, clearing any set since
		callerConfig := q.OutboundCallerConfig
		if callerConfig == nil {
			callerConfig = &types.OutboundCallerConfig{}
		}
		if _, err := svc.UpdateQueueOutboundCallerConfig(ctx, &connect.UpdateQueueOutboundCallerConfigInput{
			InstanceId: in, QueueId: queueID, OutboundCallerConfig: callerConfig,
		}); err != nil {
			return fmt.Errorf("could not update queue outbound caller config: %w", err)
		}
		if q.Status != "" {
			if _, err := svc.UpdateQueueStatus(ctx, &connect.UpdateQueueStatusInput{
				InstanceId: in, QueueId: queueID, Status: q.Status,
			}); err != nil {
				return fmt.Errorf("could not update queue status: %w", err)
			}
		}

		err := eachPage(ctx, connect.NewListQueueQuickConnectsPaginator(svc,
			&connect.ListQueueQuickConnectsInput{InstanceId: in, QueueId: queueID},
		), func(o *connect.ListQueueQuickConnectsOutput) {
			for _, c := range o.QuickConnectSummaryList {
				current = append(current, aws.ToString(c.Id))
			}
		})
		if err != nil {
			return fmt.Errorf("could not list queue quick connects: %w", err)
		}
	}

	if err := cr.restoreQueueQuickConnects(ctx, svc, queueID, current, want); err != nil || cr.NewName != "" {
		return err
	}
	return cr.restoreTags(ctx, svc, q.QueueArn, queueID, q.Tags)
}

// restoreQueueQuickConnects makes the queue's quick connects want: it removes those in current but not in want, then
// adds those in want but not in current, each at most maxQuickConnectIds to a call
func (cr *ConnectRestore) restoreQueueQuickConnects(ctx context.Context, svc ConnectAPI, queueID *string, current, want []string) error {
	remove, add := setDifference(current, want), setDifference(want, current)
	for chunk := range slices.Chunk(remove, maxQuickConnectIds) {
		if _, err := svc.DisassociateQueueQuickConnects(ctx, &connect.DisassociateQueueQuickConnectsInput{
			InstanceId: cr.ConnectInstanceId, QueueId: queueID, QuickConnectIds: chunk,
		}); err != nil {
			return fmt.Errorf("could not remove quick connects from the queue: %w", err)
		}
	}
	for chunk := range slices.Chunk(add, maxQuickConnectIds) {
		if _, err := svc.AssociateQueueQuickConnects(ctx, &connect.AssociateQueueQuickConnectsInput{
			InstanceId: cr.ConnectInstanceId, QueueId: queueID, QuickConnectIds: chunk,
		}); err != nil {
			return fmt.Errorf("could not add quick connects to the queue: %w", err)
		}
	}
	return nil
}

// setDifference is a's members not in b, in a's order, each once
func setDifference(a, b []string) []string {
	skip := make(map[string]bool, len(a)+len(b))
	for _, s := range b {
		skip[s] = true
	}
	var out []string
	for _, s := range a {
		if !skip[s] {
			out = append(out, s)
			skip[s] = true
		}
	}
	return out
}
