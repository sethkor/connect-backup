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

// backupFlowToFolder writes testFlow with FileWriter and returns the backup file's path
func backupFlowToFolder(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	fw := &FileWriter{BasePath: base}
	if err := fw.init(testInstanceID); err != nil {
		t.Fatal(err)
	}
	if err := fw.write(testFlow()); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(base, testInstanceID, string(Flows), "example-flow.json")
}

// TestRestoreFlowRoundTrip backs a flow up to a folder, restores it over itself and checks Connect gets the content
// it was backed up with.
func TestRestoreFlowRoundTrip(t *testing.T) {
	fake := &fakeConnect{}
	cr := ConnectRestore{
		ConnectInstanceId: aws.String(testInstanceID),
		Source:            backupFlowToFolder(t),
		Element:           Flows,
		connectSvc:        fake,
	}
	if err := cr.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(fake.calls) != 1 {
		t.Fatalf("calls = %d, want 1: %v", len(fake.calls), fake.calls)
	}
	in, ok := fake.calls[0].(*connect.UpdateContactFlowContentInput)
	if !ok {
		t.Fatalf("call is %T, want *connect.UpdateContactFlowContentInput", fake.calls[0])
	}
	if got := aws.ToString(in.ContactFlowId); got != testFlowID {
		t.Errorf("ContactFlowId = %q, want %q", got, testFlowID)
	}
	if got := aws.ToString(in.InstanceId); got != testInstanceID {
		t.Errorf("InstanceId = %q, want %q", got, testInstanceID)
	}
	if got := aws.ToString(in.Content); got != testFlowContent {
		t.Errorf("Content = %q, want %q", got, testFlowContent)
	}
}

// TestRestoreFlowNewName restores a backed-up flow as a new flow
func TestRestoreFlowNewName(t *testing.T) {
	fake := &fakeConnect{}
	cr := ConnectRestore{
		ConnectInstanceId: aws.String(testInstanceID),
		Source:            backupFlowToFolder(t),
		Element:           Flows,
		NewName:           "example-flow-copy",
		connectSvc:        fake,
	}
	if err := cr.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(fake.calls) != 1 {
		t.Fatalf("calls = %d, want 1: %v", len(fake.calls), fake.calls)
	}
	in, ok := fake.calls[0].(*connect.CreateContactFlowInput)
	if !ok {
		t.Fatalf("call is %T, want *connect.CreateContactFlowInput", fake.calls[0])
	}
	if got := aws.ToString(in.Name); got != "example-flow-copy" {
		t.Errorf("Name = %q, want example-flow-copy", got)
	}
	if got := aws.ToString(in.InstanceId); got != testInstanceID {
		t.Errorf("InstanceId = %q, want %q", got, testInstanceID)
	}
	if got := aws.ToString(in.Content); got != testFlowContent {
		t.Errorf("Content = %q, want %q", got, testFlowContent)
	}
	if got := in.Type; got != types.ContactFlowTypeContactFlow {
		t.Errorf("Type = %q, want %q", got, types.ContactFlowTypeContactFlow)
	}
}

// TestRestoreFlowFromS3RoundTrip backs a flow up to S3 and restores it from the object's s3:// URL
func TestRestoreFlowFromS3RoundTrip(t *testing.T) {
	dest, err := url.Parse("s3://" + testBucket + "/prefix")
	if err != nil {
		t.Fatal(err)
	}
	s3Fake := newFakeS3()
	s3w := &S3Writer{Destination: *dest, s3Client: s3Fake}
	if err := s3w.init(testInstanceID); err != nil {
		t.Fatal(err)
	}
	if err := s3w.write(testFlow()); err != nil {
		t.Fatal(err)
	}
	keys := s3Fake.keys()
	if len(keys) != 1 {
		t.Fatalf("keys = %q, want one", keys)
	}

	fake := &fakeConnect{}
	cr := ConnectRestore{
		ConnectInstanceId: aws.String(testInstanceID),
		Source:            "s3://" + testBucket + "/" + strings.TrimPrefix(keys[0], "/"),
		Element:           Flows,
		connectSvc:        fake,
		s3Svc:             s3Fake,
	}
	if err := cr.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(fake.calls) != 1 {
		t.Fatalf("calls = %d, want 1: %v", len(fake.calls), fake.calls)
	}
	in, ok := fake.calls[0].(*connect.UpdateContactFlowContentInput)
	if !ok {
		t.Fatalf("call is %T, want *connect.UpdateContactFlowContentInput", fake.calls[0])
	}
	if got := aws.ToString(in.Content); got != testFlowContent {
		t.Errorf("Content = %q, want %q", got, testFlowContent)
	}
}

// TestRestoreUserRoundTrip backs a user up to a folder and restores it over itself
func TestRestoreUserRoundTrip(t *testing.T) {
	base := t.TempDir()
	fw := &FileWriter{BasePath: base}
	if err := fw.init(testInstanceID); err != nil {
		t.Fatal(err)
	}
	if err := fw.write(testUser()); err != nil {
		t.Fatal(err)
	}

	fake := &fakeConnect{}
	cr := ConnectRestore{
		ConnectInstanceId: aws.String(testInstanceID),
		Source:            filepath.Join(base, testInstanceID, string(Users), "example.user.json"),
		Element:           Users,
		connectSvc:        fake,
	}
	if err := cr.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}

	// No hierarchy group in the backup, so no UpdateUserHierarchy call
	if len(fake.calls) != 4 {
		t.Fatalf("calls = %d, want 4: %v", len(fake.calls), fake.calls)
	}
	identity, ok := fake.calls[0].(*connect.UpdateUserIdentityInfoInput)
	if !ok {
		t.Fatalf("call 0 is %T, want *connect.UpdateUserIdentityInfoInput", fake.calls[0])
	}
	if got := aws.ToString(identity.UserId); got != testUserID {
		t.Errorf("UserId = %q, want %q", got, testUserID)
	}
	if got := aws.ToString(identity.IdentityInfo.FirstName); got != "Example" {
		t.Errorf("FirstName = %q, want Example", got)
	}
	security, ok := fake.calls[1].(*connect.UpdateUserSecurityProfilesInput)
	if !ok {
		t.Fatalf("call 1 is %T, want *connect.UpdateUserSecurityProfilesInput", fake.calls[1])
	}
	if got := security.SecurityProfileIds; len(got) != 1 || got[0] != testSecProfileID {
		t.Errorf("SecurityProfileIds = %q, want [%q]", got, testSecProfileID)
	}
	if _, ok := fake.calls[2].(*connect.UpdateUserPhoneConfigInput); !ok {
		t.Fatalf("call 2 is %T, want *connect.UpdateUserPhoneConfigInput", fake.calls[2])
	}
	routing, ok := fake.calls[3].(*connect.UpdateUserRoutingProfileInput)
	if !ok {
		t.Fatalf("call 3 is %T, want *connect.UpdateUserRoutingProfileInput", fake.calls[3])
	}
	if got := aws.ToString(routing.RoutingProfileId); got != testProfileID {
		t.Errorf("RoutingProfileId = %q, want %q", got, testProfileID)
	}
}

// TestRestoreRefusesOtherElements checks Restore refuses an element it can't restore, the user hierarchy types
// included, with an error naming it and the supported types, before any call
// (https://github.com/sethkor/connect-backup/issues/106)
func TestRestoreRefusesOtherElements(t *testing.T) {
	for _, element := range []ConnectElement{Queues, UserHierarchyGroups, UserHierarchyStructure} {
		fake := &fakeConnect{}
		cr := ConnectRestore{Element: element, connectSvc: fake}
		err := cr.Restore(context.Background())
		if !errors.Is(err, ErrUnsupportedRestoreType) {
			t.Errorf("restoring %s: Restore() = %v, want ErrUnsupportedRestoreType", element, err)
			continue
		}
		for _, want := range append([]string{string(element)}, RestoreTypeNames()...) {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("restoring %s: error %q doesn't name %q", element, err, want)
			}
		}
		if len(fake.calls) != 0 {
			t.Errorf("restoring %s: calls = %v, want none", element, fake.calls)
		}
	}
}

// TestRestoreHandlesEveryType checks every type restore --type offers (RestoreTypes) reaches its restore: each fails
// reading a missing source, not as an unsupported type (https://github.com/sethkor/connect-backup/issues/106)
func TestRestoreHandlesEveryType(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.json")
	for _, element := range RestoreTypes {
		cr := ConnectRestore{Element: element, Source: missing, connectSvc: &fakeConnect{}}
		err := cr.Restore(context.Background())
		if err == nil || errors.Is(err, ErrUnsupportedRestoreType) {
			t.Errorf("restoring %s from a missing file: Restore() = %v, want a read error", element, err)
		}
	}
}

// TestCleanS3Key checks keys are cleaned as aws-sdk-go v1 cleaned them, a trailing "/" kept
// (https://github.com/sethkor/connect-backup/issues/101)
func TestCleanS3Key(t *testing.T) {
	tests := []struct {
		key, want string
		ok        bool
	}{
		{"prefix/flows/a.json", "prefix/flows/a.json", true},
		{"/prefix//flows/./a.json", "prefix/flows/a.json", true},
		{"../prefix/x/../flows/a.json", "prefix/flows/a.json", true},
		{"prefix/flows/a.json/", "prefix/flows/a.json/", true},
		{"prefix//flows/a.json//", "prefix/flows/a.json/", true},
		{"", "", false},
		{"/", "", false},
		{"./", "", false},
		{"../", "", false},
	}
	for _, tt := range tests {
		got, ok := cleanS3Key(tt.key)
		if got != tt.want || ok != tt.ok {
			t.Errorf("cleanS3Key(%q) = %q, %v, want %q, %v", tt.key, got, ok, tt.want, tt.ok)
		}
	}
}

// TestRestoreFlowWithSlashRoundTrip backs up a flow whose name has a "/" to a folder and to S3, and restores each
// from its escaped file name: restore takes the flow's ID and content from the file, not its name
// (https://github.com/sethkor/connect-backup/issues/85)
func TestRestoreFlowWithSlashRoundTrip(t *testing.T) {
	flow := testFlow()
	flow.Name = aws.String("Sales/Support")

	base := t.TempDir()
	fw := &FileWriter{BasePath: base}
	if err := fw.init(testInstanceID); err != nil {
		t.Fatal(err)
	}
	if err := fw.write(flow); err != nil {
		t.Fatal(err)
	}

	dest, err := url.Parse("s3://" + testBucket + "/prefix")
	if err != nil {
		t.Fatal(err)
	}
	s3Fake := newFakeS3()
	s3w := &S3Writer{Destination: *dest, s3Client: s3Fake}
	if err := s3w.init(testInstanceID); err != nil {
		t.Fatal(err)
	}
	if err := s3w.write(flow); err != nil {
		t.Fatal(err)
	}

	for _, source := range []string{
		filepath.Join(base, testInstanceID, string(Flows), "Sales%2FSupport.json"),
		"s3://" + testBucket + "/prefix/" + testInstanceID + "/flows/Sales%2FSupport.json",
	} {
		t.Run(source, func(t *testing.T) {
			fake := &fakeConnect{}
			cr := ConnectRestore{
				ConnectInstanceId: aws.String(testInstanceID),
				Source:            source,
				Element:           Flows,
				connectSvc:        fake,
				s3Svc:             s3Fake,
			}
			if err := cr.Restore(context.Background()); err != nil {
				t.Fatal(err)
			}
			if len(fake.calls) != 1 {
				t.Fatalf("calls = %d, want 1: %v", len(fake.calls), fake.calls)
			}
			in, ok := fake.calls[0].(*connect.UpdateContactFlowContentInput)
			if !ok {
				t.Fatalf("call is %T, want *connect.UpdateContactFlowContentInput", fake.calls[0])
			}
			if got := aws.ToString(in.ContactFlowId); got != testFlowID {
				t.Errorf("ContactFlowId = %q, want %q", got, testFlowID)
			}
			if got := aws.ToString(in.Content); got != testFlowContent {
				t.Errorf("Content = %q, want %q", got, testFlowContent)
			}
		})
	}
}

func TestS3Object(t *testing.T) {
	tests := []struct {
		source, bucket, key string
		ok                  bool
	}{
		{"s3://example-bucket/prefix/flows/Sales%2FSupport.json", "example-bucket", "prefix/flows/Sales%2FSupport.json", true},
		{"S3://example-bucket/100% sure.json", "example-bucket", "100% sure.json", true},
		{"s3://example-bucket/a#1?.json", "example-bucket", "a#1?.json", true},
		{"s3://example-bucket", "example-bucket", "", true},
		{"/tmp/flows/Sales%2FSupport.json", "", "", false},
		{"s3:/", "", "", false},
	}
	for _, tt := range tests {
		bucket, key, ok := s3Object(tt.source)
		if bucket != tt.bucket || key != tt.key || ok != tt.ok {
			t.Errorf("s3Object(%q) = %q, %q, %v, want %q, %q, %v", tt.source, bucket, key, ok, tt.bucket, tt.key, tt.ok)
		}
	}
}

// TestReadSourceCleansS3Key reads s3:// sources with a "//", a leading "/", a "." or a ".." in the key: GetObject must get
// the cleaned key, as aws-sdk-go v1 sent it (https://github.com/sethkor/connect-backup/issues/98), and a source with
// no object key left must fail without a GetObject.
func TestReadSourceCleansS3Key(t *testing.T) {
	const key = "prefix/flows/Sales%2FSupport.json"
	tests := []struct {
		source string
		ok     bool
	}{
		{"s3://" + testBucket + "/" + key, true},
		{"s3://" + testBucket + "//" + key, true},
		{"s3://" + testBucket + "/prefix//flows/Sales%2FSupport.json", true},
		{"s3://" + testBucket + "/prefix/./flows/Sales%2FSupport.json", true},
		{"s3://" + testBucket + "/prefix/x/../flows/Sales%2FSupport.json", true},
		{"s3://" + testBucket + "/../prefix/flows/Sales%2FSupport.json", true},
		{"s3://" + testBucket, false},
		{"s3://" + testBucket + "/", false},
		{"s3://" + testBucket + "//", false},
		{"s3://" + testBucket + "/.", false},
		{"s3://" + testBucket + "/./", false},
		{"s3://" + testBucket + "/..", false},
	}
	for _, tt := range tests {
		t.Run(tt.source, func(t *testing.T) {
			s3Fake := newFakeS3()
			s3Fake.objects[testBucket+"\x00"+key] = []byte("{}")
			cr := ConnectRestore{s3Svc: s3Fake}
			data, err := cr.readSource(context.Background(), tt.source)
			if !tt.ok {
				if err == nil {
					t.Errorf("readSource(%q) = %q, want an error", tt.source, data)
				}
				if len(s3Fake.gets) != 0 {
					t.Errorf("GetObject keys = %q, want none", s3Fake.gets)
				}
				return
			}
			if err != nil {
				t.Fatalf("readSource(%q): %v", tt.source, err)
			}
			if len(s3Fake.gets) != 1 || s3Fake.gets[0] != key {
				t.Errorf("GetObject keys = %q, want [%q]", s3Fake.gets, key)
			}
			if string(data) != "{}" {
				t.Errorf("data = %q, want %q", data, "{}")
			}
		})
	}
}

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
	backup(&S3Writer{Destination: *dest, s3Client: s3Fake})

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
					connectSvc:        fake,
					s3Svc:             s3Fake,
				}
				if err := cr.Restore(context.Background()); err != nil {
					t.Fatal(err)
				}

				wantProfileID := testProfileID
				var queueCalls []interface{}
				if newName == "" {
					if len(fake.calls) != 5 {
						t.Fatalf("calls = %d, want 5: %v", len(fake.calls), fake.calls)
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
					if len(fake.calls) != 3 {
						t.Fatalf("calls = %d, want 3: %v", len(fake.calls), fake.calls)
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

				associate, ok := queueCalls[0].(*connect.AssociateRoutingProfileQueuesInput)
				if !ok {
					t.Fatalf("queue call 0 is %T, want *connect.AssociateRoutingProfileQueuesInput", queueCalls[0])
				}
				update, ok := queueCalls[1].(*connect.UpdateRoutingProfileQueuesInput)
				if !ok {
					t.Fatalf("queue call 1 is %T, want *connect.UpdateRoutingProfileQueuesInput", queueCalls[1])
				}
				for _, c := range []struct {
					profileID *string
					configs   []types.RoutingProfileQueueConfig
				}{{associate.RoutingProfileId, associate.QueueConfigs}, {update.RoutingProfileId, update.QueueConfigs}} {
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
		connectSvc:        fake,
	}
	if err := cr.Restore(context.Background()); err == nil {
		t.Error("restore with no queues file gave no error")
	}
	if len(fake.calls) != 0 {
		t.Errorf("calls = %v, want none", fake.calls)
	}
}

func TestSiblingSource(t *testing.T) {
	tests := []struct{ source, want string }{
		{"s3://example-bucket/prefix/" + testInstanceID + "/routing-profiles/Sales%2FSupport.json",
			"s3://example-bucket/prefix/" + testInstanceID + "/routing-profile-queues/" + testProfileID + ".json"},
		{"s3://example-bucket/" + testInstanceID + "/routing-profiles/a.json",
			"s3://example-bucket/" + testInstanceID + "/routing-profile-queues/" + testProfileID + ".json"},
		{filepath.Join("backup", testInstanceID, "routing-profiles", "a.json"),
			filepath.Join("backup", testInstanceID, "routing-profile-queues", testProfileID+".json")},
	}
	for _, tt := range tests {
		cr := ConnectRestore{Source: tt.source}
		if got := cr.siblingSource(RoutingProfileQueues, safeFileName(testProfileID)); got != tt.want {
			t.Errorf("siblingSource(%q) = %q, want %q", tt.source, got, tt.want)
		}
	}
}
