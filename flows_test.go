package connect_backup

import (
	"context"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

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
		ConnectSvc:        fake,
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
		ConnectSvc:        fake,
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
	s3w := &S3Writer{Destination: *dest, S3Client: s3Fake}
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
		ConnectSvc:        fake,
		S3Svc:             s3Fake,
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
	s3w := &S3Writer{Destination: *dest, S3Client: s3Fake}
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
				ConnectSvc:        fake,
				S3Svc:             s3Fake,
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
