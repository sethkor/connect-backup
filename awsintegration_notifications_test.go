//go:build awsintegration

package connect_backup

import (
	"context"
	"errors"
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

const (
	// seedNotification starts the text of each notification the test makes: one has no name. A run's ID ends it.
	seedNotification = seedPrefix + "notification "
	notificationText = "en_US"
)

// notificationGuard is Connect for the test's restores. It lets a notification be made only for recipient, whatever a
// backup file says, and keeps the ID of each one made. unsure is set when a create failed, which may still have made one.
type notificationGuard struct {
	ConnectAPI
	recipient string
	made      []string
	unsure    bool
}

func (g *notificationGuard) CreateNotification(ctx context.Context, in *connect.CreateNotificationInput, opts ...func(*connect.Options)) (*connect.CreateNotificationOutput, error) {
	if !slices.Equal(in.Recipients, []string{g.recipient}) {
		return nil, errors.New("the test makes a notification for the seeded user alone, so this one isn't made")
	}
	out, err := g.ConnectAPI.CreateNotification(ctx, in, opts...)
	if err != nil {
		g.unsure = true
		return nil, err
	}
	g.made = append(g.made, aws.ToString(out.NotificationId))
	return out, nil
}

// madeNotifications describes each notification of the instance the test made, a stopped run's too, by ID: those with
// its text in any language, and those of ids. It describes the rest after an error.
func madeNotifications(ctx context.Context, svc ConnectAPI, in *string, ids []string) (map[string]types.Notification, error) {
	cb := ConnectBackup{Svc: svc, ConnectInstance: types.Instance{Id: in}}
	all, err := cb.listNotifications(ctx)
	if err != nil {
		return nil, wrapf(err, "list notifications")
	}
	made := map[string]types.Notification{}
	var errs []error
	for _, n := range all {
		id := aws.ToString(n.Id)
		described, err := cb.describeNotification(ctx, n.Id)
		if err != nil {
			if !expected(err) { // else gone since it was listed
				errs = append(errs, wrapf(err, "describe a notification"))
			}
			continue
		}
		ours := slices.Contains(ids, id)
		for _, text := range described.Content {
			ours = ours || strings.HasPrefix(text, seedNotification)
		}
		if ours {
			made[id] = described
		}
	}
	return made, errors.Join(errs...)
}

// deleteMadeNotifications deletes the notifications of ids, listed or not, and every other one the test made, a stopped
// run's too. It goes on after an error.
func deleteMadeNotifications(ctx context.Context, svc *connect.Client, in *string, ids []string) error {
	made, err := madeNotifications(ctx, svc, in, ids)
	errs := []error{err}
	remove := slices.Clone(ids)
	for id := range made {
		if !slices.Contains(remove, id) {
			remove = append(remove, id)
		}
	}
	for _, id := range remove {
		_, err := svc.DeleteNotification(ctx, &connect.DeleteNotificationInput{InstanceId: in, NotificationId: aws.String(id)})
		if err != nil && !expected(err) {
			errs = append(errs, wrapf(err, "delete a notification"))
		}
	}
	return errors.Join(errs...)
}

// testNotificationRestore makes a notification (https://github.com/sethkor/connect-backup/issues/257) from a backup file,
// backs it up, changes it, restores it in place, deletes it and makes it again from the backup, once however often it's
// restored. Connect shows a notification to its recipients as soon as it's made, so its only recipient is the seeded
// user, whom no one signs in as, never the instance, which is everyone. It's skipped where the role is denied a call.
func testNotificationRestore(t *testing.T, e *awsEnv, s *seeded) {
	ctx, in := t.Context(), aws.String(e.source)
	must := func(what string, err error) {
		t.Helper()
		if err != nil {
			skipDenied(t, what, err)
			t.Fatalf("%s: %s", what, errorCode(err)) // the code alone: the logs are public, and a message can hold an ARN
		}
	}
	if s.userID == "" {
		t.Skip("the user a notification would be for isn't seeded")
	}
	user, err := e.connect.DescribeUser(ctx, &connect.DescribeUserInput{InstanceId: in, UserId: aws.String(s.userID)})
	must("describing the seeded user", err)
	recipient := aws.ToString(user.User.Arn)
	instance, isUser := strings.CutSuffix(recipient, "/agent/"+s.userID)
	if !isUser || aws.ToString(user.User.Username) != seedUser {
		t.Fatal("the seeded user's ARN isn't as expected, so no notification is made")
	}
	// A role that may not delete one makes none
	_, err = e.connect.DeleteNotification(ctx, &connect.DeleteNotificationInput{InstanceId: in, NotificationId: aws.String(notAnItem)})
	skipDenied(t, "deleting a notification", err)
	must("deleting a stopped run's notifications", deleteMadeNotifications(ctx, e.connect, in, nil))
	guard := &notificationGuard{ConnectAPI: e.connect, recipient: recipient}
	t.Cleanup(func() {
		if guard.unsure {
			time.Sleep(20 * time.Second) // one a failed create made may take a while to be listed
		}
		if err := deleteMadeNotifications(context.Background(), e.connect, in, guard.made); err != nil {
			t.Errorf("a test notification may be left in the instance, and the next run deletes it: %s", errorCode(err))
		}
	})

	content := map[string]string{notificationText: seedNotification + e.run, "fr_FR": "cbit é " + e.run}
	expires := time.Now().Add(2 * time.Hour).UTC().Truncate(time.Second)
	restore := func(source string) {
		t.Helper()
		cr := ConnectRestore{ConnectInstanceId: in, Config: e.cfg, Source: source, Element: Notifications,
			ConnectSvc: guard, S3Svc: e.s3}
		if err := cr.Restore(ctx); err != nil {
			skipDenied(t, "restoring a notification", err)
			t.Fatalf("restoring a notification: %s: %s", errorCode(err), identifier.ReplaceAllString(err.Error(), "…"))
		}
	}
	// wait looks every five seconds, for up to a minute, for the test's notifications to be as ok wants them
	wait := func(what string, ok func(map[string]types.Notification) bool) map[string]types.Notification {
		t.Helper()
		for try := range 12 {
			if try > 0 {
				time.Sleep(5 * time.Second)
			}
			made, err := madeNotifications(ctx, e.connect, in, guard.made)
			must("reading the notifications", err)
			if ok(made) {
				return made
			}
		}
		t.Fatalf("waited a minute for %s", what)
		return nil
	}
	none := func(made map[string]types.Notification) bool { return len(made) == 0 }
	one := func(made map[string]types.Notification) bool { return len(made) == 1 }
	only := func(made map[string]types.Notification) (string, types.Notification) {
		for id, n := range made {
			return id, n
		}
		return "", types.Notification{}
	}
	asBackedUp := func(what string, n types.Notification) {
		t.Helper()
		if n.Content[notificationText] != content[notificationText] || n.Content["fr_FR"] != content["fr_FR"] || len(n.Content) != 2 {
			t.Errorf("%s: its content isn't the backup's (%d languages)", what, len(n.Content))
		}
		if !slices.Equal(n.Recipients, []string{recipient}) {
			t.Fatalf("%s: it has %d recipients, want the seeded user alone", what, len(n.Recipients))
		}
		if n.Priority != types.NotificationPriorityLow || n.ExpiresAt == nil || !n.ExpiresAt.Equal(expires) || n.Tags["cbit"] != "yes" {
			t.Errorf("%s: priority %s, expiry %v and %d tags; want LOW, %v and the cbit tag", what, n.Priority, n.ExpiresAt, len(n.Tags), expires)
		}
	}

	wait("a stopped run's notifications to be gone", none)

	// One the instance doesn't have, so it's made
	data, err := encodeBackup(types.Notification{Id: aws.String(notAnItem), Arn: aws.String(instance + "/notification/" + notAnItem),
		Content: content, Recipients: []string{recipient}, Priority: types.NotificationPriorityLow, ExpiresAt: &expires,
		Tags: map[string]string{"cbit": "yes"}})
	if err != nil {
		t.Fatal(err)
	}
	first := filepath.Join(t.TempDir(), "notification.json")
	if err := os.WriteFile(first, data, 0o600); err != nil {
		t.Fatal(err)
	}
	restore(first)
	id, n := only(wait("the notification made to be listed", one))
	asBackedUp("made", n)
	_, err = e.connect.DescribeNotification(ctx, &connect.DescribeNotificationInput{InstanceId: in, NotificationId: aws.String(id)})
	checkTimesStillNeeded(t, "notification", "notificationReader", err)

	root := t.TempDir()
	files := &FileWriter{BasePath: root}
	if err := files.init(e.source); err != nil {
		t.Fatal(err)
	}
	cb := ConnectBackup{Svc: e.connect, ConnectInstance: types.Instance{Id: in}, TheWriter: files}
	must("backing up the notifications", cb.backupNotifications(ctx))
	source := filepath.Join(root, e.source, string(Notifications), safeFileName(id))

	changed := seedNotification + "changed " + e.run
	_, err = e.connect.UpdateNotificationContent(ctx, &connect.UpdateNotificationContentInput{InstanceId: in, NotificationId: aws.String(id),
		Content: map[string]string{notificationText: changed}})
	must("changing the notification", err)
	// Without this, a change that never took would pass as restored
	wait("the change to show", func(made map[string]types.Notification) bool { return made[id].Content[notificationText] == changed })
	restore(source)
	made := wait("the notification to be restored in place", func(made map[string]types.Notification) bool {
		return made[id].Content[notificationText] == content[notificationText]
	})
	if len(made) != 1 {
		t.Errorf("restored in place: there are %d notifications, want the one", len(made))
	}
	asBackedUp("restored in place", made[id])

	_, err = e.connect.DeleteNotification(ctx, &connect.DeleteNotificationInput{InstanceId: in, NotificationId: aws.String(id)})
	must("deleting the notification", err)
	wait("the notification to be gone", none)
	restore(source)
	again, n := only(wait("the notification made again to be listed", one))
	if again == id {
		t.Error("made again: it has the ID of the one deleted")
	}
	asBackedUp("made again", n)
	restore(source)
	if len(guard.made) != 2 {
		t.Errorf("%d notifications were made, want 2: restoring the same file again makes no other", len(guard.made))
	}
}
