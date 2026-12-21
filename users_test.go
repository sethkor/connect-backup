package connect_backup

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
)

// TestRestoreUserRoundTrip backs a user up to a folder and restores it over itself
func TestRestoreUserRoundTrip(t *testing.T) {
	base := t.TempDir()
	fw := &FileWriter{BasePath: base}
	if err := fw.init(testInstanceID); err != nil {
		t.Fatal(err)
	}
	if err := fw.write(userBackup{User: testUser()}); err != nil {
		t.Fatal(err)
	}

	fake := &fakeConnect{}
	cr := ConnectRestore{
		ConnectInstanceId: aws.String(testInstanceID),
		Source:            filepath.Join(base, testInstanceID, string(Users), "example.user.json"),
		Element:           Users,
		ConnectSvc:        fake,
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
