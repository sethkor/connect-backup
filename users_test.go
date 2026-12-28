package connect_backup

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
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

	if len(fake.calls) != 5 {
		t.Fatalf("calls = %d, want 5: %v", len(fake.calls), fake.calls)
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
	// No hierarchy group in the backup, so the user is taken out of any it's in
	hierarchy, ok := fake.calls[4].(*connect.UpdateUserHierarchyInput)
	if !ok {
		t.Fatalf("call 4 is %T, want *connect.UpdateUserHierarchyInput", fake.calls[4])
	}
	if hierarchy.HierarchyGroupId != nil {
		t.Errorf("HierarchyGroupId = %q, want none", *hierarchy.HierarchyGroupId)
	}
}

// channelUser is testUser with per-channel settings, as Connect describes every user: PhoneConfig gives the voice ones
// again, and a user with no voice enhancement has an empty mode
func channelUser() types.User {
	u := testUser()
	u.PhoneConfig = &types.UserPhoneConfig{PhoneType: types.PhoneTypeSoftPhone, AfterContactWorkTimeLimit: 30}
	u.AfterContactWorkConfigs = []types.AfterContactWorkConfigPerChannel{
		{Channel: types.ChannelVoice, AfterContactWorkConfig: &types.AfterContactWorkConfig{AfterContactWorkTimeLimit: 30},
			AgentFirstCallbackAfterContactWorkConfig: &types.AfterContactWorkConfig{AfterContactWorkTimeLimit: 40}},
		{Channel: types.ChannelChat, AfterContactWorkConfig: &types.AfterContactWorkConfig{AfterContactWorkTimeLimit: 50}},
	}
	u.AutoAcceptConfigs = []types.AutoAcceptConfig{{Channel: types.ChannelTask, AutoAccept: true}}
	u.PersistentConnectionConfigs = []types.PersistentConnectionConfig{{Channel: types.ChannelVoice, PersistentConnection: aws.Bool(true)}}
	u.PhoneNumberConfigs = []types.PhoneNumberConfig{{Channel: types.ChannelVoice, PhoneType: types.PhoneTypeSoftPhone}}
	u.VoiceEnhancementConfigs = []types.VoiceEnhancementConfig{{Channel: types.ChannelVoice}}
	return u
}

// restoreFakeUser backs u up to a folder and restores it into fake, as newName when it's set
func restoreFakeUser(t *testing.T, fake ConnectAPI, u types.User, newName string) error {
	t.Helper()
	fw := &FileWriter{BasePath: t.TempDir()}
	if err := fw.init(testInstanceID); err != nil {
		t.Fatal(err)
	}
	if err := fw.write(userBackup{User: u}); err != nil {
		t.Fatal(err)
	}
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Element: Users, NewName: newName, ConnectSvc: fake,
		Source: filepath.Join(fw.path, string(Users), "example.user.json")}
	return cr.Restore(context.Background())
}

// TestRestoreUserChannelSettings checks a user's per-channel settings are restored, in place and with --create, and
// PhoneConfig isn't sent with them: in place it would set every channel's after contact work time to the voice one, and
// CreateUser refuses both (https://github.com/sethkor/connect-backup/issues/265)
func TestRestoreUserChannelSettings(t *testing.T) {
	u := channelUser()
	voice := []types.VoiceEnhancementConfig{{Channel: types.ChannelVoice, VoiceEnhancementMode: types.VoiceEnhancementModeNone}}

	fake := &fakeConnect{}
	if err := restoreFakeUser(t, fake, u, ""); err != nil {
		t.Fatal(err)
	}
	want := &connect.UpdateUserConfigInput{InstanceId: aws.String(testInstanceID), UserId: u.Id,
		AfterContactWorkConfigs: u.AfterContactWorkConfigs, AutoAcceptConfigs: u.AutoAcceptConfigs,
		PersistentConnectionConfigs: u.PersistentConnectionConfigs, PhoneNumberConfigs: u.PhoneNumberConfigs,
		VoiceEnhancementConfigs: voice}
	found := false
	for _, c := range fake.calls {
		switch in := c.(type) {
		case *connect.UpdateUserConfigInput:
			found = true
			if !reflect.DeepEqual(in, want) {
				t.Errorf("UpdateUserConfig(%+v), want %+v", in, want)
			}
		case *connect.UpdateUserPhoneConfigInput:
			t.Error("UpdateUserPhoneConfig was called too")
		}
	}
	if !found {
		t.Errorf("no UpdateUserConfig in %v", fake.calls)
	}

	fake = &fakeConnect{}
	if err := restoreFakeUser(t, fake, u, "new.user"); err != nil {
		t.Fatal(err)
	}
	in, ok := fake.calls[0].(*connect.CreateUserInput)
	if !ok {
		t.Fatalf("call 0 is %T, want *connect.CreateUserInput", fake.calls[0])
	}
	if in.PhoneConfig != nil {
		t.Error("CreateUser was given PhoneConfig with the per-channel settings")
	}
	if !reflect.DeepEqual(in.AfterContactWorkConfigs, u.AfterContactWorkConfigs) ||
		!reflect.DeepEqual(in.AutoAcceptConfigs, u.AutoAcceptConfigs) ||
		!reflect.DeepEqual(in.PersistentConnectionConfigs, u.PersistentConnectionConfigs) ||
		!reflect.DeepEqual(in.PhoneNumberConfigs, u.PhoneNumberConfigs) ||
		!reflect.DeepEqual(in.VoiceEnhancementConfigs, voice) {
		t.Errorf("CreateUser(%+v) hasn't the backup's per-channel settings", in)
	}
}

// TestRestoreUserPassword checks a new user is given a password only where Connect manages identity: it refuses one
// anywhere else (https://github.com/sethkor/connect-backup/issues/266)
func TestRestoreUserPassword(t *testing.T) {
	for identity, want := range map[types.DirectoryType]bool{types.DirectoryTypeConnectManaged: true,
		types.DirectoryTypeSaml: false, types.DirectoryTypeExistingDirectory: false} {
		fake := &fakeConnect{identity: identity}
		if err := restoreFakeUser(t, fake, testUser(), "new.user"); err != nil {
			t.Fatalf("%s: %v", identity, err)
		}
		in, ok := fake.calls[0].(*connect.CreateUserInput)
		if !ok {
			t.Fatalf("%s: call 0 is %T, want *connect.CreateUserInput", identity, fake.calls[0])
		}
		if got := aws.ToString(in.Password) != ""; got != want {
			t.Errorf("%s: a password was sent: %v, want %v", identity, got, want)
		}
	}

	fake := &fakeConnect{errs: map[string]error{"DescribeInstance": errBoom}}
	if err := restoreFakeUser(t, fake, testUser(), "new.user"); !errors.Is(err, errBoom) || len(fake.calls) != 0 {
		t.Errorf("instance not described: %v, with %d calls, want %v and none", err, len(fake.calls), errBoom)
	}
}

// userHTTPClient stands in for Connect: it says the instance uses SAML, makes any user, and records the last body sent
// to each path
type userHTTPClient struct{ bodies map[string]string }

func (c *userHTTPClient) Do(r *http.Request) (*http.Response, error) {
	if r.Body != nil {
		b, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		c.bodies[r.URL.Path] = string(b)
	}
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
		Body:    io.NopCloser(strings.NewReader(`{"Instance":{"IdentityManagementType":"SAML"},"UserId":"` + testNewUserID + `"}`)),
		Request: r}, nil
}

// TestRestoreUserZeroTimes checks an after contact work time of 0 is in the requests, in place and with --create: the
// SDK leaves a zero out, and Connect then keeps the time the user has
// (https://github.com/sethkor/connect-backup/issues/265)
func TestRestoreUserZeroTimes(t *testing.T) {
	u := channelUser()
	u.AfterContactWorkConfigs[0].AgentFirstCallbackAfterContactWorkConfig.AfterContactWorkTimeLimit = 0
	u.AfterContactWorkConfigs[1].AfterContactWorkConfig.AfterContactWorkTimeLimit = 0
	const want = `"AfterContactWorkConfigs":[` +
		`{"AfterContactWorkConfig":{"AfterContactWorkTimeLimit":30},"AgentFirstCallbackAfterContactWorkConfig":{"AfterContactWorkTimeLimit":0},"Channel":"VOICE"},` +
		`{"AfterContactWorkConfig":{"AfterContactWorkTimeLimit":0},"Channel":"CHAT"}]`
	for newName, path := range map[string]string{"": "/users/" + testInstanceID + "/" + testUserID + "/config",
		"new.user": "/users/" + testInstanceID} {
		httpClient := &userHTTPClient{bodies: map[string]string{}}
		svc := connect.New(connect.Options{Region: "eu-west-1", HTTPClient: httpClient, Retryer: aws.NopRetryer{},
			Credentials: credentials.NewStaticCredentialsProvider("AKIDEXAMPLE", "SECRETEXAMPLE", "")})
		if err := restoreFakeUser(t, svc, u, newName); err != nil {
			t.Fatal(err)
		}
		if got := httpClient.bodies[path]; !strings.Contains(got, want) {
			t.Errorf("%s was sent %s, want it to hold %s", path, got, want)
		}
	}
}

// TestRestoreUserEmail checks a user's email address isn't sent to an instance that uses SAML, which refuses it, and is
// to any other, and that the rest of its details are (https://github.com/sethkor/connect-backup/issues/266)
func TestRestoreUserEmail(t *testing.T) {
	const email = "user@example.com"
	check := func(what string, i *types.UserIdentityInfo, want string) {
		t.Helper()
		if got := aws.ToString(i.Email); got != want {
			t.Errorf("%s: email %q, want %q", what, got, want)
		}
		if got := aws.ToString(i.FirstName); got != "Example" {
			t.Errorf("%s: first name %q, want Example", what, got)
		}
	}
	for identity, want := range map[types.DirectoryType]string{types.DirectoryTypeSaml: "",
		types.DirectoryTypeConnectManaged: email} {
		u := testUser()
		u.IdentityInfo.Email = aws.String(email)
		fake := &fakeConnect{identity: identity}
		if err := restoreFakeUser(t, fake, u, "new.user"); err != nil {
			t.Fatal(err)
		}
		check("--create, "+string(identity), fake.calls[0].(*connect.CreateUserInput).IdentityInfo, want)

		// The ARN, which real backups have, tells a restore of one file which instance it came from
		root := goldenEdited(t, map[string][2]string{"users/example.user.json": {
			`{"Id":"` + testUserID + `","IdentityInfo":{`,
			`{"Arn":"` + testInstanceArn + `/agent/` + testUserID + `","Id":"` + testUserID + `","IdentityInfo":{"Email":"` + email + `",`}})
		target := targetFrom(t, append(slices.Clone(restorable), notRestorable...)...)
		target.identity = identity
		cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Element: Users,
			Source: filepath.Join(root, string(Users), "example.user.json"), ConnectSvc: target}
		if err := cr.Restore(context.Background()); err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(target.writes, func(w any) bool { _, ok := w.(*connect.UpdateUserIdentityInfoInput); return ok })
		if i < 0 {
			t.Fatalf("no UpdateUserIdentityInfo in %v", target.writeNames())
		}
		check("in place, "+string(identity), target.writes[i].(*connect.UpdateUserIdentityInfoInput).IdentityInfo, want)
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
	numbers := []types.PhoneNumberConfig{{Channel: types.ChannelVoice, PhoneType: types.PhoneTypeDeskPhone,
		PhoneNumber: aws.String("+15555550101")}}
	ctx := context.Background()
	if _, err := d.CreateUser(ctx, &connect.CreateUserInput{Username: aws.String("example.user"),
		Password: aws.String("secret-password"), IdentityInfo: identity, PhoneConfig: phone,
		PhoneNumberConfigs: numbers}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.UpdateUserIdentityInfo(ctx, &connect.UpdateUserIdentityInfoInput{IdentityInfo: identity}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.UpdateUserPhoneConfig(ctx, &connect.UpdateUserPhoneConfigInput{PhoneConfig: phone}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.UpdateUserConfig(ctx, &connect.UpdateUserConfigInput{PhoneNumberConfigs: numbers}); err != nil {
		t.Fatal(err)
	}
	quick := &types.QuickConnectConfig{QuickConnectType: types.QuickConnectTypePhoneNumber,
		PhoneConfig: &types.PhoneNumberQuickConnectConfig{PhoneNumber: aws.String("+15555550102")}}
	if _, err := d.CreateQuickConnect(ctx, &connect.CreateQuickConnectInput{QuickConnectConfig: quick}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.UpdateQuickConnectConfig(ctx, &connect.UpdateQuickConnectConfigInput{QuickConnectConfig: quick}); err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"Secret", "secret", "+1555555"} {
		if strings.Contains(out.String(), secret) {
			t.Errorf("dry run printed %q:\n%s", secret, out.String())
		}
	}
	if n := strings.Count(out.String(), redacted); n != 16 {
		t.Errorf("%d fields redacted, want 16 (5 identity fields, each desk phone and the quick connect's number, all twice):\n%s", n, out.String())
	}
	// The caller's input is left as it was
	if aws.ToString(identity.FirstName) != "Secretfirst" || aws.ToString(phone.DeskPhoneNumber) != "+15555550100" ||
		aws.ToString(numbers[0].PhoneNumber) != "+15555550101" || aws.ToString(quick.PhoneConfig.PhoneNumber) != "+15555550102" {
		t.Error("the dry run changed the call's input")
	}
}
