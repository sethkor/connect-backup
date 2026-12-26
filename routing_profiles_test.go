package connect_backup

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
)

// TestRestoreRoutingProfileRoundTrip backs a routing profile and its queues up to a folder and to S3, then restores
// each in place and as a new profile: the queues must be read from routing-profile-queues/ beside the profile and
// associated with the profile restored to (https://github.com/sethkor/connect-backup/issues/61). The profile's name
// has a "/", so its file name is escaped, and it has a LastModifiedTime, which the backup writes as epoch seconds.
func TestRestoreRoutingProfileRoundTrip(t *testing.T) {
	profile := &types.RoutingProfile{
		DefaultOutboundQueueId: aws.String(testQueueID),
		Description:            aws.String("example description"),
		LastModifiedTime:       aws.Time(time.Unix(1700000000, 0)),
		MediaConcurrencies: []types.MediaConcurrency{{
			Channel:     types.ChannelVoice,
			Concurrency: aws.Int32(1),
		}},
		Name:             aws.String("Sales/Support"),
		RoutingProfileId: aws.String(testProfileID),
	}
	backup := func(w Writer) {
		t.Helper()
		if err := w.init(testInstanceID); err != nil {
			t.Fatal(err)
		}
		cb := ConnectBackup{
			Svc:             &fakeConnect{routingProfile: profile},
			TheWriter:       w,
			ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
		}
		if err := cb.backupRoutingProfile(context.Background()); err != nil {
			t.Fatal(err)
		}
	}

	base := t.TempDir()
	backup(&FileWriter{BasePath: base})

	dest, err := url.Parse("s3://" + testBucket + "/prefix")
	if err != nil {
		t.Fatal(err)
	}
	s3Fake := newFakeS3()
	backup(&S3Writer{Destination: *dest, S3Client: s3Fake})

	sources := map[string]string{
		"file": filepath.Join(base, testInstanceID, string(RoutingProfiles), "Sales%2FSupport.json"),
		"s3":   "s3://" + testBucket + "/prefix/" + testInstanceID + "/routing-profiles/Sales%2FSupport.json",
	}
	for name, source := range sources {
		for _, newName := range []string{"", "example-copy"} {
			t.Run(name+"/"+map[bool]string{true: "in-place", false: "new"}[newName == ""], func(t *testing.T) {
				fake := &fakeConnect{}
				cr := ConnectRestore{
					ConnectInstanceId: aws.String(testInstanceID),
					Source:            source,
					Element:           RoutingProfiles,
					NewName:           newName,
					ConnectSvc:        fake,
					S3Svc:             s3Fake,
				}
				if err := cr.Restore(context.Background()); err != nil {
					t.Fatal(err)
				}

				wantProfileID := testProfileID
				var queueCalls []interface{}
				if newName == "" {
					// The profile already has the backup's queue (the fake lists it), so it's updated, not associated
					if len(fake.calls) != 4 {
						t.Fatalf("calls = %d, want 4: %v", len(fake.calls), fake.calls)
					}
					nameIn, ok := fake.calls[0].(*connect.UpdateRoutingProfileNameInput)
					if !ok {
						t.Fatalf("call 0 is %T, want *connect.UpdateRoutingProfileNameInput", fake.calls[0])
					}
					if got := aws.ToString(nameIn.Name); got != "Sales/Support" {
						t.Errorf("Name = %q, want Sales/Support", got)
					}
					if got := aws.ToString(nameIn.RoutingProfileId); got != testProfileID {
						t.Errorf("RoutingProfileId = %q, want %q", got, testProfileID)
					}
					concurrency, ok := fake.calls[1].(*connect.UpdateRoutingProfileConcurrencyInput)
					if !ok {
						t.Fatalf("call 1 is %T, want *connect.UpdateRoutingProfileConcurrencyInput", fake.calls[1])
					}
					if len(concurrency.MediaConcurrencies) != 1 || aws.ToInt32(concurrency.MediaConcurrencies[0].Concurrency) != 1 {
						t.Errorf("MediaConcurrencies = %v, want one with concurrency 1", concurrency.MediaConcurrencies)
					}
					outbound, ok := fake.calls[2].(*connect.UpdateRoutingProfileDefaultOutboundQueueInput)
					if !ok {
						t.Fatalf("call 2 is %T, want *connect.UpdateRoutingProfileDefaultOutboundQueueInput", fake.calls[2])
					}
					if got := aws.ToString(outbound.DefaultOutboundQueueId); got != testQueueID {
						t.Errorf("DefaultOutboundQueueId = %q, want %q", got, testQueueID)
					}
					queueCalls = fake.calls[3:]
				} else {
					// A new profile has no queues, so the backup's are associated, not updated, and then its manual
					// assignment queue (the fake's, which the backup wrote beside it)
					if len(fake.calls) != 3 {
						t.Fatalf("calls = %d, want 3: %v", len(fake.calls), fake.calls)
					}
					manual, ok := fake.calls[2].(*connect.AssociateRoutingProfileQueuesInput)
					if !ok || len(manual.ManualAssignmentQueueConfigs) != 1 ||
						aws.ToString(manual.RoutingProfileId) != testNewProfileID {
						t.Errorf("call 2 = %s, want the manual assignment queue associated with the new profile",
							describeCalls(fake.calls[2:]))
					}
					create, ok := fake.calls[0].(*connect.CreateRoutingProfileInput)
					if !ok {
						t.Fatalf("call 0 is %T, want *connect.CreateRoutingProfileInput", fake.calls[0])
					}
					if got := aws.ToString(create.Name); got != newName {
						t.Errorf("Name = %q, want %q", got, newName)
					}
					if got := aws.ToString(create.InstanceId); got != testInstanceID {
						t.Errorf("InstanceId = %q, want %q", got, testInstanceID)
					}
					if got := aws.ToString(create.DefaultOutboundQueueId); got != testQueueID {
						t.Errorf("DefaultOutboundQueueId = %q, want %q", got, testQueueID)
					}
					wantProfileID = testNewProfileID
					queueCalls = fake.calls[1:2]
				}

				var queues struct {
					profileID *string
					configs   []types.RoutingProfileQueueConfig
				}
				switch in := queueCalls[0].(type) {
				case *connect.UpdateRoutingProfileQueuesInput:
					if newName != "" {
						t.Fatal("a new profile's queues were updated, not associated")
					}
					queues.profileID, queues.configs = in.RoutingProfileId, in.QueueConfigs
				case *connect.AssociateRoutingProfileQueuesInput:
					if newName == "" {
						t.Fatal("a queue the profile has was associated again, not updated")
					}
					queues.profileID, queues.configs = in.RoutingProfileId, in.QueueConfigs
				default:
					t.Fatalf("queue call is %T, want an associate or update", queueCalls[0])
				}
				for _, c := range []struct {
					profileID *string
					configs   []types.RoutingProfileQueueConfig
				}{queues} {
					if got := aws.ToString(c.profileID); got != wantProfileID {
						t.Errorf("queues RoutingProfileId = %q, want %q", got, wantProfileID)
					}
					if len(c.configs) != 1 {
						t.Fatalf("QueueConfigs = %v, want one", c.configs)
					}
					q := c.configs[0]
					if aws.ToString(q.QueueReference.QueueId) != testQueueID ||
						q.QueueReference.Channel != types.ChannelVoice ||
						aws.ToInt32(q.Priority) != 1 || aws.ToInt32(q.Delay) != 0 {
						t.Errorf("QueueConfig = %v, want queue %q, VOICE, priority 1, delay 0", q, testQueueID)
					}
				}
			})
		}
	}
}

// TestRestoreRoutingProfileMissingQueues checks a restore whose queues file is missing fails before it changes the
// profile
func TestRestoreRoutingProfileMissingQueues(t *testing.T) {
	base := t.TempDir()
	fw := &FileWriter{BasePath: base}
	if err := fw.init(testInstanceID); err != nil {
		t.Fatal(err)
	}
	if err := fw.write(types.RoutingProfile{
		Name:             aws.String("example-routing-profile"),
		RoutingProfileId: aws.String(testProfileID),
	}); err != nil {
		t.Fatal(err)
	}

	fake := &fakeConnect{}
	cr := ConnectRestore{
		ConnectInstanceId: aws.String(testInstanceID),
		Source:            filepath.Join(base, testInstanceID, string(RoutingProfiles), "example-routing-profile.json"),
		Element:           RoutingProfiles,
		ConnectSvc:        fake,
	}
	if err := cr.Restore(context.Background()); err == nil {
		t.Error("restore with no queues file gave no error")
	}
	if len(fake.calls) != 0 {
		t.Errorf("calls = %v, want none", fake.calls)
	}
}

// TestRestoreRoutingProfileCreateThenFail checks a --create whose queues fail after CreateRoutingProfile names the
// profile it made and its ID (https://github.com/sethkor/connect-backup/issues/159)
func TestRestoreRoutingProfileCreateThenFail(t *testing.T) {
	base := t.TempDir()
	fw := &FileWriter{BasePath: base}
	if err := fw.init(testInstanceID); err != nil {
		t.Fatal(err)
	}
	cb := ConnectBackup{Svc: &fakeConnect{}, TheWriter: fw, ConnectInstance: types.Instance{Id: aws.String(testInstanceID)}}
	if err := cb.backupRoutingProfile(context.Background()); err != nil {
		t.Fatal(err)
	}
	errBoom := errors.New("boom")
	cr := ConnectRestore{
		ConnectInstanceId: aws.String(testInstanceID),
		Source:            filepath.Join(base, testInstanceID, string(RoutingProfiles), "example-routing-profile.json"),
		Element:           RoutingProfiles,
		NewName:           "example-copy",
		ConnectSvc:        &fakeConnect{errs: map[string]error{"AssociateRoutingProfileQueues": errBoom}},
	}
	err := cr.Restore(context.Background())
	if !errors.Is(err, errBoom) || !strings.Contains(err.Error(), testNewProfileID) {
		t.Errorf("Restore() = %v, want it to name the profile made, %s", err, testNewProfileID)
	}
}

// copyRoutingProfileBackup copies the golden routing profile, its queues and its manual assignment queues into a new
// backup folder, the profile's file passed through edit first, and returns the profile's file
func copyRoutingProfileBackup(t *testing.T, edit func(*types.RoutingProfile)) string {
	t.Helper()
	dir := t.TempDir()
	for _, f := range []string{
		filepath.Join(string(RoutingProfiles), "example-routing-profile"+jsonExtn),
		filepath.Join(string(RoutingProfileQueues), testProfileID+jsonExtn),
		filepath.Join(string(RoutingProfileManualQueues), testProfileID+jsonExtn),
	} {
		data, err := os.ReadFile(filepath.Join(goldenBackup, f))
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(f, string(RoutingProfiles)+string(filepath.Separator)) {
			var p types.RoutingProfile
			if err := decodeBackup(data, &p); err != nil {
				t.Fatal(err)
			}
			edit(&p)
			if data, err = encodeBackup(p); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, f)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, f), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(dir, string(RoutingProfiles), "example-routing-profile"+jsonExtn)
}

// TestRestoreRoutingProfileProficiencySettings restores the agent availability timer and the manual assignment
// queues the profile hasn't; a backup from before either was backed up leaves them alone, its manual assignment
// queues never listed or read; and a failed list of them changes nothing
func TestRestoreRoutingProfileProficiencySettings(t *testing.T) {
	restore := func(dst *fakeConnect, source string) error {
		cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: source, Element: RoutingProfiles,
			ConnectSvc: dst}
		return cr.Restore(context.Background())
	}
	// The fake lists the profile's manual assignment queue (the example queue, for chat) as associated already: the
	// backup's for tasks isn't
	source := copyRoutingProfileBackup(t, func(p *types.RoutingProfile) {})
	manual := filepath.Join(filepath.Dir(filepath.Dir(source)), string(RoutingProfileManualQueues), testProfileID+jsonExtn)
	if err := os.WriteFile(manual, []byte(`[{"Channel":"CHAT","QueueId":"`+testQueueID+`","QueueName":"example-queue"},`+
		`{"Channel":"TASK","QueueId":"`+testQueueID+`","QueueName":"example-queue"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	dst := &fakeConnect{}
	if err := restore(dst, source); err != nil {
		t.Fatal(err)
	}
	var timer *connect.UpdateRoutingProfileAgentAvailabilityTimerInput
	var manualAssociated []types.RoutingProfileManualAssignmentQueueConfig
	for _, c := range dst.calls {
		switch in := c.(type) {
		case *connect.UpdateRoutingProfileAgentAvailabilityTimerInput:
			timer = in
		case *connect.AssociateRoutingProfileQueuesInput:
			manualAssociated = append(manualAssociated, in.ManualAssignmentQueueConfigs...)
		}
	}
	if timer == nil || timer.AgentAvailabilityTimer != types.AgentAvailabilityTimerTimeSinceLastInbound {
		t.Errorf("timer update %s, want TIME_SINCE_LAST_INBOUND", describeCalls([]any{timer}))
	}
	if len(manualAssociated) != 1 || manualAssociated[0].QueueReference.Channel != types.ChannelTask {
		t.Errorf("manual assignment queues associated %s, want only the task one", dump(reflect.ValueOf(manualAssociated)))
	}

	removeManual := func(source string) {
		t.Helper()
		if err := os.Remove(filepath.Join(filepath.Dir(filepath.Dir(source)), string(RoutingProfileManualQueues),
			testProfileID+jsonExtn)); err != nil {
			t.Fatal(err)
		}
	}

	// The manual assignment queues file is read even when the profile's file has no AssociatedManualAssignmentQueueIds
	noIDs := copyRoutingProfileBackup(t, func(p *types.RoutingProfile) { p.AssociatedManualAssignmentQueueIds = nil })
	if err := os.WriteFile(filepath.Join(filepath.Dir(filepath.Dir(noIDs)), string(RoutingProfileManualQueues),
		testProfileID+jsonExtn), []byte(`[{"Channel":"TASK","QueueId":"`+testQueueID+`","QueueName":"example-queue"}]`),
		0o600); err != nil {
		t.Fatal(err)
	}
	dst = &fakeConnect{}
	if err := restore(dst, noIDs); err != nil {
		t.Fatal(err)
	}
	manualAssociated = nil
	for _, c := range dst.calls {
		if in, ok := c.(*connect.AssociateRoutingProfileQueuesInput); ok {
			manualAssociated = append(manualAssociated, in.ManualAssignmentQueueConfigs...)
		}
	}
	if len(manualAssociated) != 1 {
		t.Errorf("manual assignment queues associated %s without their IDs in the profile's file, want the task one",
			dump(reflect.ValueOf(manualAssociated)))
	}

	// An older backup: no timer, no manual assignment queue IDs or file (and the list would fail if it were called)
	old := copyRoutingProfileBackup(t, func(p *types.RoutingProfile) {
		p.AgentAvailabilityTimer, p.AssociatedManualAssignmentQueueIds = "", nil
	})
	removeManual(old)
	dst = &fakeConnect{errs: map[string]error{"ListRoutingProfileManualAssignmentQueues": errBoom}}
	if err := restore(dst, old); err != nil {
		t.Fatal(err)
	}
	for _, c := range dst.calls {
		switch in := c.(type) {
		case *connect.UpdateRoutingProfileAgentAvailabilityTimerInput:
			t.Errorf("timer set from a backup without one: %s", describeCalls([]any{in}))
		case *connect.AssociateRoutingProfileQueuesInput:
			if in.ManualAssignmentQueueConfigs != nil {
				t.Errorf("manual assignment queues associated from a backup without them: %s", describeCalls([]any{in}))
			}
		}
	}

	// A v0.8.0 backup: the profile's file names its manual assignment queues and holds its timer, but there's no
	// manual assignment queues file. The timer is restored and the queues left alone.
	noFile := copyRoutingProfileBackup(t, func(p *types.RoutingProfile) {})
	removeManual(noFile)
	dst = &fakeConnect{errs: map[string]error{"ListRoutingProfileManualAssignmentQueues": errBoom}}
	if err := restore(dst, noFile); err != nil {
		t.Fatalf("Restore() = %v, want the manual assignment queues left alone", err)
	}
	timerSet := false
	for _, c := range dst.calls {
		switch in := c.(type) {
		case *connect.UpdateRoutingProfileAgentAvailabilityTimerInput:
			timerSet = true
		case *connect.AssociateRoutingProfileQueuesInput:
			if in.ManualAssignmentQueueConfigs != nil {
				t.Errorf("manual assignment queues associated without their file: %s", describeCalls([]any{in}))
			}
		}
	}
	if !timerSet {
		t.Error("the timer wasn't restored from a backup without the manual assignment queues file")
	}

	dst = &fakeConnect{errs: map[string]error{"ListRoutingProfileManualAssignmentQueues": errBoom}}
	if err := restore(dst, source); !errors.Is(err, errBoom) {
		t.Errorf("Restore() = %v, want the list's failure", err)
	}
	if len(dst.calls) != 0 {
		t.Errorf("changed the profile after a failed list: %s", describeCalls(dst.calls))
	}
}

// forbiddenS3 answers GetObject for the key denied with S3's 403, and the bucket's list with listErr when it's set
type forbiddenS3 struct {
	*fakeS3
	denied  string
	listErr error
}

func (f forbiddenS3) GetObject(ctx context.Context, in *s3.GetObjectInput, opts ...func(*s3.Options)) (*s3.GetObjectOutput, error) {
	if aws.ToString(in.Key) == f.denied {
		return nil, &smithy.GenericAPIError{Code: "AccessDenied", Message: "Access Denied"}
	}
	return f.fakeS3.GetObject(ctx, in, opts...)
}

func (f forbiddenS3) ListObjectsV2(ctx context.Context, in *s3.ListObjectsV2Input, opts ...func(*s3.Options)) (*s3.ListObjectsV2Output, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.fakeS3.ListObjectsV2(ctx, in, opts...)
}

// TestRestoreRoutingProfileForbiddenManualQueues refuses, before any change, a manual assignment queues file in S3 that
// the bucket lists but the restore may not read. One that isn't listed, or whose bucket can't be listed (S3 then answers
// 403 for a missing object too), is taken as missing, and the rest is restored. A list that fails otherwise refuses too.
func TestRestoreRoutingProfileForbiddenManualQueues(t *testing.T) {
	const prefix = "backups/" + testInstanceID + "/"
	manual := string(RoutingProfileManualQueues) + "/" + testProfileID + jsonExtn
	denied := &smithy.GenericAPIError{Code: "AccessDenied", Message: "Access Denied"}
	for _, tt := range []struct {
		name    string
		there   bool
		listErr error
		refused error // nil when it's restored
	}{
		{"listed", true, nil, denied},
		{"not listed", false, nil, nil},
		{"list forbidden", true, denied, nil},
		{"list failed", true, errBoom, errBoom},
	} {
		t.Run(tt.name, func(t *testing.T) {
			bucket := forbiddenS3{newFakeS3(), prefix + manual, tt.listErr}
			for _, f := range []string{"routing-profiles/example-routing-profile.json",
				"routing-profile-queues/" + testProfileID + jsonExtn, manual} {
				data, err := os.ReadFile(filepath.Join(goldenBackup, filepath.FromSlash(f)))
				if err != nil {
					t.Fatal(err)
				}
				if f != manual || tt.there {
					bucket.objects[testBucket+"\x00"+prefix+f] = data
				}
			}
			dst := &fakeConnect{}
			cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Element: RoutingProfiles, ConnectSvc: dst,
				Source: "s3://" + testBucket + "/" + prefix + "routing-profiles/example-routing-profile.json", S3Svc: bucket}
			err := cr.Restore(context.Background())
			if tt.refused == nil {
				if err != nil || len(dst.calls) == 0 {
					t.Errorf("Restore() = %v with calls %s, want the rest restored", err, describeCalls(dst.calls))
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.refused.Error()) || len(dst.calls) != 0 {
				t.Errorf("Restore() = %v with calls %s, want it refused before any: %v", err, describeCalls(dst.calls), tt.refused)
			}
		})
	}
}

// TestRestoreManualQueuesInChunks associates 11 manual assignment queues, one more than a call takes, in two calls
func TestRestoreManualQueuesInChunks(t *testing.T) {
	var configs []types.RoutingProfileManualAssignmentQueueConfig
	for i := range maxRoutingProfileQueueConfigs + 1 {
		configs = append(configs, types.RoutingProfileManualAssignmentQueueConfig{QueueReference: &types.RoutingProfileQueueReference{
			QueueId: aws.String(fmt.Sprintf("00000000-0000-0000-0001-%012d", i)), Channel: types.ChannelChat}})
	}
	dst := &fakeConnect{}
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID)}
	if err := cr.restoreManualQueues(context.Background(), dst, aws.String(testProfileID), configs, nil); err != nil {
		t.Fatal(err)
	}
	var sizes []int
	var sent []types.RoutingProfileManualAssignmentQueueConfig
	for _, c := range dst.calls {
		in := c.(*connect.AssociateRoutingProfileQueuesInput)
		sizes = append(sizes, len(in.ManualAssignmentQueueConfigs))
		sent = append(sent, in.ManualAssignmentQueueConfigs...)
	}
	if !slices.Equal(sizes, []int{10, 1}) || !reflect.DeepEqual(sent, configs) {
		t.Errorf("sent %v to a call, %d in all, want 10 then 1, each once", sizes, len(sent))
	}
}

// profileDeleted finds the routing profile when it's first described, and not after
type profileDeleted struct {
	*fakeConnect
	described int
}

func (f *profileDeleted) DescribeRoutingProfile(ctx context.Context, in *connect.DescribeRoutingProfileInput, _ ...func(*connect.Options)) (*connect.DescribeRoutingProfileOutput, error) {
	if f.described++; f.described > 1 {
		return nil, &types.ResourceNotFoundException{Message: aws.String("not found")}
	}
	return f.fakeConnect.DescribeRoutingProfile(ctx, in)
}

// TestBackupRoutingProfileManualQueuesNotFound checks a "not found" from the list of a profile's manual assignment queues
// skips the profile only when it's gone by then: one that's still there is written, and the list counted as failed
func TestBackupRoutingProfileManualQueuesNotFound(t *testing.T) {
	notFound := &types.ResourceNotFoundException{Message: aws.String("not found")}
	fake := func() *fakeConnect { return failing("ListRoutingProfileManualAssignmentQueues", notFound) }

	out := t.TempDir()
	counts, err := backupTo(&FileWriter{BasePath: out}, &profileDeleted{fakeConnect: fake()})
	if err != nil {
		t.Fatalf("deleted: Backup() = %v, want nil: the profile is skipped", err)
	}
	if counts.skipped[RoutingProfiles] != 1 || counts.written[RoutingProfiles] != 0 || counts.failed[RoutingProfileManualQueues] != 0 {
		t.Errorf("deleted: %d profiles skipped, %d written, %d lists failed, want 1, 0 and 0",
			counts.skipped[RoutingProfiles], counts.written[RoutingProfiles], counts.failed[RoutingProfileManualQueues])
	}

	out = t.TempDir()
	counts, err = backupTo(&FileWriter{BasePath: out}, fake())
	if !errors.Is(err, notFound) {
		t.Fatalf("still there: Backup() = %v, want it to wrap %v", err, notFound)
	}
	if counts.written[RoutingProfiles] != 1 || counts.written[RoutingProfileQueues] != 1 ||
		counts.failed[RoutingProfileManualQueues] != 1 || counts.skipped[RoutingProfiles] != 0 {
		t.Errorf("still there: %d profiles and %d lists of queues written, %d lists failed, %d profiles skipped, want 1, 1, 1 and 0",
			counts.written[RoutingProfiles], counts.written[RoutingProfileQueues], counts.failed[RoutingProfileManualQueues],
			counts.skipped[RoutingProfiles])
	}
}
