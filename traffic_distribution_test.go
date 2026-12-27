package connect_backup

import (
	"bytes"
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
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

// goldenTraffic is the golden backup's file of the traffic distribution group id
func goldenTraffic(id string) string {
	return filepath.Join(goldenBackup, string(TrafficDistributionGroups), id+jsonExtn)
}

// trafficBackup writes a backup holding b, and the golden users, and returns b's file
func trafficBackup(t *testing.T, b trafficDistributionGroupBackup) string {
	t.Helper()
	base := t.TempDir()
	w := &FileWriter{BasePath: base}
	if err := w.init(testInstanceID); err != nil {
		t.Fatal(err)
	}
	if err := w.write(b); err != nil {
		t.Fatal(err)
	}
	user, err := os.ReadFile(filepath.Join(goldenBackup, "users", "example.user.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, testInstanceID, "users", "example.user.json"), user, 0o600); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(base, testInstanceID, string(TrafficDistributionGroups), *b.TrafficDistributionGroup.Id+jsonExtn)
}

// restoreTraffic restores the group's file source into the fake dst
func restoreTraffic(dst ConnectAPI, source string, edit func(*ConnectRestore)) error {
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Element: TrafficDistributionGroups,
		Source: source, ConnectSvc: dst}
	if edit != nil {
		edit(&cr)
	}
	return cr.Restore(context.Background())
}

// TestRestoreTrafficDistributionUnchanged checks a group that is as backed up is left alone
func TestRestoreTrafficDistributionUnchanged(t *testing.T) {
	for _, id := range []string{testDefaultTDGID, testTDGID} {
		dst := &fakeConnect{}
		if err := restoreTraffic(dst, goldenTraffic(id), nil); err != nil {
			t.Fatal(err)
		}
		checkCalls(t, id, dst.calls, nil)
	}
}

// TestRestoreTrafficDistributionUpdate checks what's sent for each difference: always the calls' distribution, which
// Connect requires, with the agents' and, for the default group, the sign-ins' beside it, and the callbacks' only when
// it differs. What the backup leaves out keeps the group's own.
func TestRestoreTrafficDistributionUpdate(t *testing.T) {
	now := testDistribution(100, 60, true, true)
	partial := testDistribution(100, 60, true, false)
	partial.AgentConfig, partial.SignInConfig = nil, nil
	noChannels := testDistribution(0, 60, true, false)
	noChannels.ChannelsConfig = nil
	for _, tt := range []struct {
		name      string
		backedUp  *trafficDistribution
		isDefault bool
		want      *trafficDistribution // nil for no call
	}{
		{"the calls, default group", testDistribution(0, 60, true, true), true, noChannels},
		{"the agents alone", testDistribution(100, 0, true, true), true,
			&trafficDistribution{TelephonyConfig: now.TelephonyConfig, SignInConfig: now.SignInConfig,
				AgentConfig: testDistribution(0, 0, true, true).AgentConfig}},
		{"the callbacks alone, the others missing from the backup", partial, true,
			&trafficDistribution{TelephonyConfig: now.TelephonyConfig, SignInConfig: now.SignInConfig,
				AgentConfig: now.AgentConfig, ChannelsConfig: partial.ChannelsConfig}},
		{"no channels in the backup", noChannels, true, noChannels},
		{"sign-ins and callbacks, not the default group", testDistribution(100, 60, false, false), false, nil},
		{"nothing in the backup", &trafficDistribution{}, true, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			in, err := tt.backedUp.update(&connect.GetTrafficDistributionOutput{AgentConfig: now.AgentConfig,
				ChannelsConfig: now.ChannelsConfig, SignInConfig: now.SignInConfig, TelephonyConfig: now.TelephonyConfig}, tt.isDefault)
			if err != nil {
				t.Fatal(err)
			}
			var want *connect.UpdateTrafficDistributionInput
			if tt.want != nil {
				want = &connect.UpdateTrafficDistributionInput{AgentConfig: tt.want.AgentConfig, ChannelsConfig: tt.want.ChannelsConfig,
					SignInConfig: tt.want.SignInConfig, TelephonyConfig: tt.want.TelephonyConfig}
			}
			if !reflect.DeepEqual(in, want) {
				t.Errorf("update\ngot:  %s\nwant: %s", dump(reflect.ValueOf(in)), dump(reflect.ValueOf(want)))
			}
		})
	}
}

// TestRestoreTrafficDistributionUpdateRefused checks a change is refused where its Regions can't be checked, and where
// the callbacks' distribution would move the agents or the sign-ins too
func TestRestoreTrafficDistributionUpdateRefused(t *testing.T) {
	now := testDistribution(100, 60, true, true)
	callbacks := &trafficDistribution{ChannelsConfig: testDistribution(100, 60, true, false).ChannelsConfig}
	for name, g := range map[string]*connect.GetTrafficDistributionOutput{
		"no calls":    {AgentConfig: now.AgentConfig, ChannelsConfig: now.ChannelsConfig, SignInConfig: now.SignInConfig},
		"no agents":   {TelephonyConfig: now.TelephonyConfig, ChannelsConfig: now.ChannelsConfig, SignInConfig: now.SignInConfig},
		"no sign-ins": {TelephonyConfig: now.TelephonyConfig, ChannelsConfig: now.ChannelsConfig, AgentConfig: now.AgentConfig},
	} {
		if in, err := callbacks.update(g, true); err == nil {
			t.Errorf("%s: update = %s, want an error", name, dump(reflect.ValueOf(in)))
		}
	}
}

// TestRestoreTrafficDistributionUpdateFails checks Connect refusing the distribution fails the restore
func TestRestoreTrafficDistributionUpdateFails(t *testing.T) {
	refused := errors.New("fake: refused")
	dst := &fakeConnect{traffic: fakeTraffic{distribution: testDistribution(0, 0, true, true)},
		errs: map[string]error{"UpdateTrafficDistribution": refused}}
	if err := restoreTraffic(dst, goldenTraffic(testTDGID), nil); !errors.Is(err, refused) {
		t.Errorf("restore = %v, want %v", err, refused)
	}
}

// TestRestoreTrafficDistributionUsers checks an agent the group lacks is associated and one added since is kept, or with
// --remove-extras disassociated; that an agent given as an ARN is matched by its ID; and that without a list of agents
// in the backup they're left alone, with a warning
func TestRestoreTrafficDistributionUsers(t *testing.T) {
	const extra = "00000000-0000-0000-0000-0000000000d9"
	in, id := aws.String(testInstanceID), aws.String(testTDGArnPrefix+testTDGID)
	for _, removeExtras := range []bool{false, true} {
		logged := captureLog(t)
		dst := &fakeConnect{traffic: fakeTraffic{users: []string{testInstanceArn + "/agent/" + testUserID, extra}}}
		if err := restoreTraffic(dst, goldenTraffic(testTDGID), func(cr *ConnectRestore) { cr.RemoveExtras = removeExtras }); err != nil {
			t.Fatal(err)
		}
		want := []interface{}{&connect.AssociateTrafficDistributionGroupUserInput{InstanceId: in,
			TrafficDistributionGroupId: id, UserId: aws.String(testTDGUserID)}}
		if removeExtras {
			want = append(want, &connect.DisassociateTrafficDistributionGroupUserInput{InstanceId: in,
				TrafficDistributionGroupId: id, UserId: aws.String(extra)})
		} else if !strings.Contains(logged.String(), extra) {
			t.Errorf("log %q doesn't say %s was kept", logged, extra)
		}
		checkCalls(t, "agents", dst.calls, want)
	}

	logged := captureLog(t)
	dst := &fakeConnect{}
	source := trafficBackup(t, trafficDistributionGroupBackup{TrafficDistributionGroup: &testTrafficGroups()[1],
		TrafficDistribution: testDistribution(100, 60, true, true)})
	if err := restoreTraffic(dst, source, func(cr *ConnectRestore) { cr.RemoveExtras = true }); err != nil {
		t.Fatal(err)
	}
	checkCalls(t, "no list of agents", dst.calls, nil)
	if !strings.Contains(logged.String(), "the backup doesn't have its agents") {
		t.Errorf("log %q doesn't say the agents were left alone", logged)
	}
}

// TestRestoreTrafficDistributionUserFails checks an agent that can't be associated, a conflict included, is an error, and
// that no calls move and no extra is taken out then: the group is left, but where the agent is gone, whom no restore could add
func TestRestoreTrafficDistributionUserFails(t *testing.T) {
	for _, tt := range []struct {
		refusal error
		calls   int
	}{{&types.ResourceNotFoundException{Message: aws.String("fake: no such user")}, 3},
		{&types.ResourceConflictException{Message: aws.String("fake: conflict")}, 1},
		{&types.ThrottlingException{Message: aws.String("fake: slow down")}, 1}} {
		captureLog(t)
		dst := &fakeConnect{traffic: fakeTraffic{users: []string{testUserID, "00000000-0000-0000-0000-0000000000d9"}, distribution: testDistribution(0, 0, true, true)},
			errs: map[string]error{"AssociateTrafficDistributionGroupUser": tt.refusal}}
		err := restoreTraffic(dst, goldenTraffic(testTDGID), func(cr *ConnectRestore) { cr.RemoveExtras = true })
		if err == nil || !strings.Contains(err.Error(), testTDGUserID) {
			t.Errorf("%T: restore = %v, want an error naming the agent", tt.refusal, err)
		}
		if n := len(dst.calls); n != tt.calls {
			t.Errorf("%T: calls %s, want %d: the associate, and the extra agent's removal and the update only for an agent who's gone", tt.refusal,
				describeCalls(dst.calls), tt.calls)
		}
	}
}

// TestRestoreTrafficDistributionFromReplica checks a restore in the replica's Region restores the distribution, by the
// group's ARN, and says the agents, which Connect changes only in the group's Region, need a restore there; and that it
// warns when the backup sends the Region it runs in no calls
func TestRestoreTrafficDistributionFromReplica(t *testing.T) {
	inWest := func(cr *ConnectRestore) { cr.Config = aws.Config{Region: trafficWest} }
	logged := captureLog(t)
	dst := &fakeConnect{traffic: fakeTraffic{users: []string{testUserID}, distribution: testDistribution(0, 0, true, true)}}
	err := restoreTraffic(dst, goldenTraffic(testTDGID), inWest)
	if err == nil || !strings.Contains(err.Error(), "--region us-east-1") {
		t.Errorf("restore = %v, want an error giving the group's Region", err)
	}
	want := testDistribution(100, 60, true, true)
	checkCalls(t, "from the replica", dst.calls, []interface{}{&connect.UpdateTrafficDistributionInput{
		Id: aws.String(testTDGArnPrefix + testTDGID), AgentConfig: want.AgentConfig, TelephonyConfig: want.TelephonyConfig}})
	if !strings.Contains(logged.String(), "sends no calls to us-west-2") {
		t.Errorf("log %q has no warning of the Region", logged)
	}

	// Agents that needn't change are no failure there, an extra that's kept included
	dst = &fakeConnect{traffic: fakeTraffic{users: []string{testUserID, testTDGUserID, "00000000-0000-0000-0000-0000000000d9"}}}
	if err := restoreTraffic(dst, goldenTraffic(testTDGID), inWest); err != nil {
		t.Error(err)
	}
	checkCalls(t, "nothing to change", dst.calls, nil)

	// With --remove-extras that extra would have to go
	if err := restoreTraffic(dst, goldenTraffic(testTDGID), func(cr *ConnectRestore) { inWest(cr); cr.RemoveExtras = true }); err == nil ||
		!strings.Contains(err.Error(), "--region us-east-1") {
		t.Errorf("with --remove-extras, restore = %v, want an error giving the group's Region", err)
	}
	checkCalls(t, "an extra to remove", dst.calls, nil)

	// The group's own Region, which the backup sends the calls to
	logged = captureLog(t)
	dst = &fakeConnect{traffic: fakeTraffic{distribution: testDistribution(0, 0, true, true)}}
	if err := restoreTraffic(dst, goldenTraffic(testTDGID), func(cr *ConnectRestore) { cr.Config = aws.Config{Region: "us-east-1"} }); err != nil {
		t.Error(err)
	}
	if len(dst.calls) != 1 || strings.Contains(logged.String(), "sends no calls to") {
		t.Errorf("calls %s, log %q, want the update and no warning of the Region", describeCalls(dst.calls), logged)
	}
}

// TestRestoreTrafficDistributionRefused checks what's refused before anything changes
func TestRestoreTrafficDistributionRefused(t *testing.T) {
	twins := testTrafficGroups()
	twins[0].Name, twins[0].IsDefault = twins[1].Name, false
	twins[0].Id, twins[1].Id = aws.String("00000000-0000-0000-0000-0000000000e0"), aws.String("00000000-0000-0000-0000-0000000000e1")
	elsewhere := testDistribution(0, 0, true, true)
	elsewhere.TelephonyConfig = &types.TelephonyConfig{Distributions: []types.Distribution{
		{Percentage: 100, Region: aws.String("eu-west-2")}, {Region: aws.String("eu-central-1")}}}
	for _, tt := range []struct {
		name, id string
		dst      *fakeConnect
		edit     func(*ConnectRestore)
		want     string
		unmapped bool
	}{
		{"--create", testTDGID, &fakeConnect{}, func(cr *ConnectRestore) { cr.NewName = "example-copy" }, "--create", false},
		{"no such group", testTDGID, &fakeConnect{traffic: fakeTraffic{groups: testTrafficGroups()[:1]}}, nil, "never makes one", true},
		{"no groups", testDefaultTDGID, &fakeConnect{traffic: fakeTraffic{noGroups: true}}, nil, "no default", true},
		{"two of the name", testTDGID, &fakeConnect{traffic: fakeTraffic{groups: twins}}, nil, "2 of", true},
		{"other Regions", testDefaultTDGID, &fakeConnect{traffic: fakeTraffic{distribution: elsewhere}}, nil, "eu-central-1 and eu-west-2", false},
		{"list refused", testTDGID, &fakeConnect{errs: map[string]error{"ListTrafficDistributionGroups": errors.New("fake: refused")}},
			nil, "fake: refused", false},
		{"distribution refused", testTDGID, &fakeConnect{errs: map[string]error{"GetTrafficDistribution": errors.New("fake: refused")}},
			nil, "fake: refused", false},
		{"agents refused", testTDGID, &fakeConnect{errs: map[string]error{"ListTrafficDistributionGroupUsers": errors.New("fake: refused")},
			traffic: fakeTraffic{distribution: testDistribution(0, 0, true, true)}}, nil, "fake: refused", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := restoreTraffic(tt.dst, goldenTraffic(tt.id), tt.edit)
			if err == nil || !strings.Contains(err.Error(), tt.want) || errors.Is(err, ErrUnmapped) != tt.unmapped {
				t.Errorf("restore = %v, want an error with %q, ErrUnmapped %v", err, tt.want, tt.unmapped)
			}
			checkCalls(t, tt.name, tt.dst.calls, nil)
		})
	}

	groups := testTrafficGroups()
	groups[1].Status = types.TrafficDistributionGroupStatusUpdateInProgress
	dst := &fakeConnect{traffic: fakeTraffic{groups: groups, distribution: testDistribution(0, 0, true, true)}}
	if err := restoreTraffic(dst, goldenTraffic(testTDGID), nil); err == nil || !strings.Contains(err.Error(), "UPDATE_IN_PROGRESS") {
		t.Errorf("restore of a group being updated = %v, want its status", err)
	}
	checkCalls(t, "a group being updated", dst.calls, nil)

	source := filepath.Join(t.TempDir(), "x.json")
	if err := os.WriteFile(source, []byte(`{"TrafficDistributionGroup":{"Name":"example-group"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := restoreTraffic(&fakeConnect{}, source, nil); err == nil {
		t.Error("a file with no distribution restored")
	}
}

// TestRestoreTrafficDistributionGroupMadeAgain checks a group made again since the backup, so with a new ID, is matched
// by its name, and the default group by being the default
func TestRestoreTrafficDistributionGroupMadeAgain(t *testing.T) {
	groups := testTrafficGroups()
	for i, id := range []string{"00000000-0000-0000-0000-0000000000e0", "00000000-0000-0000-0000-0000000000e1"} {
		groups[i].Id, groups[i].Arn = aws.String(id), aws.String(testTDGArnPrefix+id)
	}
	groups[0].Name = aws.String("another-default-group")
	for i, id := range []string{testDefaultTDGID, testTDGID} {
		captureLog(t)
		dst := &fakeConnect{traffic: fakeTraffic{groups: groups, distribution: testDistribution(0, 0, true, true)}}
		if err := restoreTraffic(dst, goldenTraffic(id), nil); err != nil {
			t.Fatal(err)
		}
		if len(dst.calls) != 1 {
			t.Fatalf("calls %s, want the update", describeCalls(dst.calls))
		}
		if in, ok := dst.calls[0].(*connect.UpdateTrafficDistributionInput); !ok || aws.ToString(in.Id) != *groups[i].Arn {
			t.Errorf("calls %s, want an update of %s", describeCalls(dst.calls), *groups[i].Arn)
		}
	}
}

// trafficTarget is another instance with a group of the backup's name, whose agents are the target's own
type trafficTarget struct {
	*fakeTarget
	source *fakeConnect // answers the group's reads
}

func (f trafficTarget) ListTrafficDistributionGroups(_ context.Context, in *connect.ListTrafficDistributionGroupsInput, _ ...func(*connect.Options)) (*connect.ListTrafficDistributionGroupsOutput, error) {
	if aws.ToString(in.InstanceId) != targetInstanceID {
		return nil, errors.New("fake: not the target's groups")
	}
	g := f.source.traffic.groups[0]
	return &connect.ListTrafficDistributionGroupsOutput{TrafficDistributionGroupSummaryList: []types.TrafficDistributionGroupSummary{
		{Arn: g.Arn, Id: g.Id, Name: g.Name, Status: g.Status}}}, nil
}

func (f trafficTarget) GetTrafficDistribution(ctx context.Context, in *connect.GetTrafficDistributionInput, _ ...func(*connect.Options)) (*connect.GetTrafficDistributionOutput, error) {
	return f.source.GetTrafficDistribution(ctx, in)
}

func (f trafficTarget) ListTrafficDistributionGroupUsers(context.Context, *connect.ListTrafficDistributionGroupUsersInput, ...func(*connect.Options)) (*connect.ListTrafficDistributionGroupUsersOutput, error) {
	return &connect.ListTrafficDistributionGroupUsersOutput{}, nil
}

func (f trafficTarget) AssociateTrafficDistributionGroupUser(ctx context.Context, in *connect.AssociateTrafficDistributionGroupUserInput, _ ...func(*connect.Options)) (*connect.AssociateTrafficDistributionGroupUserOutput, error) {
	return f.source.AssociateTrafficDistributionGroupUser(ctx, in)
}

func (f trafficTarget) UpdateTrafficDistribution(ctx context.Context, in *connect.UpdateTrafficDistributionInput, _ ...func(*connect.Options)) (*connect.UpdateTrafficDistributionOutput, error) {
	return f.source.UpdateTrafficDistribution(ctx, in)
}

// TestRestoreTrafficDistributionIntoAnotherInstance checks another instance's group is found by its name and its agents
// by their usernames, one it hasn't refusing the restore, and that it needs --into-another-instance. A dry run changes
// nothing, and prints the calls.
func TestRestoreTrafficDistributionIntoAnotherInstance(t *testing.T) {
	g := testTrafficGroups()[1]
	g.Id, g.Arn = aws.String(targetID(testTDGID)), aws.String(testTDGArnPrefix+targetID(testTDGID))
	source := trafficBackup(t, trafficDistributionGroupBackup{TrafficDistributionGroup: &testTrafficGroups()[1],
		TrafficDistribution: testDistribution(100, 60, true, true),
		Users:               []types.TrafficDistributionGroupUserSummary{{UserId: aws.String(testUserID)}}})
	restore := func(source string, edit func(*ConnectRestore)) (*fakeConnect, error) {
		captureLog(t)
		dst := &fakeConnect{traffic: fakeTraffic{groups: []types.TrafficDistributionGroup{g}, distribution: testDistribution(0, 0, true, true)}}
		return dst, restoreTraffic(trafficTarget{targetFrom(t, Users), dst}, source, func(cr *ConnectRestore) {
			cr.ConnectInstanceId, cr.IntoAnotherInstance = aws.String(targetInstanceID), true
			if edit != nil {
				edit(cr)
			}
		})
	}

	dst, err := restore(source, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := testDistribution(100, 60, true, true)
	checkCalls(t, "into another instance", dst.calls, []interface{}{
		&connect.AssociateTrafficDistributionGroupUserInput{InstanceId: aws.String(targetInstanceID),
			TrafficDistributionGroupId: g.Arn, UserId: aws.String(targetID(testUserID))},
		&connect.UpdateTrafficDistributionInput{Id: g.Arn, AgentConfig: want.AgentConfig, TelephonyConfig: want.TelephonyConfig},
	})

	var out bytes.Buffer
	if dst, err = restore(source, func(cr *ConnectRestore) { cr.DryRun, cr.Out = true, &out }); err != nil {
		t.Fatal(err)
	}
	checkCalls(t, "dry run", dst.calls, nil)
	for _, want := range []string{"target " + targetID(testTDGID), "would call AssociateTrafficDistributionGroupUser ",
		"would call UpdateTrafficDistribution "} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("dry run output has no %q:\n%s", want, out.String())
		}
	}

	if dst, err = restore(source, func(cr *ConnectRestore) { cr.IntoAnotherInstance = false }); !errors.Is(err, ErrOtherInstance) {
		t.Errorf("without the flag, restore = %v, want ErrOtherInstance", err)
	}
	checkCalls(t, "without the flag", dst.calls, nil)

	// The golden group has an agent the backup has no file for
	if dst, err = restore(goldenTraffic(testTDGID), nil); !errors.Is(err, ErrUnmapped) || !strings.Contains(err.Error(), testTDGUserID) {
		t.Errorf("with an agent of no known name, restore = %v, want ErrUnmapped naming it", err)
	}
	checkCalls(t, "an agent of no known name", dst.calls, nil)
}

// TestRestoreBackupLeavesTraffic checks restore --all leaves the groups alone, saying so once: the fake target has no
// call for them, and would panic
func TestRestoreBackupLeavesTraffic(t *testing.T) {
	logged := captureLog(t)
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: goldenBackup,
		ConnectSvc: targetFrom(t, append(slices.Clone(restorable), notRestorable...)...)}
	if err := cr.RestoreBackup(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(logged.String(), "Skipped traffic-distribution-groups: not restored by --all"); n != 1 {
		t.Errorf("the log says the groups are left alone %d times, want once:\n%s", n, logged)
	}
}
