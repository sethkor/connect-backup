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

// queueBackup is one queue's backup file: the queue as DescribeQueue returns it, the quick connects its agents
// can transfer to, every page of ListQueueQuickConnects, and the email addresses they can send from, every page of
// ListQueueEmailAddresses. QuickConnects is "[]" when the queue has none, and left out
// when they couldn't be listed, so a restore can tell a queue with no quick connects from one whose quick connects
// aren't known. Each is named by ID, name and type, as in the quick-connects/ folder, so a restore into another
// instance can match it by name. EmailAddresses is the same: "[]" for none, left out when it isn't known.
type queueBackup struct {
	Queue          *types.Queue
	QuickConnects  []types.QuickConnectSummary
	EmailAddresses []queueEmailAddress
}

// backupQueues writes each standard queue, with its quick connects and email addresses, to one file named for the
// queue. A queue whose describe fails isn't written. One whose quick connect or email address list fails is counted as
// failed, and written without that list only where it has no file yet (writeItem): a restore of it leaves the queue's as
// they are. If the instance's email addresses can't be listed, that one failure is counted against no queue (in an
// instance's backup backupEmailAddresses, which runs first, has returned it already: here it's only a warning), and every
// queue is without its own: one with no file yet is written, and one that has a file keeps it and is counted
// as failed.
func (cb ConnectBackup) backupQueues(ctx context.Context) error {
	cb.start(Queues, "Queue")
	var errs []error
	addresses, addressesErr := cb.emailAddressIndex(ctx)
	switch {
	case addressesErr != nil && cb.emails != nil:
		cb.warnf("Queues are backed up without their email addresses, as the instance's couldn't be listed")
	case addressesErr != nil:
		errs = append(errs, wrapf(addressesErr, "queues backed up without their email addresses"))
	}

	err := eachPage(ctx, connect.NewListQueuesPaginator(cb.Svc, &connect.ListQueuesInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(output *connect.ListQueuesOutput) {

		for _, v := range output.QueueSummaryList {
			if v.QueueType != types.QueueTypeAgent {
				name := aws.ToString(v.Name)
				queue, err := cb.queue(ctx, v.Id, addresses)
				// Not found is a queue deleted since it was listed, whichever call says so: skipped
				if queue == nil || expected(err) {
					errs = append(errs, cb.describeFailed(Queues, err, "queue %q", name))
					continue
				}
				errs = append(errs, cb.item(Queues, errors.Join(wrapf(err, "queue %q", name),
					wrapf(cb.writeItem(*queue, err == nil && addressesErr == nil), "write queue %q", name)), "queue %q", name))
			}
		}
	})
	if err != nil {
		errs = append(errs, cb.done(Queues, wrapf(err, "list queues")))
	}
	return errors.Join(errs...)
}

// queue describes the queue id and lists its quick connects and email addresses. When a list fails, it returns the queue
// without that list, and the error. addresses are the instance's email addresses, nil when they aren't known: the
// queue's are then left out, with no error.
func (cb ConnectBackup) queue(ctx context.Context, id *string, addresses map[string]*string) (*queueBackup, error) {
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
		b.QuickConnects = nil
		err = wrapf(err, "list quick connects")
		if expected(err) {
			return b, err // the queue is gone
		}
	}
	if addresses == nil {
		return b, err
	}
	var emailErr error
	b.EmailAddresses, emailErr = cb.queueEmailAddresses(ctx, id, addresses)
	if expected(emailErr) {
		return b, emailErr
	}
	return b, errors.Join(err, emailErr)
}

// maxQuickConnectIds is the most quick connects AssociateQueueQuickConnects and DisassociateQueueQuickConnects take in
// one call
const maxQuickConnectIds = 50

// restoreQueue restores a queue file ({Queue, QuickConnects}) in place, by the queue's ID (in another instance, the
// queue of its name there), or with --create as a new queue of that name. The hours of operation, the outbound flow,
// the outbound caller ID number and the quick connects are mapped to the instance restored into (remap.go), so they
// must exist there. A file without QuickConnects (their list failed in the backup) leaves the queue's quick connects
// as they are, as does a stub (RestoreBackup's first pass, before the quick connects are made). Its email addresses are
// added, never removed (restoreQueueEmail), and its tags are added (tags.go).
func (cr *ConnectRestore) restoreQueue(ctx context.Context) error {
	var b queueBackup
	if err := cr.readJSON(ctx, cr.Source, &b); err != nil {
		return err
	}
	// A queue file from before v0.6.0 is the bare queue, with no Queue in it
	if b.Queue == nil || b.Queue.QueueId == nil || b.Queue.Name == nil {
		return fmt.Errorf("no Queue with a QueueId and Name in queue source %s (a backup from before v0.6.0?)", cr.Source)
	}
	// Taken as none, a nil QuickConnects would remove every quick connect from the queue
	keepQuickConnects := b.QuickConnects == nil || cr.stub
	if b.QuickConnects == nil && !cr.stub {
		const warning = "Warning: queue source %s doesn't hold the queue's quick connects (the backup couldn't list " +
			"them): they're left as they are"
		if cr.DryRun {
			_, _ = fmt.Fprintf(cr.output(), warning+"\n", cr.Source)
		} else {
			log.Printf(warning, cr.Source)
		}
	}
	q := *b.Queue
	m := cr.mapper(q.QueueArn)
	// Every reference is mapped before anything changes, and every one that can't be is reported
	var errs []error
	var want []string
	backedUp := b.QuickConnects
	if keepQuickConnects {
		backedUp = nil
	}
	for _, c := range backedUp {
		if c.Id == nil {
			return fmt.Errorf("a quick connect with no Id in queue source %s", cr.Source)
		}
		id, err := m.refID(ctx, QuickConnects, c.Id, aws.ToString(c.Name))
		if err != nil {
			errs = append(errs, err)
			continue
		}
		want = append(want, *id)
	}
	var err error
	if q.HoursOfOperationId, err = m.refID(ctx, HoursOfOperation, q.HoursOfOperationId, ""); err != nil {
		errs = append(errs, err)
	}
	if c := q.OutboundCallerConfig; c != nil {
		mapped := *c
		if mapped.OutboundCallerIdNumberId, err = m.refID(ctx, PhoneNumbers, c.OutboundCallerIdNumberId, ""); err != nil {
			errs = append(errs, err)
		}
		if mapped.OutboundFlowId, err = m.refID(ctx, Flows, c.OutboundFlowId, ""); err != nil {
			errs = append(errs, err)
		}
		q.OutboundCallerConfig = &mapped
	}
	email, err := cr.mapQueueEmail(ctx, m, b)
	if err != nil {
		errs = append(errs, err)
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("could not map queue %q to instance %s: %w", aws.ToString(q.Name),
			aws.ToString(cr.ConnectInstanceId), err)
	}

	svc := cr.connectAPI()
	in := cr.ConnectInstanceId
	// queueID is the queue written to: the backup's in place (in another instance, the queue of its name), or the one
	// CreateQueue makes
	var queueID *string

	if cr.NewName != "" {
		// The quick connects and email addresses are added below, 50 at a time, as for a queue restored in place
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
		m.made(Queues, objectRef{id: aws.ToString(q.QueueId), name: cr.NewName, own: cr.NewName}, queueID)
		// A new queue is enabled
		if q.Status == types.QueueStatusDisabled {
			if _, err := svc.UpdateQueueStatus(ctx, &connect.UpdateQueueStatusInput{
				InstanceId: in, QueueId: queueID, Status: q.Status,
			}); err != nil {
				return madeButFailed("queue", cr.NewName, queueID, fmt.Errorf("could not update queue status: %w", err))
			}
		}
		if !keepQuickConnects {
			if err := cr.restoreQueueQuickConnects(ctx, svc, queueID, nil, want); err != nil {
				return madeButFailed("queue", cr.NewName, queueID, err)
			}
		}
		return madeButFailed("queue", cr.NewName, queueID, cr.restoreQueueEmail(ctx, svc, queueID, email))
	} else {
		if queueID, err = m.objectID(ctx, Queues, q.QueueId, aws.ToString(q.Name)); err != nil {
			return err
		}
		if email, err = cr.keepQueueEmail(ctx, svc, m, queueID, aws.ToString(q.Name), email); err != nil {
			return err
		}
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

		if !keepQuickConnects {
			var current []string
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
			if err := cr.restoreQueueQuickConnects(ctx, svc, queueID, current, want); err != nil {
				return err
			}
		}
		if err := cr.restoreQueueEmail(ctx, svc, queueID, email); err != nil {
			return err
		}
	}
	return wrapf(cr.restoreTags(ctx, svc, q.QueueArn, queueID, q.Tags), "queue %q", aws.ToString(q.Name))
}

// madeButFailed is err, when it isn't nil, from finishing an object a --create has made: it names the new object and
// its ID, since running the restore again would fail on the name, and an in-place restore of the file would write to
// the backed-up object, not this one (https://github.com/sethkor/connect-backup/issues/159)
func madeButFailed(kind, name string, id *string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s %q was created as %s, but not finished: %w", kind, name, aws.ToString(id), err)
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
