package connect_backup

import (
	"context"
	"errors"
	"fmt"
	"log"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

func (cb ConnectBackup) backupRoutingProfile(ctx context.Context) error {
	log.Println("Backing up Routing Profiles")
	var errs []error
	err := eachPage(ctx, connect.NewListRoutingProfilesPaginator(cb.Svc, &connect.ListRoutingProfilesInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(output *connect.ListRoutingProfilesOutput) {

		for _, v := range output.RoutingProfileSummaryList {
			name := aws.ToString(v.Name)

			result, err := cb.Svc.DescribeRoutingProfile(ctx, &connect.DescribeRoutingProfileInput{
				InstanceId:       cb.ConnectInstance.Id,
				RoutingProfileId: v.Id,
			})

			if err != nil {
				errs = append(errs, cb.describeFailed(RoutingProfiles, err, "describe routing profile %q", name))
				if expected(err) {
					continue // deleted since it was listed: it has no queues to back up
				}
			} else {
				errs = append(errs, cb.done(RoutingProfiles,
					wrapf(cb.TheWriter.write(*result.RoutingProfile), "write routing profile %q", name)))
			}

			// The profile's queues are listed by its ID, so they're backed up even when describing the profile failed otherwise
			errs = append(errs, wrapf(cb.backupRoutingProfileQueues(ctx, aws.ToString(v.Id)),
				"routing profile %q", name))

		}
	})

	if err != nil {
		errs = append(errs, cb.done(RoutingProfiles, wrapf(err, "list routing profiles")))
	}
	return errors.Join(errs...)
}

type backupRoutingProfileQueueSummary struct {
	routingProfile string
	//routingProfileQueueConfigSummary connect.RoutingProfileQueueConfigSummary
}

// backupRoutingProfileQueues writes a routing profile's queues, every page of them, to one file named for the profile
func (cb ConnectBackup) backupRoutingProfileQueues(ctx context.Context, routingProfileId string) error {
	log.Println("Backing up Routing Profile Queues")
	var allOutputs []types.RoutingProfileQueueConfigSummary
	err := eachPage(ctx, connect.NewListRoutingProfileQueuesPaginator(cb.Svc, &connect.ListRoutingProfileQueuesInput{
		InstanceId:       cb.ConnectInstance.Id,
		RoutingProfileId: aws.String(routingProfileId),
	}), func(output *connect.ListRoutingProfileQueuesOutput) {
		allOutputs = append(allOutputs, output.RoutingProfileQueueConfigSummaryList...)
	})

	if err != nil {
		return cb.done(RoutingProfileQueues, wrapf(err, "list routing profile queues"))
	}
	return cb.done(RoutingProfileQueues,
		wrapf(cb.TheWriter.writeList(routingProfileId, allOutputs), "write routing profile queues"))
}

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
	queueConfigs, err := cr.readQueueConfigs(ctx, queuesSource)
	if err != nil {
		return err
	}

	connectSvc := cr.connectAPI()
	routingProfileId := theProfile.RoutingProfileId

	//if we have a new name then we are creating a new routing profile with the backup, rather than restoring over the
	//top of the old one.
	if cr.NewName != "" {
		// The members aws-sdk-go v1's awsutil.Copy carried over from the backup
		newProfile := connect.CreateRoutingProfileInput{
			AgentAvailabilityTimer: theProfile.AgentAvailabilityTimer,
			DefaultOutboundQueueId: theProfile.DefaultOutboundQueueId,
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

	} else {
		//Update the existing profile in place, this requires several operations.

		//First update the profile name and description
		_, err := connectSvc.UpdateRoutingProfileName(ctx, &connect.UpdateRoutingProfileNameInput{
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
			DefaultOutboundQueueId: theProfile.DefaultOutboundQueueId,
		})
		if err != nil {
			return fmt.Errorf("could not update routing profile default outbound queue: %w", err)
		}
	}

	if err := cr.restoreRoutingProfileQueues(ctx, connectSvc, routingProfileId, queueConfigs); err != nil || cr.NewName != "" {
		return err
	}
	return cr.restoreTags(ctx, connectSvc, theProfile.RoutingProfileArn, routingProfileId, theProfile.Tags)
}

// readQueueConfigs reads a routing profile's backed-up queues and turns them into the configs Connect takes
func (cr *ConnectRestore) readQueueConfigs(ctx context.Context, source string) ([]types.RoutingProfileQueueConfig, error) {
	data, err := cr.readSource(ctx, source)
	if err != nil {
		return nil, err
	}

	var items []types.RoutingProfileQueueConfigSummary
	if err := decodeBackup(data, &items); err != nil {
		return nil, fmt.Errorf("could not unmarshal routing profile queues %s: %w", source, err)
	}

	var queueConfigs []types.RoutingProfileQueueConfig
	for _, v := range items {
		queueConfigs = append(queueConfigs, types.RoutingProfileQueueConfig{
			Priority: v.Priority,
			Delay:    &v.Delay,
			QueueReference: &types.RoutingProfileQueueReference{
				QueueId: v.QueueId,
				Channel: v.Channel,
			},
		})
	}
	return queueConfigs, nil
}

func (cr *ConnectRestore) restoreRoutingProfileQueues(ctx context.Context, connectSvc ConnectAPI, routingProfileId *string, queueConfigs []types.RoutingProfileQueueConfig) error {
	// Connect takes at least one queue config, and a profile backed up with no queues has none to restore
	if len(queueConfigs) == 0 {
		return nil
	}

	//For routing profile queues if the queue is not associated you must associate it.  If it's associated then you
	//must update it.  We just use brute force here and call both
	associateQueueProfile := connect.AssociateRoutingProfileQueuesInput{
		RoutingProfileId: routingProfileId,
		InstanceId:       cr.ConnectInstanceId,
		QueueConfigs:     queueConfigs,
	}

	// An error here is expected when the queues are already associated: the update below covers that case.
	_, _ = connectSvc.AssociateRoutingProfileQueues(ctx, &associateQueueProfile)

	updateQueueProfile := connect.UpdateRoutingProfileQueuesInput{
		RoutingProfileId: routingProfileId,
		InstanceId:       cr.ConnectInstanceId,
		QueueConfigs:     queueConfigs,
	}

	if _, err := connectSvc.UpdateRoutingProfileQueues(ctx, &updateQueueProfile); err != nil {
		return fmt.Errorf("could not update routing profile queues: %w", err)
	}
	return nil
}
