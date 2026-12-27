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

func (cb ConnectBackup) backupRoutingProfile(ctx context.Context) error {
	cb.start(RoutingProfiles, "Routing Profiles")
	cb.start(RoutingProfileQueues, "Routing Profile Queues")
	var errs []error
	err := eachPage(ctx, connect.NewListRoutingProfilesPaginator(cb.Svc, &connect.ListRoutingProfilesInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(output *connect.ListRoutingProfilesOutput) {

		for _, v := range output.RoutingProfileSummaryList {
			name := aws.ToString(v.Name)

			cb.saw(RoutingProfiles, v.Id)
			result, err := cb.Svc.DescribeRoutingProfile(ctx, &connect.DescribeRoutingProfileInput{
				InstanceId:       cb.ConnectInstance.Id,
				RoutingProfileId: v.Id,
			})

			if err == nil && result.RoutingProfile == nil {
				err = errors.New("no routing profile in the answer")
			}
			if err != nil {
				errs = append(errs, cb.describeFailed(RoutingProfiles, err, "describe routing profile %q", name))
				if expected(err) {
					continue // deleted since it was listed: it has no queues to back up
				}
			}

			// The profile's queues are listed by its ID, so they're backed up even when describing the profile failed
			// otherwise. They're listed before anything is written: a profile deleted meanwhile is skipped whole, as
			// restore refuses one without its queues file.
			id := aws.ToString(v.Id)
			queues, queuesErr := cb.routingProfileQueues(ctx, id)
			manual, manualErr := cb.routingProfileManualQueues(ctx, id)
			var gone error
			switch {
			case expected(queuesErr):
				gone = queuesErr
			case expected(manualErr) && cb.routingProfileGone(ctx, v.Id):
				gone = manualErr
			}
			if gone != nil {
				errs = append(errs, cb.describeFailed(RoutingProfiles, gone, "routing profile %q", name))
				continue
			}
			if err == nil {
				errs = append(errs, cb.wrote(RoutingProfiles,
					cb.TheWriter.write(*result.RoutingProfile), "routing profile %q", name))
			}
			if queuesErr == nil {
				queuesErr = wrapf(cb.TheWriter.writeList(id, queues), "write routing profile queues")
			}
			errs = append(errs, cb.item(RoutingProfileQueues, wrapf(queuesErr, "routing profile %q", name),
				"routing profile %q's queues", name))
			if manualErr == nil {
				manualErr = wrapf(cb.TheWriter.writeList(id, manual), "write routing profile manual assignment queues")
			}
			errs = append(errs, cb.item(RoutingProfileManualQueues, wrapf(manualErr, "routing profile %q", name),
				"routing profile %q's manual assignment queues", name))
		}
	})
	return errors.Join(append(errs, cb.listed(RoutingProfiles, err, "list routing profiles"))...)
}

// routingProfileGone reports whether Connect no longer finds the routing profile id. It's asked when the list of manual
// assignment queues, a proficiency routing feature, says not found: were that ever the answer for a profile that's still
// there, taking it as deleted would leave the profile out of a backup that succeeds. Unless the profile is known to be
// gone, the list has failed.
func (cb ConnectBackup) routingProfileGone(ctx context.Context, id *string) bool {
	_, err := cb.Svc.DescribeRoutingProfile(ctx, &connect.DescribeRoutingProfileInput{
		InstanceId: cb.ConnectInstance.Id, RoutingProfileId: id,
	})
	return expected(err)
}

type backupRoutingProfileQueueSummary struct {
	routingProfile string
	//routingProfileQueueConfigSummary connect.RoutingProfileQueueConfigSummary
}

// routingProfileQueues lists a routing profile's queues, every page of them, which go to one file named for the
// profile's ID
func (cb ConnectBackup) routingProfileQueues(ctx context.Context, routingProfileId string) ([]types.RoutingProfileQueueConfigSummary, error) {
	var all []types.RoutingProfileQueueConfigSummary
	err := eachPage(ctx, connect.NewListRoutingProfileQueuesPaginator(cb.Svc, &connect.ListRoutingProfileQueuesInput{
		InstanceId:       cb.ConnectInstance.Id,
		RoutingProfileId: aws.String(routingProfileId),
	}), func(output *connect.ListRoutingProfileQueuesOutput) {
		all = append(all, output.RoutingProfileQueueConfigSummaryList...)
	})
	return all, wrapf(err, "list routing profile queues of %s", routingProfileId)
}

// routingProfileManualQueues lists a routing profile's manual assignment queues (proficiency routing's queues an agent
// picks contacts from), every page, which go to one file named for the profile's ID in
// routing-profile-manual-assignment-queues/, "[]" when it has none. The profile's own file holds their IDs
// (AssociatedManualAssignmentQueueIds); this one has each queue's name and channel, which a restore needs.
func (cb ConnectBackup) routingProfileManualQueues(ctx context.Context, routingProfileId string) ([]types.RoutingProfileManualAssignmentQueueConfigSummary, error) {
	all := []types.RoutingProfileManualAssignmentQueueConfigSummary{}
	err := eachPage(ctx, connect.NewListRoutingProfileManualAssignmentQueuesPaginator(cb.Svc,
		&connect.ListRoutingProfileManualAssignmentQueuesInput{
			InstanceId:       cb.ConnectInstance.Id,
			RoutingProfileId: aws.String(routingProfileId),
		}), func(output *connect.ListRoutingProfileManualAssignmentQueuesOutput) {
		all = append(all, output.RoutingProfileManualAssignmentQueueConfigSummaryList...)
	})
	return all, wrapf(err, "list routing profile manual assignment queues of %s", routingProfileId)
}

// restoreRoutingProfile restores a routing profile and its queues (routing-profile-queues/, beside it) in place, by the
// profile's ID (in another instance, the profile of its name there), or with --create as a new profile of that name.
// Its queues and default outbound queue are mapped to the instance restored into (remap.go).
func (cr *ConnectRestore) restoreRoutingProfile(ctx context.Context) error {

	var theProfile types.RoutingProfile

	if err := cr.readJSON(ctx, cr.Source, &theProfile); err != nil {
		return err
	}
	if theProfile.RoutingProfileId == nil {
		return errors.New("no RoutingProfileId in routing profile source " + cr.Source)
	}

	// The backup writes the profile's queues beside it, in routing-profile-queues/ under a file named for the profile's
	// ID. Read them before changing anything, so a missing or broken queues file leaves the profile as it was.
	queuesSource := cr.siblingSource(RoutingProfileQueues, safeFileName(*theProfile.RoutingProfileId))
	queueConfigs, queueNames, err := cr.readQueueConfigs(ctx, queuesSource)
	if err != nil {
		return err
	}
	// Its manual assignment queues are beside it too, in routing-profile-manual-assignment-queues/. A backup from before
	// they were backed up (v0.8.0 and older), or one whose list failed, has no file: its manual assignment queues are
	// left as they are, with a warning. (The profile's AssociatedManualAssignmentQueueIds can't tell: Connect's
	// DescribeRoutingProfile leaves it empty.) S3 answers a missing object with 403 when the restore may not list the
	// bucket, so a forbidden file is taken as missing too, unless the bucket's list shows it's there.
	manualSource := cr.siblingSource(RoutingProfileManualQueues, safeFileName(*theProfile.RoutingProfileId))
	manualConfigs, manualNames, err := cr.readManualQueueConfigs(ctx, manualSource)
	if isForbidden(err) {
		listed, listErr := cr.sourceListed(ctx, manualSource)
		if listErr != nil {
			return fmt.Errorf("could not tell whether the backup has routing profile %q's manual assignment queues: %w",
				aws.ToString(theProfile.Name), listErr)
		}
		if listed {
			return fmt.Errorf("the backup has routing profile %q's manual assignment queues, but they can't be read: %w",
				aws.ToString(theProfile.Name), err)
		}
	}
	if isNotFound(err) || isForbidden(err) {
		log.Printf("routing profile %q: no manual assignment queues file %s in the backup, or it can't be read "+
			"(%v): its manual assignment queues are left as they are", aws.ToString(theProfile.Name), manualSource, err)
		manualConfigs, manualNames, err = nil, nil, nil
	}
	if err != nil {
		return err
	}

	// Every queue is mapped before anything changes, and every one that can't be is reported
	m := cr.mapper(theProfile.RoutingProfileArn)
	var errs []error
	for i, c := range queueConfigs {
		id, err := m.refID(ctx, Queues, c.QueueReference.QueueId, queueNames[i])
		if err != nil {
			errs = append(errs, err)
			continue
		}
		ref := *c.QueueReference
		ref.QueueId = id
		queueConfigs[i].QueueReference = &ref
	}
	for i, c := range manualConfigs {
		id, err := m.refID(ctx, Queues, c.QueueReference.QueueId, manualNames[i])
		if err != nil {
			errs = append(errs, err)
			continue
		}
		ref := *c.QueueReference
		ref.QueueId = id
		manualConfigs[i].QueueReference = &ref
	}
	defaultQueue, err := m.refID(ctx, Queues, theProfile.DefaultOutboundQueueId, "")
	if err != nil {
		errs = append(errs, err)
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("could not map routing profile %q to instance %s: %w", aws.ToString(theProfile.Name),
			aws.ToString(cr.ConnectInstanceId), err)
	}

	connectSvc := cr.connectAPI()
	var routingProfileId *string

	//if we have a new name then we are creating a new routing profile with the backup, rather than restoring over the
	//top of the old one.
	if cr.NewName != "" {
		// The members aws-sdk-go v1's awsutil.Copy carried over from the backup
		newProfile := connect.CreateRoutingProfileInput{
			AgentAvailabilityTimer: theProfile.AgentAvailabilityTimer,
			DefaultOutboundQueueId: defaultQueue,
			Description:            theProfile.Description,
			InstanceId:             cr.ConnectInstanceId,
			MediaConcurrencies:     theProfile.MediaConcurrencies,
			Name:                   aws.String(cr.NewName),
			Tags:                   restoredTags(theProfile.Tags),
		}

		result, err := connectSvc.CreateRoutingProfile(ctx, &newProfile)
		if err != nil {
			return fmt.Errorf("could not create routing profile: %w", err)
		}

		routingProfileId = result.RoutingProfileId
		m.made(RoutingProfiles, objectRef{id: *theProfile.RoutingProfileId, name: cr.NewName, own: cr.NewName},
			routingProfileId)
		return madeButFailed("routing profile", cr.NewName, routingProfileId, errors.Join(
			cr.restoreRoutingProfileQueues(ctx, connectSvc, routingProfileId, queueConfigs, nil),
			cr.restoreManualQueues(ctx, connectSvc, routingProfileId, manualConfigs, nil)))
	}

	routingProfileId, err = m.objectID(ctx, RoutingProfiles, theProfile.RoutingProfileId, aws.ToString(theProfile.Name))
	if err != nil {
		return err
	}
	// The profile's queues are listed before anything changes, so a failed list leaves the profile as it was
	current, err := cr.profileQueues(ctx, connectSvc, routingProfileId, queueConfigs)
	if err != nil {
		return err
	}
	currentManual, err := cr.profileManualQueues(ctx, connectSvc, routingProfileId, manualConfigs)
	if err != nil {
		return err
	}

	//Update the existing profile in place, this requires several operations.

	//First update the profile name and description
	_, err = connectSvc.UpdateRoutingProfileName(ctx, &connect.UpdateRoutingProfileNameInput{
		RoutingProfileId: routingProfileId,
		InstanceId:       cr.ConnectInstanceId,
		Name:             theProfile.Name,
		Description:      theProfile.Description,
	})
	if err != nil {
		return fmt.Errorf("could not update routing profile name: %w", err)
	}

	//Then the concurrency
	_, err = connectSvc.UpdateRoutingProfileConcurrency(ctx, &connect.UpdateRoutingProfileConcurrencyInput{
		RoutingProfileId:   routingProfileId,
		InstanceId:         cr.ConnectInstanceId,
		MediaConcurrencies: theProfile.MediaConcurrencies,
	})
	if err != nil {
		return fmt.Errorf("could not update routing profile concurrency: %w", err)
	}

	//Now the default outbound queue
	_, err = connectSvc.UpdateRoutingProfileDefaultOutboundQueue(ctx, &connect.UpdateRoutingProfileDefaultOutboundQueueInput{
		RoutingProfileId:       routingProfileId,
		InstanceId:             cr.ConnectInstanceId,
		DefaultOutboundQueueId: defaultQueue,
	})
	if err != nil {
		return fmt.Errorf("could not update routing profile default outbound queue: %w", err)
	}

	if err := cr.restoreRoutingProfileQueues(ctx, connectSvc, routingProfileId, queueConfigs, current); err != nil {
		return err
	}
	if err := cr.restoreManualQueues(ctx, connectSvc, routingProfileId, manualConfigs, currentManual); err != nil {
		return err
	}
	// The agent availability timer, which a backup from before Connect had it leaves out. It comes after the queues,
	// so a restore role without its action (older backups' files have a timer too) still restores them first
	if theProfile.AgentAvailabilityTimer != "" {
		if _, err := connectSvc.UpdateRoutingProfileAgentAvailabilityTimer(ctx,
			&connect.UpdateRoutingProfileAgentAvailabilityTimerInput{
				RoutingProfileId: routingProfileId, InstanceId: cr.ConnectInstanceId,
				AgentAvailabilityTimer: theProfile.AgentAvailabilityTimer,
			}); err != nil {
			return fmt.Errorf("could not update routing profile agent availability timer: %w", err)
		}
	}
	return wrapf(cr.restoreTags(ctx, connectSvc, theProfile.RoutingProfileArn, routingProfileId, theProfile.Tags),
		"routing profile %q", aws.ToString(theProfile.Name))
}

// readQueueConfigs reads a routing profile's backed-up queues and turns them into the configs Connect takes, with each
// queue's name, for matching it in another instance
func (cr *ConnectRestore) readQueueConfigs(ctx context.Context, source string) ([]types.RoutingProfileQueueConfig, []string, error) {
	data, err := cr.readSource(ctx, source)
	if err != nil {
		return nil, nil, err
	}

	var items []types.RoutingProfileQueueConfigSummary
	if err := decodeBackup(data, &items); err != nil {
		return nil, nil, fmt.Errorf("could not unmarshal routing profile queues %s: %w", source, err)
	}

	var queueConfigs []types.RoutingProfileQueueConfig
	var names []string
	for _, v := range items {
		queueConfigs = append(queueConfigs, types.RoutingProfileQueueConfig{
			Priority: v.Priority,
			Delay:    &v.Delay,
			QueueReference: &types.RoutingProfileQueueReference{
				QueueId: v.QueueId,
				Channel: v.Channel,
			},
		})
		names = append(names, aws.ToString(v.QueueName))
	}
	return queueConfigs, names, nil
}

// maxRoutingProfileQueueConfigs is the most queue configs AssociateRoutingProfileQueues and
// UpdateRoutingProfileQueues take in one call
const maxRoutingProfileQueueConfigs = 10

// queueChannel is one of a routing profile's queues: the queue and the channel it's routed for
type queueChannel struct{ queue, channel string }

// profileQueues lists the queues a routing profile has, when the backup has any to restore (else there's nothing to
// list them for)
func (cr *ConnectRestore) profileQueues(ctx context.Context, connectSvc ConnectAPI, routingProfileId *string, queueConfigs []types.RoutingProfileQueueConfig) (map[queueChannel]bool, error) {
	current := map[queueChannel]bool{}
	if len(queueConfigs) > 0 {
		err := eachPage(ctx, connect.NewListRoutingProfileQueuesPaginator(connectSvc, &connect.ListRoutingProfileQueuesInput{
			InstanceId: cr.ConnectInstanceId, RoutingProfileId: routingProfileId,
		}), func(o *connect.ListRoutingProfileQueuesOutput) {
			for _, c := range o.RoutingProfileQueueConfigSummaryList {
				current[queueChannel{aws.ToString(c.QueueId), string(c.Channel)}] = true
			}
		})
		if err != nil {
			return nil, fmt.Errorf("could not list routing profile queues: %w", err)
		}
	}
	return current, nil
}

// restoreRoutingProfileQueues gives the profile the backed-up queue configs: it associates the queues (each with its
// channel) not in current, the profile's queues (profileQueues; none for a profile just made), then updates the
// priority and delay of those in it, at most maxRoutingProfileQueueConfigs to a call. Queues the profile has that the
// backup doesn't are left (https://github.com/sethkor/connect-backup/issues/137 has why the profile is listed rather
// than every queue associated and the error ignored).
func (cr *ConnectRestore) restoreRoutingProfileQueues(ctx context.Context, connectSvc ConnectAPI, routingProfileId *string, queueConfigs []types.RoutingProfileQueueConfig, current map[queueChannel]bool) error {
	// Connect takes at least one queue config, and a profile backed up with no queues has none to restore
	if len(queueConfigs) == 0 {
		return nil
	}
	var associate, update []types.RoutingProfileQueueConfig
	for _, c := range queueConfigs {
		if current[queueChannel{aws.ToString(c.QueueReference.QueueId), string(c.QueueReference.Channel)}] {
			update = append(update, c)
		} else {
			associate = append(associate, c)
		}
	}

	for chunk := range slices.Chunk(associate, maxRoutingProfileQueueConfigs) {
		if _, err := connectSvc.AssociateRoutingProfileQueues(ctx, &connect.AssociateRoutingProfileQueuesInput{
			RoutingProfileId: routingProfileId, InstanceId: cr.ConnectInstanceId, QueueConfigs: chunk,
		}); err != nil {
			return fmt.Errorf("could not add routing profile queues: %w", err)
		}
	}
	for chunk := range slices.Chunk(update, maxRoutingProfileQueueConfigs) {
		if _, err := connectSvc.UpdateRoutingProfileQueues(ctx, &connect.UpdateRoutingProfileQueuesInput{
			RoutingProfileId: routingProfileId, InstanceId: cr.ConnectInstanceId, QueueConfigs: chunk,
		}); err != nil {
			return fmt.Errorf("could not update routing profile queues: %w", err)
		}
	}
	return nil
}

// readManualQueueConfigs reads a routing profile's backed-up manual assignment queues, with each queue's name, for
// matching it in another instance
func (cr *ConnectRestore) readManualQueueConfigs(ctx context.Context, source string) ([]types.RoutingProfileManualAssignmentQueueConfig, []string, error) {
	data, err := cr.readSource(ctx, source)
	if err != nil {
		return nil, nil, err
	}
	var items []types.RoutingProfileManualAssignmentQueueConfigSummary
	if err := decodeBackup(data, &items); err != nil {
		return nil, nil, fmt.Errorf("could not unmarshal routing profile manual assignment queues %s: %w", source, err)
	}
	var configs []types.RoutingProfileManualAssignmentQueueConfig
	var names []string
	for _, v := range items {
		configs = append(configs, types.RoutingProfileManualAssignmentQueueConfig{
			QueueReference: &types.RoutingProfileQueueReference{QueueId: v.QueueId, Channel: v.Channel},
		})
		names = append(names, aws.ToString(v.QueueName))
	}
	return configs, names, nil
}

// profileManualQueues lists the manual assignment queues a routing profile has, when the backup has any to restore
func (cr *ConnectRestore) profileManualQueues(ctx context.Context, connectSvc ConnectAPI, routingProfileId *string, configs []types.RoutingProfileManualAssignmentQueueConfig) (map[queueChannel]bool, error) {
	current := map[queueChannel]bool{}
	if len(configs) == 0 {
		return current, nil
	}
	err := eachPage(ctx, connect.NewListRoutingProfileManualAssignmentQueuesPaginator(connectSvc,
		&connect.ListRoutingProfileManualAssignmentQueuesInput{
			InstanceId: cr.ConnectInstanceId, RoutingProfileId: routingProfileId,
		}), func(o *connect.ListRoutingProfileManualAssignmentQueuesOutput) {
		for _, c := range o.RoutingProfileManualAssignmentQueueConfigSummaryList {
			current[queueChannel{aws.ToString(c.QueueId), string(c.Channel)}] = true
		}
	})
	if err != nil {
		return nil, fmt.Errorf("could not list routing profile manual assignment queues: %w", err)
	}
	return current, nil
}

// restoreManualQueues associates the backed-up manual assignment queues (each with its channel) the profile hasn't
// (current; none for a profile just made), at most maxRoutingProfileQueueConfigs to a call. Manual assignment queues
// have no priority or delay to update, and those the profile has that the backup doesn't are left.
func (cr *ConnectRestore) restoreManualQueues(ctx context.Context, connectSvc ConnectAPI, routingProfileId *string, configs []types.RoutingProfileManualAssignmentQueueConfig, current map[queueChannel]bool) error {
	var associate []types.RoutingProfileManualAssignmentQueueConfig
	for _, c := range configs {
		if !current[queueChannel{aws.ToString(c.QueueReference.QueueId), string(c.QueueReference.Channel)}] {
			associate = append(associate, c)
		}
	}
	for chunk := range slices.Chunk(associate, maxRoutingProfileQueueConfigs) {
		if _, err := connectSvc.AssociateRoutingProfileQueues(ctx, &connect.AssociateRoutingProfileQueuesInput{
			RoutingProfileId: routingProfileId, InstanceId: cr.ConnectInstanceId, ManualAssignmentQueueConfigs: chunk,
		}); err != nil {
			return fmt.Errorf("could not add routing profile manual assignment queues: %w", err)
		}
	}
	return nil
}
