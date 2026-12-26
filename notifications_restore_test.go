package connect_backup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// fakeNotifications is an instance holding notifications and users and nothing else. It embeds the interface, so any
// other call panics.
type fakeNotifications struct {
	ConnectAPI
	id     string
	list   []types.Notification
	users  []objectRef
	writes []any
	errs   map[string]error
}

func (f *fakeNotifications) DescribeInstance(context.Context, *connect.DescribeInstanceInput, ...func(*connect.Options)) (*connect.DescribeInstanceOutput, error) {
	return &connect.DescribeInstanceOutput{Instance: &types.Instance{Id: aws.String(targetInstanceID), Arn: aws.String(targetInstanceArn)}}, nil
}

func (f *fakeNotifications) ListUsers(context.Context, *connect.ListUsersInput, ...func(*connect.Options)) (*connect.ListUsersOutput, error) {
	out := &connect.ListUsersOutput{}
	for _, u := range f.users {
		out.UserSummaryList = append(out.UserSummaryList, types.UserSummary{Id: aws.String(u.id), Username: aws.String(u.name)})
	}
	return out, nil
}

func (f *fakeNotifications) ListNotifications(_ context.Context, in *connect.ListNotificationsInput, _ ...func(*connect.Options)) (*connect.ListNotificationsOutput, error) {
	out := &connect.ListNotificationsOutput{}
	for _, n := range f.list {
		out.NotificationSummaryList = append(out.NotificationSummaryList, types.Notification{Id: n.Id, Arn: n.Arn})
	}
	return out, errors.Join(f.errs["ListNotifications"], checkEmailPage(in.MaxResults, 100))
}

func (f *fakeNotifications) DescribeNotification(_ context.Context, in *connect.DescribeNotificationInput, _ ...func(*connect.Options)) (*connect.DescribeNotificationOutput, error) {
	if err := f.errs["DescribeNotification"]; err != nil {
		return nil, err
	}
	for _, n := range f.list {
		if aws.ToString(n.Id) == aws.ToString(in.NotificationId) {
			return &connect.DescribeNotificationOutput{Notification: &n}, nil
		}
	}
	return nil, &types.ResourceNotFoundException{Message: aws.String("fake: no such notification")}
}

func (f *fakeNotifications) CreateNotification(_ context.Context, in *connect.CreateNotificationInput, _ ...func(*connect.Options)) (*connect.CreateNotificationOutput, error) {
	f.writes = append(f.writes, in)
	if err := f.errs["CreateNotification"]; err != nil {
		return nil, err
	}
	id := aws.String(fmt.Sprintf("made-%d", len(f.writes)))
	f.list = append(f.list, types.Notification{Id: id, Content: in.Content, Recipients: in.Recipients, ExpiresAt: in.ExpiresAt,
		Priority: types.NotificationPriority(in.Priority), Tags: in.Tags})
	return &connect.CreateNotificationOutput{NotificationId: id}, nil
}

func (f *fakeNotifications) UpdateNotificationContent(_ context.Context, in *connect.UpdateNotificationContentInput, _ ...func(*connect.Options)) (*connect.UpdateNotificationContentOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.UpdateNotificationContentOutput{}, f.errs["UpdateNotificationContent"]
}

// testNotification is a backed-up notification to a user and the instance that expires tomorrow, changed by edit when it's
// set
func testNotification(edit func(*types.Notification)) types.Notification {
	n := testNotifications()[0]
	n.ExpiresAt = aws.Time(time.Now().AddDate(0, 0, 1).Truncate(time.Second))
	n.Recipients = append(n.Recipients, testInstanceArn)
	if edit != nil {
		edit(&n)
	}
	return n
}

// restoreNotificationFile restores n into f from a backup that holds it and testUser, and gives what it logged and printed
func restoreNotificationFile(t *testing.T, f *fakeNotifications, n types.Notification, edit func(*ConnectRestore)) (string, error) {
	t.Helper()
	root := t.TempDir()
	user := testUser()
	user.Arn = aws.String(testInstanceArn + "/agent/" + testUserID)
	for name, v := range map[string]any{"notifications/n.json": n, "users/u.json": user} {
		data, err := encodeBackup(v)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	logged := captureLog(t)
	var out bytes.Buffer
	cr := ConnectRestore{ConnectInstanceId: aws.String(f.id), Source: filepath.Join(root, "notifications", "n.json"),
		Element: Notifications, ConnectSvc: f, Out: &out, IntoAnotherInstance: f.id != testInstanceID}
	if edit != nil {
		edit(&cr)
	}
	err := cr.Restore(context.Background())
	return logged.String() + out.String(), err
}

// TestRestoreNotificationInPlace updates only the content of a notification the instance has, even one that has expired,
// and says what it can't change; the same content isn't written
func TestRestoreNotificationInPlace(t *testing.T) {
	n := testNotification(func(n *types.Notification) { n.ExpiresAt = aws.Time(testTime) })
	for _, changed := range []bool{true, false} {
		f := &fakeNotifications{id: testInstanceID, list: []types.Notification{testNotification(func(n *types.Notification) {
			if changed {
				n.Content = map[string]string{"en_US": "changed"}
			}
			n.Priority = types.NotificationPriorityLow
		})}}
		out, err := restoreNotificationFile(t, f, n, nil)
		if err != nil {
			t.Fatal(err)
		}
		var want []any
		if changed {
			want = []any{&connect.UpdateNotificationContentInput{InstanceId: aws.String(testInstanceID), NotificationId: n.Id, Content: n.Content}}
		}
		if got := describeCalls(f.writes); got != describeCalls(want) {
			t.Errorf("writes %s, want %s", got, describeCalls(want))
		}
		if !strings.Contains(out, "can't change its recipients, priority or expiry") {
			t.Errorf("output %q doesn't say what isn't restored", out)
		}
	}
}

// TestRestoreNotificationMadeAgain makes a notification that's gone, or another instance's, with its recipients mapped,
// and only once: a second restore finds the one made
func TestRestoreNotificationMadeAgain(t *testing.T) {
	n := testNotification(nil)
	for instance, recipients := range map[string][]string{
		testInstanceID:   n.Recipients,
		targetInstanceID: {targetInstanceArn + "/agent/" + targetID(testUserID), targetInstanceArn},
	} {
		f := &fakeNotifications{id: instance, users: []objectRef{{id: targetID(testUserID), name: "example.user"}}}
		if out, err := restoreNotificationFile(t, f, n, func(cr *ConnectRestore) { cr.DryRun = true }); err != nil || len(f.writes) != 0 ||
			!strings.Contains(out, "would call CreateNotification") {
			t.Errorf("dry run: Restore() = %v with %d writes, printing %q", err, len(f.writes), out)
		}
		for range 2 {
			if _, err := restoreNotificationFile(t, f, n, nil); err != nil {
				t.Fatal(err)
			}
		}
		if len(f.writes) != 1 {
			t.Fatalf("%d writes, want the notification made once", len(f.writes))
		}
		in := f.writes[0].(*connect.CreateNotificationInput)
		if !slices.Equal(in.Recipients, recipients) || in.ExpiresAt == nil || !in.ExpiresAt.Equal(*n.ExpiresAt) ||
			in.Priority != types.ConfigurableNotificationPriorityHigh || in.Tags["team"] != "example" || in.Content["en_US"] != n.Content["en_US"] {
			t.Errorf("made %s, want it to %q as backed up", describeCalls([]any{in}), recipients)
		}
	}
}

// TestRestoreNotificationRefused makes no notification that has expired, that may have, that Connect wouldn't take as it
// was, or whose recipients aren't all in the instance
func TestRestoreNotificationRefused(t *testing.T) {
	for want, edit := range map[string]func(*types.Notification){
		"it expired at 2026-01-01": func(n *types.Notification) { n.ExpiresAt = aws.Time(testTime) },
		"doesn't say when it exp":  func(n *types.Notification) { n.ExpiresAt = nil },
		"no recipients":            func(n *types.Notification) { n.Recipients = nil },
		"priority is \"URGENT\"":   func(n *types.Notification) { n.Priority = types.NotificationPriorityUrgent },
		"no Id and Content":        func(n *types.Notification) { n.Content = nil },
		"no single match": func(n *types.Notification) {
			n.Recipients = append(n.Recipients, testInstanceArn+"/agent/"+testQueueID)
		},
		"isn't one of the backed-up instance's": func(n *types.Notification) {
			n.Recipients = append(n.Recipients, "arn:aws:connect:us-east-1:123456789012:instance/"+testQueueID)
		},
	} {
		f := &fakeNotifications{id: targetInstanceID, users: []objectRef{{id: targetID(testUserID), name: "example.user"}}}
		if _, err := restoreNotificationFile(t, f, testNotification(edit), nil); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Restore() = %v, want it to say %q", err, want)
		}
		if len(f.writes) != 0 {
			t.Errorf("%s: %d writes, want none", want, len(f.writes))
		}
	}
}

// TestRestoreNotificationErrors returns each call's failure; one that keeps the restore from telling whether the
// notification is there already makes none
func TestRestoreNotificationErrors(t *testing.T) {
	for call, writes := range map[string]int{"DescribeNotification": 0, "ListNotifications": 0, "CreateNotification": 1} {
		f := &fakeNotifications{id: testInstanceID, errs: map[string]error{call: errBoom}}
		if _, err := restoreNotificationFile(t, f, testNotification(nil), nil); !errors.Is(err, errBoom) || len(f.writes) != writes {
			t.Errorf("%s failing: Restore() = %v with %d writes, want it returned and %d", call, err, len(f.writes), writes)
		}
	}
	f := &fakeNotifications{id: targetInstanceID, users: []objectRef{{id: targetID(testUserID), name: "example.user"}},
		list: []types.Notification{{}}}
	if _, err := restoreNotificationFile(t, f, testNotification(nil), nil); err == nil ||
		!strings.Contains(err.Error(), "no notification in the answer") || len(f.writes) != 0 {
		t.Errorf("one listed that Connect answers without: Restore() = %v with %d writes, want it to fail and make none", err, len(f.writes))
	}
	f = &fakeNotifications{id: testInstanceID}
	if _, err := restoreNotificationFile(t, f, testNotification(nil), func(cr *ConnectRestore) { cr.NewName = "x" }); err == nil ||
		!strings.Contains(err.Error(), "--create doesn't apply") {
		t.Errorf("--create: Restore() = %v, want it refused", err)
	}
}

// TestRestoreBackupLeavesNotifications checks a whole-backup restore says once that it leaves them, and restores none
func TestRestoreBackupLeavesNotifications(t *testing.T) {
	target := targetFrom(t, append(slices.Clone(restorable), notRestorable...)...)
	logged := captureLog(t)
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: goldenBackup, ConnectSvc: target}
	if err := cr.RestoreBackup(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(logged.String(), "Skipped notifications: not restored by --all"); n != 1 {
		t.Errorf("said %d times that notifications are left, want once:\n%s", n, logged)
	}
	if names := target.writeNames(); slices.ContainsFunc(names, func(n string) bool { return strings.Contains(n, "Notification") }) {
		t.Errorf("a notification was restored: %q", names)
	}
}
