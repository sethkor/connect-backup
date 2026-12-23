package connect_backup

import (
	"bytes"
	"errors"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

const (
	trafficFolder   = "traffic-distribution-groups/"
	crossRegionFile = "common/cross-region-routing.json"
)

// checkTraffic checks the backup under out holds every golden file but those under missing, and the groups' and
// cross-region routing's counts
func checkTraffic(t *testing.T, out string, counts *tally, missing []string, groupsFailed, groupsSkipped, routingSkipped int) {
	t.Helper()
	if got, want := listFiles(t, out), goldenWithout(t, missing...); !slices.Equal(got, want) {
		t.Errorf("files written\ngot:  %q\nwant: %q", got, want)
	}
	if f, s := counts.failed[TrafficDistributionGroups], counts.skipped[TrafficDistributionGroups]; f != groupsFailed || s != groupsSkipped {
		t.Errorf("groups: %d failed, %d skipped, want %d and %d", f, s, groupsFailed, groupsSkipped)
	}
	if s := counts.skipped[CrossRegionRouting]; s != routingSkipped {
		t.Errorf("cross-region routing: %d skipped, want %d", s, routingSkipped)
	}
}

// readTrafficFile reads one file of the backup under out into v
func readTrafficFile(t *testing.T, out, name string, v any) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(out, testInstanceID, filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	if err := decodeBackup(data, v); err != nil {
		t.Fatal(err)
	}
}

// TestBackupTrafficDistributionReadBack reads each group's file back: the groups of every page, the zeros of the
// distribution, and the users of every page. A group with no users has an empty list, not none.
func TestBackupTrafficDistributionReadBack(t *testing.T) {
	out, cb, err := backupFake(t, &fakeConnect{})
	if err != nil {
		t.Fatal(err)
	}
	groups := testTrafficGroups()
	if n := cb.tally.written[TrafficDistributionGroups]; n != len(groups) {
		t.Errorf("%d groups written, want %d", n, len(groups))
	}
	for i, wantUsers := range [][]string{{}, {testUserID, "00000000-0000-0000-0000-0000000000d2"}} {
		var got trafficDistributionGroupBackup
		readTrafficFile(t, out, trafficFolder+aws.ToString(groups[i].Id)+jsonExtn, &got)
		if got.TrafficDistributionGroup == nil || aws.ToString(got.TrafficDistributionGroup.Arn) != aws.ToString(groups[i].Arn) ||
			got.TrafficDistributionGroup.IsDefault != groups[i].IsDefault {
			t.Errorf("group %d read back as %+v", i, got.TrafficDistributionGroup)
		}
		if got.Users == nil {
			t.Errorf("group %d has no Users", i)
		}
		users := []string{}
		for _, u := range got.Users {
			users = append(users, aws.ToString(u.UserId))
		}
		if !slices.Equal(users, wantUsers) {
			t.Errorf("group %d's users = %q, want %q", i, users, wantUsers)
		}
		d := got.TrafficDistribution
		if d == nil || d.AgentConfig == nil || d.ChannelsConfig == nil || d.SignInConfig == nil || d.TelephonyConfig == nil || d.LastFailoverTime == nil {
			t.Fatalf("group %d's distribution is incomplete: %+v", i, d)
		}
		if a := d.AgentConfig.Distributions; len(a) != 2 || a[0].Percentage != 60 || a[1].Percentage != 40 {
			t.Errorf("group %d's agent distribution = %+v", i, a)
		}
		if c := d.TelephonyConfig.Distributions; len(c) != 2 || c[1].Percentage != 0 || aws.ToString(c[1].Region) != "us-west-2" {
			t.Errorf("group %d's telephony distribution = %+v", i, c)
		}
		if c := d.ChannelsConfig.Distributions; len(c) != 2 || !c[0].Enabled || c[1].Enabled || aws.ToString(c[1].Region) != "us-west-2" {
			t.Errorf("group %d's channels distribution = %+v", i, c)
		}
		if s := d.SignInConfig.Distributions; len(s) != 2 || !s[0].Enabled || s[1].Enabled {
			t.Errorf("group %d's sign-in distribution = %+v", i, s)
		}
	}
}

// TestBackupWithoutGlobalResiliency checks an instance with no groups, and one Connect refuses the list to, back up as
// they did before, and that nothing more is asked about them
func TestBackupWithoutGlobalResiliency(t *testing.T) {
	missing := []string{trafficFolder, crossRegionFile}
	// Any call after the list would fail the backup
	after := func() *fakeConnect {
		return &fakeConnect{errs: map[string]error{"DescribeTrafficDistributionGroup": errBoom, "GetTrafficDistribution": errBoom,
			"ListTrafficDistributionGroupUsers": errBoom, "GetCrossRegionRouting": errBoom}}
	}
	t.Run("no groups", func(t *testing.T) {
		src := after()
		src.traffic.noGroups = true
		out, cb, err := backupFake(t, src)
		if err != nil {
			t.Fatal(err)
		}
		checkTraffic(t, out, cb.tally, missing, 0, 0, 0)
	})
	t.Run("refused", func(t *testing.T) {
		src := after()
		src.errs["ListTrafficDistributionGroups"] = &types.InvalidRequestException{Message: aws.String("not available")}
		out, cb, err := backupFake(t, src)
		if err != nil {
			t.Fatal(err)
		}
		checkTraffic(t, out, cb.tally, missing, 0, 1, 0)
	})
	t.Run("denied, with no replica", func(t *testing.T) {
		src := after()
		src.traffic.notReplicated = true
		src.errs["ListTrafficDistributionGroups"] = &types.AccessDeniedException{Message: aws.String("example-role is not authorized")}
		var logs bytes.Buffer
		log.SetOutput(&logs)
		t.Cleanup(func() { log.SetOutput(os.Stderr) })
		out, cb, err := backupFake(t, src)
		if err != nil {
			t.Fatal(err)
		}
		checkTraffic(t, out, cb.tally, missing, 0, 1, 0)
		// The code, but not the message, which names the caller's account and role
		if l := logs.String(); !strings.Contains(l, "AccessDeniedException") || strings.Contains(l, "example-role") {
			t.Errorf("logged %q, want the error's code without its message", l)
		}
	})
}

// TestBackupTrafficDistributionDeniedNotDescribed checks the list denied is a failure when the instance can't be
// described, as it may have a replica
func TestBackupTrafficDistributionDeniedNotDescribed(t *testing.T) {
	src := &fakeConnect{traffic: fakeTraffic{notReplicated: true}, errs: map[string]error{"DescribeInstance": errBoom,
		"ListTrafficDistributionGroups": &types.AccessDeniedException{Message: aws.String("not authorized")}}}
	out, cb, err := backupFake(t, src)
	if !errors.As(err, new(*types.AccessDeniedException)) {
		t.Fatalf("Backup() = %v, want the denied call", err)
	}
	checkTraffic(t, out, cb.tally, []string{trafficFolder, crossRegionFile, "common/instance.json"}, 1, 0, 0)
}

// TestBackupTrafficDistributionDenied checks each call denied is a failure for an instance with a replica, never taken
// for one without the feature. Denied the users, each group is written without them, not with none.
func TestBackupTrafficDistributionDenied(t *testing.T) {
	denied := &types.AccessDeniedException{Message: aws.String("not authorized")}
	n := len(testTrafficGroups())
	for method, want := range map[string]struct {
		missing []string
		failed  int
	}{
		"ListTrafficDistributionGroups":     {[]string{trafficFolder, crossRegionFile}, 1},
		"DescribeTrafficDistributionGroup":  {[]string{trafficFolder}, n},
		"GetTrafficDistribution":            {[]string{trafficFolder}, n},
		"ListTrafficDistributionGroupUsers": {nil, n},
		"GetCrossRegionRouting":             {[]string{crossRegionFile}, 0},
	} {
		t.Run(method, func(t *testing.T) {
			out, cb, err := backupFake(t, failing(method, denied))
			if !errors.As(err, new(*types.AccessDeniedException)) {
				t.Fatalf("Backup() = %v, want the denied call", err)
			}
			checkTraffic(t, out, cb.tally, want.missing, want.failed, 0, 0)
			routing := 0
			if method == "GetCrossRegionRouting" {
				routing = 1
			}
			if n := cb.tally.failed[CrossRegionRouting]; n != routing {
				t.Errorf("cross-region routing: %d failed, want %d", n, routing)
			}
			if method == "ListTrafficDistributionGroupUsers" {
				var got trafficDistributionGroupBackup
				readTrafficFile(t, out, trafficFolder+testTDGID+jsonExtn, &got)
				if got.TrafficDistributionGroup == nil || got.TrafficDistribution == nil || got.Users != nil {
					t.Errorf("file holds %+v, want the group and its distribution without Users", got)
				}
			}
		})
	}
}

// TestBackupTrafficDistributionGroupDeleted checks a group deleted since it was listed is skipped, whichever call says
// so, and the backup goes on to the cross-region routing
func TestBackupTrafficDistributionGroupDeleted(t *testing.T) {
	gone := &types.ResourceNotFoundException{Message: aws.String("not found")}
	for _, method := range []string{"DescribeTrafficDistributionGroup", "GetTrafficDistribution", "ListTrafficDistributionGroupUsers"} {
		t.Run(method, func(t *testing.T) {
			out, cb, err := backupFake(t, failing(method, gone))
			if err != nil {
				t.Fatalf("Backup() = %v, want nil: the groups are skipped", err)
			}
			checkTraffic(t, out, cb.tally, []string{trafficFolder}, 0, len(testTrafficGroups()), 0)
		})
	}
}

// TestBackupTrafficDistributionGroupNotActive checks a group that isn't ACTIVE is skipped without asking for its
// distribution, which Connect gives only for one that is
func TestBackupTrafficDistributionGroupNotActive(t *testing.T) {
	src := failing("GetTrafficDistribution", errBoom)
	src.traffic.status = types.TrafficDistributionGroupStatusCreationFailed
	out, cb, err := backupFake(t, src)
	if err != nil {
		t.Fatal(err)
	}
	checkTraffic(t, out, cb.tally, []string{trafficFolder}, 0, len(testTrafficGroups()), 0)
}

// TestBackupTrafficDistributionGroupRefused checks a group whose distribution Connect refuses is skipped when it has left
// ACTIVE since it was described, and is a failure when it's still ACTIVE
func TestBackupTrafficDistributionGroupRefused(t *testing.T) {
	refused := &types.InvalidRequestException{Message: aws.String("the group isn't active")}
	n := len(testTrafficGroups())

	src := failing("GetTrafficDistribution", refused)
	src.traffic.laterStatus = types.TrafficDistributionGroupStatusUpdateInProgress
	out, cb, err := backupFake(t, src)
	if err != nil {
		t.Errorf("left ACTIVE: Backup() = %v, want nil: the groups are skipped", err)
	}
	checkTraffic(t, out, cb.tally, []string{trafficFolder}, 0, n, 0)

	out, cb, err = backupFake(t, failing("GetTrafficDistribution", refused))
	if !errors.As(err, new(*types.InvalidRequestException)) {
		t.Errorf("still ACTIVE: Backup() = %v, want the refusal", err)
	}
	checkTraffic(t, out, cb.tally, []string{trafficFolder}, n, 0, 0)
}

// TestBackupTrafficDistributionLaterPageRefused checks the list refused after its first page is a failure: the instance
// has groups, so it isn't one without the feature
func TestBackupTrafficDistributionLaterPageRefused(t *testing.T) {
	refused := &types.InvalidRequestException{Message: aws.String("bad token")}
	out, cb, err := backupFake(t, &fakeConnect{traffic: fakeTraffic{laterPageErr: refused}})
	if !errors.As(err, new(*types.InvalidRequestException)) {
		t.Errorf("Backup() = %v, want the refusal", err)
	}
	checkTraffic(t, out, cb.tally, []string{trafficFolder, crossRegionFile}, 1, 0, 0)
}

// TestBackupTrafficDistributionGroupNoAnswer checks a describe that answers without a group is a failure
func TestBackupTrafficDistributionGroupNoAnswer(t *testing.T) {
	out, cb, err := backupFake(t, &fakeConnect{traffic: fakeTraffic{noGroupInAnswer: true}})
	if err == nil || !strings.Contains(err.Error(), "no traffic distribution group in the answer") {
		t.Fatalf("Backup() = %v, want no group in the answer", err)
	}
	checkTraffic(t, out, cb.tally, []string{trafficFolder}, len(testTrafficGroups()), 0, 0)
}

// TestBackupCrossRegionRouting checks routing that's on everywhere is written as an empty list, and an instance without
// global routing, which Connect refuses or finds nothing for, is skipped with its groups still backed up
func TestBackupCrossRegionRouting(t *testing.T) {
	out, _, err := backupFake(t, &fakeConnect{traffic: fakeTraffic{noIsolatedRegions: true}})
	if err != nil {
		t.Fatal(err)
	}
	var got crossRegionRouting
	readTrafficFile(t, out, crossRegionFile, &got)
	if got.IsolatedRegions == nil || len(got.IsolatedRegions) != 0 {
		t.Errorf("isolated Regions = %#v, want an empty list", got.IsolatedRegions)
	}

	for name, refused := range map[string]error{
		"refused":   &types.InvalidRequestException{Message: aws.String("not available")},
		"not found": &types.ResourceNotFoundException{Message: aws.String("not found")},
	} {
		t.Run(name, func(t *testing.T) {
			out, cb, err := backupFake(t, failing("GetCrossRegionRouting", refused))
			if err != nil {
				t.Fatal(err)
			}
			checkTraffic(t, out, cb.tally, []string{crossRegionFile}, 0, 0, 1)
		})
	}
}
