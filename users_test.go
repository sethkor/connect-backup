package connect_backup

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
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

// TestDryRunRedactsUserData checks a dry run prints no agent's names, email addresses or phone numbers, nor the
// password, for the user calls that carry them (https://github.com/sethkor/connect-backup/issues/167)
func TestDryRunRedactsUserData(t *testing.T) {
	var out bytes.Buffer
	d := &dryRunConnect{out: &out}
	identity := &types.UserIdentityInfo{FirstName: aws.String("Secretfirst"), LastName: aws.String("Secretlast"),
		Email: aws.String("secret@example.com"), SecondaryEmail: aws.String("secret2@example.com"),
		Mobile: aws.String("+15555550199")}
	phone := &types.UserPhoneConfig{PhoneType: types.PhoneTypeDeskPhone, DeskPhoneNumber: aws.String("+15555550100")}
	ctx := context.Background()
	if _, err := d.CreateUser(ctx, &connect.CreateUserInput{Username: aws.String("example.user"),
		Password: aws.String("secret-password"), IdentityInfo: identity, PhoneConfig: phone}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.UpdateUserIdentityInfo(ctx, &connect.UpdateUserIdentityInfoInput{IdentityInfo: identity}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.UpdateUserPhoneConfig(ctx, &connect.UpdateUserPhoneConfigInput{PhoneConfig: phone}); err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"Secret", "secret", "+1555555"} {
		if strings.Contains(out.String(), secret) {
			t.Errorf("dry run printed %q:\n%s", secret, out.String())
		}
	}
	if n := strings.Count(out.String(), redacted); n != 12 {
		t.Errorf("%d fields redacted, want 12 (5 identity fields twice, the desk phone twice):\n%s", n, out.String())
	}
	// The caller's input is left as it was
	if aws.ToString(identity.FirstName) != "Secretfirst" || aws.ToString(phone.DeskPhoneNumber) != "+15555550100" {
		t.Error("the dry run changed the call's input")
	}
}
