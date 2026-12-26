package connect_backup

import (
	"context"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

const (
	testDefaultTDGID = "00000000-0000-0000-0000-0000000000d0"
	testTDGID        = "00000000-0000-0000-0000-0000000000d1"
	testTDGUserID    = "00000000-0000-0000-0000-0000000000d2"
	testTDGArnPrefix = "arn:aws:connect:us-east-1:000000000000:traffic-distribution-group/"
)

// fakeTraffic is how the fake's Global Resiliency differs from the default, which has testTrafficGroups and one
// isolated Region
type fakeTraffic struct {
	// notReplicated makes DescribeInstance answer without the replication it gives for an instance with a replica
	notReplicated bool
	// noGroups makes ListTrafficDistributionGroups answer with none, as for an instance with no replica
	noGroups bool
	// noGroupInAnswer makes DescribeTrafficDistributionGroup answer without one
	noGroupInAnswer bool
	// status, when set, is every group's status in place of ACTIVE
	status types.TrafficDistributionGroupStatus
	// laterStatus, when set, is each group's status from its second describe on, and describes counts them by ARN
	laterStatus types.TrafficDistributionGroupStatus
	describes   map[string]int
	// laterPageErr, when set, is the group list's answer after its first page
	laterPageErr error
	// noIsolatedRegions makes GetCrossRegionRouting answer with no Regions
	noIsolatedRegions bool
	// groups, when set, are the groups listed in place of testTrafficGroups, one to a page
	groups []types.TrafficDistributionGroup
	// distribution, when set, is every group's in place of the default, and users the non-default groups' agents, by ID
	// or ARN
	distribution *trafficDistribution
	users        []string
}

// trafficWest is the replica's Region, in the fake's distribution and the golden backup's
const trafficWest = "us-west-2"

// testDistribution is a whole distribution between us-east-1, given its shares of the calls and agents and whether it
// takes sign-ins and callbacks, and us-west-2, given the rest
func testDistribution(calls, agents int32, signIn, channels bool) *trafficDistribution {
	east, west := aws.String("us-east-1"), aws.String(trafficWest)
	return &trafficDistribution{
		AgentConfig:     &types.AgentConfig{Distributions: []types.Distribution{{Percentage: agents, Region: east}, {Percentage: 100 - agents, Region: west}}},
		ChannelsConfig:  &types.ChannelsConfig{Distributions: []types.ChannelsDistribution{{Enabled: channels, Region: east}, {Enabled: !channels, Region: west}}},
		SignInConfig:    &types.SignInConfig{Distributions: []types.SignInDistribution{{Enabled: signIn, Region: east}, {Enabled: !signIn, Region: west}}},
		TelephonyConfig: &types.TelephonyConfig{Distributions: []types.Distribution{{Percentage: calls, Region: east}, {Percentage: 100 - calls, Region: west}}},
	}
}

// trafficGroups are the groups the fake lists
func (f *fakeConnect) trafficGroups() []types.TrafficDistributionGroup {
	if f.traffic.groups != nil {
		return f.traffic.groups
	}
	return testTrafficGroups()
}

// testTrafficGroups are the instance's groups: the default one its replication made, and one more
func testTrafficGroups() []types.TrafficDistributionGroup {
	return []types.TrafficDistributionGroup{
		{
			Arn: aws.String(testTDGArnPrefix + testDefaultTDGID), Id: aws.String(testDefaultTDGID),
			InstanceArn: aws.String(testInstanceArn), IsDefault: true, Name: aws.String("example-default-group"),
			Status: types.TrafficDistributionGroupStatusActive,
		},
		{
			Arn: aws.String(testTDGArnPrefix + testTDGID), Description: aws.String("example group description"),
			Id: aws.String(testTDGID), InstanceArn: aws.String(testInstanceArn), Name: aws.String("example-group"),
			Status: types.TrafficDistributionGroupStatusActive, Tags: map[string]string{"team": "example"},
		},
	}
}

// ListTrafficDistributionGroups lists the groups one to a page, so the backup must follow NextToken
func (f *fakeConnect) ListTrafficDistributionGroups(_ context.Context, in *connect.ListTrafficDistributionGroupsInput, _ ...func(*connect.Options)) (*connect.ListTrafficDistributionGroupsOutput, error) {
	if err := f.errs["ListTrafficDistributionGroups"]; err != nil {
		return nil, err
	}
	// Without the instance's ID, Connect lists every instance's groups
	if f.traffic.noGroups || aws.ToString(in.InstanceId) != testInstanceID {
		return &connect.ListTrafficDistributionGroupsOutput{}, nil
	}
	if f.traffic.laterPageErr != nil && in.NextToken != nil {
		return nil, f.traffic.laterPageErr
	}
	var pages [][]types.TrafficDistributionGroupSummary
	for _, g := range f.trafficGroups() {
		pages = append(pages, []types.TrafficDistributionGroupSummary{{Arn: g.Arn, Id: g.Id, InstanceArn: g.InstanceArn,
			IsDefault: g.IsDefault, Name: g.Name, Status: g.Status}})
	}
	page, next, err := pageOf(pages, in.NextToken)
	if err != nil {
		return nil, err
	}
	return &connect.ListTrafficDistributionGroupsOutput{TrafficDistributionGroupSummaryList: page, NextToken: next}, nil
}

// trafficGroup is the group whose ARN is id. An ID isn't found, as in the replica's Region.
func (f *fakeConnect) trafficGroup(id *string) (types.TrafficDistributionGroup, error) {
	for _, g := range f.trafficGroups() {
		if aws.ToString(g.Arn) == aws.ToString(id) {
			return g, nil
		}
	}
	return types.TrafficDistributionGroup{}, &types.ResourceNotFoundException{
		Message: aws.String("fake: no traffic distribution group with that ARN")}
}

func (f *fakeConnect) DescribeTrafficDistributionGroup(_ context.Context, in *connect.DescribeTrafficDistributionGroupInput, _ ...func(*connect.Options)) (*connect.DescribeTrafficDistributionGroupOutput, error) {
	if err := f.errs["DescribeTrafficDistributionGroup"]; err != nil {
		return nil, err
	}
	if f.traffic.noGroupInAnswer {
		return &connect.DescribeTrafficDistributionGroupOutput{}, nil
	}
	g, err := f.trafficGroup(in.TrafficDistributionGroupId)
	if err != nil {
		return nil, err
	}
	if f.traffic.status != "" {
		g.Status = f.traffic.status
	}
	if f.traffic.describes == nil {
		f.traffic.describes = map[string]int{}
	}
	f.traffic.describes[*g.Arn]++
	if f.traffic.laterStatus != "" && f.traffic.describes[*g.Arn] > 1 {
		g.Status = f.traffic.laterStatus
	}
	return &connect.DescribeTrafficDistributionGroupOutput{TrafficDistributionGroup: &g}, nil
}

// GetTrafficDistribution gives every group the same distribution
func (f *fakeConnect) GetTrafficDistribution(_ context.Context, in *connect.GetTrafficDistributionInput, _ ...func(*connect.Options)) (*connect.GetTrafficDistributionOutput, error) {
	if err := f.errs["GetTrafficDistribution"]; err != nil {
		return nil, err
	}
	g, err := f.trafficGroup(in.Id)
	if err != nil {
		return nil, err
	}
	if d := f.traffic.distribution; d != nil {
		return &connect.GetTrafficDistributionOutput{AgentConfig: d.AgentConfig, Arn: g.Arn, ChannelsConfig: d.ChannelsConfig,
			Id: g.Id, SignInConfig: d.SignInConfig, TelephonyConfig: d.TelephonyConfig}, nil
	}
	east, west := aws.String("us-east-1"), aws.String("us-west-2")
	return &connect.GetTrafficDistributionOutput{
		AgentConfig:      &types.AgentConfig{Distributions: []types.Distribution{{Percentage: 60, Region: east}, {Percentage: 40, Region: west}}},
		Arn:              g.Arn,
		ChannelsConfig:   &types.ChannelsConfig{Distributions: []types.ChannelsDistribution{{Enabled: true, Region: east}, {Region: west}}},
		Id:               g.Id,
		LastFailoverTime: aws.Time(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
		SignInConfig:     &types.SignInConfig{Distributions: []types.SignInDistribution{{Enabled: true, Region: east}, {Region: west}}},
		TelephonyConfig:  &types.TelephonyConfig{Distributions: []types.Distribution{{Percentage: 100, Region: east}, {Region: west}}},
	}, nil
}

// ListTrafficDistributionGroupUsers gives the default group no users and the other two, one to a page
func (f *fakeConnect) ListTrafficDistributionGroupUsers(_ context.Context, in *connect.ListTrafficDistributionGroupUsersInput, _ ...func(*connect.Options)) (*connect.ListTrafficDistributionGroupUsersOutput, error) {
	if err := f.errs["ListTrafficDistributionGroupUsers"]; err != nil {
		return nil, err
	}
	g, err := f.trafficGroup(in.TrafficDistributionGroupId)
	if err != nil {
		return nil, err
	}
	if g.IsDefault {
		return &connect.ListTrafficDistributionGroupUsersOutput{}, nil
	}
	users := f.traffic.users
	if users == nil {
		users = []string{testUserID, testTDGUserID}
	}
	var pages [][]types.TrafficDistributionGroupUserSummary
	for _, u := range users {
		pages = append(pages, []types.TrafficDistributionGroupUserSummary{{UserId: aws.String(u)}})
	}
	page, next, err := pageOf(pages, in.NextToken)
	if err != nil {
		return nil, err
	}
	return &connect.ListTrafficDistributionGroupUsersOutput{TrafficDistributionGroupUserSummaryList: page, NextToken: next}, nil
}

func (f *fakeConnect) GetCrossRegionRouting(_ context.Context, in *connect.GetCrossRegionRoutingInput, _ ...func(*connect.Options)) (*connect.GetCrossRegionRoutingOutput, error) {
	if err := f.errs["GetCrossRegionRouting"]; err != nil {
		return nil, err
	}
	if aws.ToString(in.InstanceId) != testInstanceID {
		return nil, &types.ResourceNotFoundException{Message: aws.String("fake: no such instance")}
	}
	if f.traffic.noIsolatedRegions {
		return &connect.GetCrossRegionRoutingOutput{}, nil
	}
	return &connect.GetCrossRegionRoutingOutput{IsolatedRegions: []string{"us-west-2"}}, nil
}

func (f *fakeConnect) UpdateTrafficDistribution(_ context.Context, in *connect.UpdateTrafficDistributionInput, _ ...func(*connect.Options)) (*connect.UpdateTrafficDistributionOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.UpdateTrafficDistributionOutput{}, f.errs["UpdateTrafficDistribution"]
}

func (f *fakeConnect) AssociateTrafficDistributionGroupUser(_ context.Context, in *connect.AssociateTrafficDistributionGroupUserInput, _ ...func(*connect.Options)) (*connect.AssociateTrafficDistributionGroupUserOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.AssociateTrafficDistributionGroupUserOutput{}, f.errs["AssociateTrafficDistributionGroupUser"]
}

func (f *fakeConnect) DisassociateTrafficDistributionGroupUser(_ context.Context, in *connect.DisassociateTrafficDistributionGroupUserInput, _ ...func(*connect.Options)) (*connect.DisassociateTrafficDistributionGroupUserOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.DisassociateTrafficDistributionGroupUserOutput{}, f.errs["DisassociateTrafficDistributionGroupUser"]
}
