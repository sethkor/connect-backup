package connect_backup

// Traffic distribution groups and cross-region routing (https://github.com/sethkor/connect-backup/issues/126). Only an
// instance linked to a replica in another Region (Connect Global Resiliency) has them: replicating an instance makes its
// default group, so an instance with no groups has neither, and Connect is asked nothing more about it.

import (
	"context"
	"errors"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// trafficDistributionGroupBackup is one traffic distribution group's backup file: the group as
// DescribeTrafficDistributionGroup gives it, its distribution, and the agents associated with it, by user ID or ARN, every page
// of ListTrafficDistributionGroupUsers. Users is "[]" when it has none, and left out when they couldn't be listed. The file
// is named for the group's ID, so a rename or a shared name can't mix two groups up.
type trafficDistributionGroupBackup struct {
	TrafficDistributionGroup *types.TrafficDistributionGroup
	TrafficDistribution      *trafficDistribution
	Users                    []types.TrafficDistributionGroupUserSummary
}

// trafficDistribution is how a group shares calls, agents and sign-ins between its Regions, as GetTrafficDistribution
// gives it, whose answer has no struct of its own for it (the group's ID and ARN, which it repeats, are left out)
type trafficDistribution struct {
	AgentConfig      *types.AgentConfig
	ChannelsConfig   *types.ChannelsConfig // moves queued callbacks too, which the others don't
	LastFailoverTime *time.Time
	SignInConfig     *types.SignInConfig
	TelephonyConfig  *types.TelephonyConfig
}

// crossRegionRouting is common/cross-region-routing.json: the Regions cross-region routing is turned off for, "[]" when
// it's on everywhere
type crossRegionRouting struct {
	IsolatedRegions []string
}

// backupTrafficDistribution writes each of the instance's traffic distribution groups to one file named for its ID,
// then the instance's cross-region routing. An instance with no groups writes nothing. One Connect refuses the list to
// (Global Resiliency is a feature AWS turns on per account, in some Regions) writes nothing too, and is counted as
// skipped. Connect may refuse it as access denied, just as it answers a caller without the permission, so that counts
// as skipped only when the instance has no replica, and so no groups to miss. Any other failure of the list, a refusal
// after a group was listed included, is returned.
func (cb ConnectBackup) backupTrafficDistribution(ctx context.Context) error {
	cb.start(TrafficDistributionGroups, "Traffic Distribution Groups")

	var groups []types.TrafficDistributionGroupSummary
	err := eachPage(ctx, connect.NewListTrafficDistributionGroupsPaginator(cb.Svc, &connect.ListTrafficDistributionGroupsInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(o *connect.ListTrafficDistributionGroupsOutput) {
		groups = append(groups, o.TrafficDistributionGroupSummaryList...)
	})
	if err != nil && len(groups) == 0 && (notAvailable(err) || isAccessDenied(err) && cb.notReplicated(ctx)) {
		if isAccessDenied(err) {
			err = withoutPath(err) // the code alone: an IAM denial's message names the account and role
		}
		cb.skipf(TrafficDistributionGroups, "traffic distribution groups: %v", err)
		return nil
	}
	if err != nil {
		return cb.done(TrafficDistributionGroups, wrapf(err, "list traffic distribution groups"))
	}
	if len(groups) == 0 {
		return nil
	}

	var errs []error
	for _, g := range groups {
		errs = append(errs, cb.backupTrafficDistributionGroup(ctx, g))
	}
	return errors.Join(append(errs, cb.backupCrossRegionRouting(ctx))...)
}

// notReplicated reports whether Connect says the instance has no replica in another Region, and isn't one: it describes
// a replicated instance with its replication. An instance it can't describe isn't taken for one without.
func (cb ConnectBackup) notReplicated(ctx context.Context) bool {
	o, err := cb.Svc.DescribeInstance(ctx, &connect.DescribeInstanceInput{InstanceId: cb.ConnectInstance.Id})
	if err != nil || o.Instance == nil {
		return false
	}
	r := o.ReplicationConfiguration
	return r == nil || r.SourceRegion == nil && r.GlobalSignInEndpoint == nil && len(r.ReplicationStatusSummaryList) == 0
}

// backupTrafficDistributionGroup writes one group's file. Connect gives a group's distribution only while the group is
// ACTIVE, so one in any other state, or that left ACTIVE before its distribution was read, is logged with its state and
// counted as skipped, as is one deleted since it was listed, whichever call says so. A group whose
// describe or distribution fails isn't written, so the last backup's file stays; one whose users can't be listed is
// counted as failed, and written without them only where it has no file yet (writeItem).
func (cb ConnectBackup) backupTrafficDistributionGroup(ctx context.Context, g types.TrafficDistributionGroupSummary) error {
	name := aws.ToString(g.Name)
	// The ARN, not the ID: Connect takes the ID only in the Region the group was made in, and the instance may be the
	// replica
	id := g.Arn
	if id == nil {
		id = g.Id
	}

	group, err := cb.trafficDistributionGroup(ctx, id)
	if err != nil {
		return cb.describeFailed(TrafficDistributionGroups, err, "traffic distribution group %q", name)
	}
	if cb.skipNotActive(group, name) {
		return nil
	}
	b := trafficDistributionGroupBackup{TrafficDistributionGroup: group}

	d, err := cb.Svc.GetTrafficDistribution(ctx, &connect.GetTrafficDistributionInput{Id: id})
	if err != nil && notAvailable(err) {
		// Refused: perhaps the group has left ACTIVE since it was described
		now, describeErr := cb.trafficDistributionGroup(ctx, id)
		if describeErr == nil && cb.skipNotActive(now, name) {
			return nil
		}
		if describeErr != nil && expected(describeErr) {
			err = describeErr // deleted
		}
	}
	if err != nil {
		return cb.describeFailed(TrafficDistributionGroups, err, "traffic distribution group %q: get its distribution", name)
	}
	b.TrafficDistribution = &trafficDistribution{AgentConfig: d.AgentConfig, ChannelsConfig: d.ChannelsConfig,
		LastFailoverTime: d.LastFailoverTime, SignInConfig: d.SignInConfig, TelephonyConfig: d.TelephonyConfig}

	users := []types.TrafficDistributionGroupUserSummary{}
	usersErr := eachPage(ctx, connect.NewListTrafficDistributionGroupUsersPaginator(cb.Svc,
		&connect.ListTrafficDistributionGroupUsersInput{TrafficDistributionGroupId: id},
	), func(o *connect.ListTrafficDistributionGroupUsersOutput) {
		users = append(users, o.TrafficDistributionGroupUserSummaryList...)
	})
	if usersErr == nil {
		b.Users = users
	} else if expected(usersErr) {
		return cb.describeFailed(TrafficDistributionGroups, usersErr, "traffic distribution group %q: list its users", name)
	}
	return cb.item(TrafficDistributionGroups, errors.Join(
		wrapf(usersErr, "traffic distribution group %q: list its users", name),
		wrapf(cb.writeItem(b, usersErr == nil), "write traffic distribution group %q", name)), "traffic distribution group %q", name)
}

// trafficDistributionGroup describes the group whose ARN (or ID) is id
func (cb ConnectBackup) trafficDistributionGroup(ctx context.Context, id *string) (*types.TrafficDistributionGroup, error) {
	o, err := cb.Svc.DescribeTrafficDistributionGroup(ctx, &connect.DescribeTrafficDistributionGroupInput{
		TrafficDistributionGroupId: id,
	})
	if err != nil {
		return nil, err
	}
	if o.TrafficDistributionGroup == nil || o.TrafficDistributionGroup.Id == nil {
		return nil, errors.New("no traffic distribution group in the answer")
	}
	return o.TrafficDistributionGroup, nil
}

// skipNotActive reports whether g isn't ACTIVE, having logged its status and counted it as skipped
func (cb ConnectBackup) skipNotActive(g *types.TrafficDistributionGroup, name string) bool {
	if g.Status == types.TrafficDistributionGroupStatusActive {
		return false
	}
	cb.skipf(TrafficDistributionGroups, "traffic distribution group %q: its status is %s, not ACTIVE", name, g.Status)
	return true
}

// backupCrossRegionRouting writes common/cross-region-routing.json. Connect has it only for a Global Resiliency
// instance with global routing on: one it refuses, or finds nothing for, writes nothing and is counted as skipped. (The
// instance itself is there: its groups were just listed.)
func (cb ConnectBackup) backupCrossRegionRouting(ctx context.Context) error {
	cb.start(CrossRegionRouting, "Cross-Region Routing")

	o, err := cb.Svc.GetCrossRegionRouting(ctx, &connect.GetCrossRegionRoutingInput{InstanceId: cb.ConnectInstance.Id})
	if err != nil && (notAvailable(err) || expected(err)) {
		cb.skipf(CrossRegionRouting, "cross-region routing: %v", err)
		return nil
	}
	if err != nil {
		return cb.done(CrossRegionRouting, wrapf(err, "get cross-region routing"))
	}
	r := crossRegionRouting{IsolatedRegions: o.IsolatedRegions}
	if r.IsolatedRegions == nil {
		r.IsolatedRegions = []string{}
	}
	return cb.done(CrossRegionRouting, wrapf(cb.TheWriter.write(r), "write cross-region routing"))
}
