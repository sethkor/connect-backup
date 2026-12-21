package connect_backup

import (
	"context"
	"errors"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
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
					// A new profile has no queues, so the backup's are associated, not updated
					if len(fake.calls) != 2 {
						t.Fatalf("calls = %d, want 2: %v", len(fake.calls), fake.calls)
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
					queueCalls = fake.calls[1:]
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
