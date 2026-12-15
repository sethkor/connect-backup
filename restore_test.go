package connect_backup

import (
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go/aws"
	"github.com/aws/aws-sdk-go/service/connect"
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
	if err := cr.Restore(); err != nil {
		t.Fatal(err)
	}
	if len(fake.calls) != 1 {
		t.Fatalf("calls = %d, want 1: %v", len(fake.calls), fake.calls)
	}
	in, ok := fake.calls[0].(*connect.UpdateContactFlowContentInput)
	if !ok {
		t.Fatalf("call is %T, want *connect.UpdateContactFlowContentInput", fake.calls[0])
	}
	if got := aws.StringValue(in.ContactFlowId); got != testFlowID {
		t.Errorf("ContactFlowId = %q, want %q", got, testFlowID)
	}
	if got := aws.StringValue(in.InstanceId); got != testInstanceID {
		t.Errorf("InstanceId = %q, want %q", got, testInstanceID)
	}
	if got := aws.StringValue(in.Content); got != testFlowContent {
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
	if err := cr.Restore(); err != nil {
		t.Fatal(err)
	}
	if len(fake.calls) != 1 {
		t.Fatalf("calls = %d, want 1: %v", len(fake.calls), fake.calls)
	}
	in, ok := fake.calls[0].(*connect.CreateContactFlowInput)
	if !ok {
		t.Fatalf("call is %T, want *connect.CreateContactFlowInput", fake.calls[0])
	}
	if got := aws.StringValue(in.Name); got != "example-flow-copy" {
		t.Errorf("Name = %q, want example-flow-copy", got)
	}
	if got := aws.StringValue(in.InstanceId); got != testInstanceID {
		t.Errorf("InstanceId = %q, want %q", got, testInstanceID)
	}
	if got := aws.StringValue(in.Content); got != testFlowContent {
		t.Errorf("Content = %q, want %q", got, testFlowContent)
	}
	if got := aws.StringValue(in.Type); got != connect.ContactFlowTypeContactFlow {
		t.Errorf("Type = %q, want %q", got, connect.ContactFlowTypeContactFlow)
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
	if err := cr.Restore(); err != nil {
		t.Fatal(err)
	}
	if len(fake.calls) != 1 {
		t.Fatalf("calls = %d, want 1: %v", len(fake.calls), fake.calls)
	}
	in, ok := fake.calls[0].(*connect.UpdateContactFlowContentInput)
	if !ok {
		t.Fatalf("call is %T, want *connect.UpdateContactFlowContentInput", fake.calls[0])
	}
	if got := aws.StringValue(in.Content); got != testFlowContent {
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
	if err := cr.Restore(); err != nil {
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
	if got := aws.StringValue(identity.UserId); got != testUserID {
		t.Errorf("UserId = %q, want %q", got, testUserID)
	}
	if got := aws.StringValue(identity.IdentityInfo.FirstName); got != "Example" {
		t.Errorf("FirstName = %q, want Example", got)
	}
	security, ok := fake.calls[1].(*connect.UpdateUserSecurityProfilesInput)
	if !ok {
		t.Fatalf("call 1 is %T, want *connect.UpdateUserSecurityProfilesInput", fake.calls[1])
	}
	if got := aws.StringValueSlice(security.SecurityProfileIds); len(got) != 1 || got[0] != testSecProfileID {
		t.Errorf("SecurityProfileIds = %q, want [%q]", got, testSecProfileID)
	}
	if _, ok := fake.calls[2].(*connect.UpdateUserPhoneConfigInput); !ok {
		t.Fatalf("call 2 is %T, want *connect.UpdateUserPhoneConfigInput", fake.calls[2])
	}
	routing, ok := fake.calls[3].(*connect.UpdateUserRoutingProfileInput)
	if !ok {
		t.Fatalf("call 3 is %T, want *connect.UpdateUserRoutingProfileInput", fake.calls[3])
	}
	if got := aws.StringValue(routing.RoutingProfileId); got != testProfileID {
		t.Errorf("RoutingProfileId = %q, want %q", got, testProfileID)
	}
}

func TestRestoreRefusesOtherElements(t *testing.T) {
	cr := ConnectRestore{Element: Queues, connectSvc: &fakeConnect{}}
	if err := cr.Restore(); err == nil {
		t.Error("restoring queues gave no error")
	}
}
