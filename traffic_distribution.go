package connect_backup

// Traffic distribution groups and cross-region routing (https://github.com/sethkor/connect-backup/issues/126). Only an
// instance linked to a replica in another Region (Connect Global Resiliency) has them: replicating an instance makes its
// default group, so an instance with no groups has neither, and Connect is asked nothing more about it.

import (
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/arn"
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
	if err != nil && len(groups) == 0 && (notAvailable(err) || isAccessDenied(err) && notReplicated(ctx, cb.Svc, cb.ConnectInstance.Id)) {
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
func notReplicated(ctx context.Context, svc ConnectAPI, instance *string) bool {
	o, err := svc.DescribeInstance(ctx, &connect.DescribeInstanceInput{InstanceId: instance})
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

// restoreTrafficDistributionGroup gives a traffic distribution group its backed-up agents, then its backed-up
// distribution, so agents are in the group before calls move. The group must be in the instance (trafficGroup): making
// one is a decision for the account, so restore never does. Everything is read and mapped before anything changes.
// Extras (agents added since the backup) are kept, unless RemoveExtras. An agent that fails is logged and the rest
// still go ahead, but the distribution is left as it is and no extra is taken out, unless the agent was deleted or this is
// the group's other Region (see errNotAdded). Every failure is returned. Name, description and tags are left alone.
func (cr *ConnectRestore) restoreTrafficDistributionGroup(ctx context.Context) error {
	if cr.NewName != "" {
		return fmt.Errorf("--create doesn't apply to %s: restore never makes a group, only gives one the instance has its "+
			"distribution and agents", cr.Element)
	}
	var b trafficDistributionGroupBackup
	if err := cr.readJSON(ctx, cr.Source, &b); err != nil {
		return err
	}
	if b.TrafficDistributionGroup == nil || b.TrafficDistribution == nil {
		return fmt.Errorf("%s source %s has no TrafficDistributionGroup and TrafficDistribution: give a file of the "+
			"backup's %s/", cr.Element, cr.Source, cr.Element)
	}
	name := aws.ToString(b.TrafficDistributionGroup.Name)
	m := cr.mapper(b.TrafficDistributionGroup.InstanceArn)
	svc := cr.connectAPI()

	group, err := m.trafficGroup(ctx, b.TrafficDistributionGroup)
	if err != nil {
		return err
	}
	// The ARN, as Connect takes the ID only in the Region the group was made in
	id := group.Arn
	if id == nil {
		id = group.Id
	}
	now, err := svc.GetTrafficDistribution(ctx, &connect.GetTrafficDistributionInput{Id: id})
	if err != nil {
		return fmt.Errorf("could not get the distribution of traffic distribution group %q: %w", name, err)
	}
	update, err := b.TrafficDistribution.update(now, group.IsDefault)
	if err != nil {
		return fmt.Errorf("could not restore traffic distribution group %q: %w", name, err)
	}

	var errs []error
	if b.Users == nil {
		m.warn("traffic distribution group %q: the backup doesn't have its agents (they couldn't be listed), so they're "+
			"left as they are", name)
	} else {
		var backedUp []string
		for _, u := range b.Users {
			backedUp = append(backedUp, trafficUserID(u))
		}
		if backedUp, err = m.refIDs(ctx, Users, backedUp); err != nil {
			return fmt.Errorf("could not map the agents of traffic distribution group %q to instance %s: %w", name,
				m.target.id, err)
		}
		current, err := listTrafficUsers(ctx, svc, id)
		if err != nil {
			return fmt.Errorf("could not list the agents of traffic distribution group %q: %w", name, err)
		}
		if err := cr.restoreTrafficUsers(ctx, svc, name, id, backedUp, current); errors.Is(err, errNotAdded) {
			return fmt.Errorf("the distribution of traffic distribution group %q is left as it is, so no calls move before "+
				"its agents are in it: %w", name, err)
		} else if err != nil {
			// No restore from here can put it right, and this may be the Region left to take the calls
			errs = append(errs, err)
		}
	}

	if update == nil {
		cr.progressf("Traffic distribution group %q already has the backed-up distribution", name)
		return errors.Join(errs...)
	}
	update.Id = id
	if region := cr.Config.Region; region != "" && percentages(update.TelephonyConfig)[region] == 0 {
		m.warn("traffic distribution group %q: the backup sends no calls to %s, where this runs. AWS says to change a "+
			"distribution from the Region that should take the calls: if this fails, run it there, with --region", name, region)
	}
	cr.progressf("Restoring the distribution of traffic distribution group %q", name)
	if _, err := svc.UpdateTrafficDistribution(ctx, update); err != nil {
		errs = append(errs, fmt.Errorf("could not update the distribution of traffic distribution group %q: %w", name, err))
	}
	return errors.Join(errs...)
}

// trafficGroup is the instance's group for the backed-up group g: the one with its ID, else the default group for a
// default one, else the one other group of its name. None, more than one, or one that isn't ACTIVE (Connect changes no
// other) is an error.
func (m *mapper) trafficGroup(ctx context.Context, g *types.TrafficDistributionGroup) (types.TrafficDistributionGroupSummary, error) {
	var none types.TrafficDistributionGroupSummary
	name := aws.ToString(g.Name)
	var same, matches []types.TrafficDistributionGroupSummary
	err := eachPage(ctx, connect.NewListTrafficDistributionGroupsPaginator(m.svc, &connect.ListTrafficDistributionGroupsInput{
		InstanceId: aws.String(m.target.id),
	}), func(o *connect.ListTrafficDistributionGroupsOutput) {
		for _, t := range o.TrafficDistributionGroupSummaryList {
			if t.Id != nil && aws.ToString(t.Id) == aws.ToString(g.Id) {
				same = append(same, t)
			} else if t.IsDefault == g.IsDefault && (g.IsDefault || aws.ToString(t.Name) == name) {
				matches = append(matches, t)
			}
		}
	})
	if err != nil {
		return none, fmt.Errorf("could not list the traffic distribution groups of instance %s: %w", m.target.id, err)
	}
	if len(same) > 0 {
		matches = same
	}
	switch {
	case len(matches) == 0 && g.IsDefault:
		return none, fmt.Errorf("%w: instance %s has no default traffic distribution group: Connect makes it when the "+
			"instance is replicated to another Region, which restore doesn't do", ErrUnmapped, m.target.id)
	case len(matches) == 0:
		return none, fmt.Errorf("%w: no traffic distribution group %q in instance %s: restore never makes one, so make it "+
			"first, under that name", ErrUnmapped, name, m.target.id)
	case len(matches) > 1:
		return none, fmt.Errorf("%w: %d of traffic distribution group %q in instance %s, so which one is meant isn't known",
			ErrUnmapped, len(matches), name, m.target.id)
	}
	found := matches[0]
	if len(same) == 0 {
		m.say("traffic distribution group %q: backup %s → target %s %q", name, aws.ToString(g.Id), aws.ToString(found.Id),
			aws.ToString(found.Name))
	}
	if found.Status != types.TrafficDistributionGroupStatusActive {
		return none, fmt.Errorf("traffic distribution group %q can't be restored: its status is %s, not ACTIVE",
			aws.ToString(found.Name), found.Status)
	}
	return found, nil
}

// trafficUserID is the ID of a group's agent, which Connect may give as its ARN
func trafficUserID(u types.TrafficDistributionGroupUserSummary) string {
	id := aws.ToString(u.UserId)
	return id[strings.LastIndex(id, "/")+1:]
}

// listTrafficUsers lists the IDs of the group id's agents
func listTrafficUsers(ctx context.Context, svc ConnectAPI, id *string) ([]string, error) {
	var all []string
	err := eachPage(ctx, connect.NewListTrafficDistributionGroupUsersPaginator(svc,
		&connect.ListTrafficDistributionGroupUsersInput{TrafficDistributionGroupId: id},
	), func(o *connect.ListTrafficDistributionGroupUsersOutput) {
		for _, u := range o.TrafficDistributionGroupUserSummaryList {
			all = append(all, trafficUserID(u))
		}
	})
	return all, err
}

// errNotAdded is an agent who could be in the group, and who Connect didn't add: not one who's been deleted since
var errNotAdded = errors.New("not added to the group")

// restoreTrafficUsers gives the group id, named name, the agents backedUp, current being those it has. Connect changes a
// group's agents only in the Region the group was made in: elsewhere, a restore that would change them fails, saying
// which Region to run in.
func (cr *ConnectRestore) restoreTrafficUsers(ctx context.Context, svc ConnectAPI, name string, id *string, backedUp,
	current []string) error {
	lacks := func(list, in []string) bool {
		return slices.ContainsFunc(list, func(u string) bool { return !slices.Contains(in, u) })
	}
	if a, err := arn.Parse(aws.ToString(id)); err == nil && cr.Config.Region != "" && a.Region != cr.Config.Region &&
		(lacks(backedUp, current) || cr.RemoveExtras && lacks(current, backedUp)) {
		err := fmt.Errorf("could not restore the agents of traffic distribution group %q from %s: Connect changes them only "+
			"in %s, where the group was made: run the restore there too, with --region %s", name, cr.Config.Region, a.Region, a.Region)
		log.Printf("Warning: %v", err)
		return err
	}
	return restoreAssociations(cr, fmt.Sprintf("agent of traffic distribution group %q", name), backedUp, current,
		func() ([]string, error) { return listTrafficUsers(ctx, svc, id) },
		func(u string) string { return u },
		func(u string) error {
			_, err := svc.AssociateTrafficDistributionGroupUser(ctx, &connect.AssociateTrafficDistributionGroupUserInput{
				InstanceId: cr.ConnectInstanceId, TrafficDistributionGroupId: id, UserId: aws.String(u),
			})
			var gone *types.ResourceNotFoundException
			if err != nil && !errors.As(err, &gone) {
				return fmt.Errorf("%w: %w", errNotAdded, err)
			}
			return err
		},
		func(u string) error {
			_, err := svc.DisassociateTrafficDistributionGroupUser(ctx, &connect.DisassociateTrafficDistributionGroupUserInput{
				InstanceId: cr.ConnectInstanceId, TrafficDistributionGroupId: id, UserId: aws.String(u),
			})
			return err
		})
}

// update is the change that gives a group, whose distribution is now, the backed-up one d: nil when it has it already.
// What d doesn't hold is left as it is. Connect refuses a change with neither TelephonyConfig nor ChannelsConfig, so
// the whole distribution is sent, whatever differs. Only the default group (isDefault) takes the sign-in and channels
// ones. ChannelsConfig moves every channel the call doesn't name, so it's sent only when it differs, and only beside all
// the others: then it moves queued callbacks alone.
func (d *trafficDistribution) update(now *connect.GetTrafficDistributionOutput, isDefault bool) (*connect.UpdateTrafficDistributionInput, error) {
	in := &connect.UpdateTrafficDistributionInput{TelephonyConfig: now.TelephonyConfig, AgentConfig: now.AgentConfig}
	if isDefault {
		in.SignInConfig = now.SignInConfig
	}
	changed := false
	var regions [][]string // of each distribution restored
	if want := percentages(d.TelephonyConfig); len(want) > 0 {
		regions = append(regions, slices.Sorted(maps.Keys(want)))
		if !maps.Equal(want, percentages(now.TelephonyConfig)) {
			in.TelephonyConfig, changed = d.TelephonyConfig, true
		}
	}
	if want := agentPercentages(d.AgentConfig); len(want) > 0 {
		regions = append(regions, slices.Sorted(maps.Keys(want)))
		if !maps.Equal(want, agentPercentages(now.AgentConfig)) {
			in.AgentConfig, changed = d.AgentConfig, true
		}
	}
	if want := signInRegions(d.SignInConfig); isDefault && len(want) > 0 {
		regions = append(regions, slices.Sorted(maps.Keys(want)))
		if !maps.Equal(want, signInRegions(now.SignInConfig)) {
			in.SignInConfig, changed = d.SignInConfig, true
		}
	}
	if want := channelRegions(d.ChannelsConfig); isDefault && len(want) > 0 {
		regions = append(regions, slices.Sorted(maps.Keys(want)))
		if !maps.Equal(want, channelRegions(now.ChannelsConfig)) {
			in.ChannelsConfig, changed = d.ChannelsConfig, true
		}
	}
	// Another instance's group may be between other Regions, and calls can't be shared with one a group doesn't have
	has := slices.Sorted(maps.Keys(percentages(now.TelephonyConfig)))
	if len(has) == 0 {
		return nil, errors.New("no distribution of its calls in the answer from Connect, so which Regions it's between isn't known")
	}
	for _, r := range regions {
		if !slices.Equal(r, has) {
			return nil, fmt.Errorf("the backup's distribution is between %s, and the group's between %s",
				strings.Join(r, " and "), strings.Join(has, " and "))
		}
	}
	if !changed {
		return nil, nil
	}
	if in.ChannelsConfig != nil && (in.AgentConfig == nil || in.SignInConfig == nil) {
		return nil, errors.New("its queued callbacks can't be moved alone: neither the backup nor Connect gives its " +
			"distribution of agents or of sign-ins, which would move with them")
	}
	return in, nil
}

// percentages is each Region's share of the calls
func percentages(c *types.TelephonyConfig) map[string]int32 {
	if c == nil {
		return nil
	}
	return shares(c.Distributions)
}

// agentPercentages is each Region's share of the agents
func agentPercentages(c *types.AgentConfig) map[string]int32 {
	if c == nil {
		return nil
	}
	return shares(c.Distributions)
}

func shares(list []types.Distribution) map[string]int32 {
	m := map[string]int32{}
	for _, d := range list {
		m[aws.ToString(d.Region)] = d.Percentage
	}
	return m
}

// signInRegions is whether agents sign in through each Region
func signInRegions(c *types.SignInConfig) map[string]bool {
	m := map[string]bool{}
	if c != nil {
		for _, d := range c.Distributions {
			m[aws.ToString(d.Region)] = d.Enabled
		}
	}
	return m
}

// channelRegions is whether each Region dials queued callbacks
func channelRegions(c *types.ChannelsConfig) map[string]bool {
	m := map[string]bool{}
	if c != nil {
		for _, d := range c.Distributions {
			m[aws.ToString(d.Region)] = d.Enabled
		}
	}
	return m
}

// leaveTraffic says, when the backup has traffic distribution groups, that a whole-backup restore leaves them alone:
// it's often run after a failover, and would move calls and agents back to the Region they were moved from
func (cr *ConnectRestore) leaveTraffic(ctx context.Context, m *mapper) error {
	files, err := m.files(ctx, joinSource(m.root, string(TrafficDistributionGroups)))
	if err != nil {
		return fmt.Errorf("could not list the backup's %s: %w", TrafficDistributionGroups, err)
	}
	if len(files) > 0 {
		m.say("Skipped %s: not restored by --all, as that would move live calls and agents between Regions (restore each "+
			"file with --type %s)", TrafficDistributionGroups, TrafficDistributionGroups)
	}
	return nil
}
