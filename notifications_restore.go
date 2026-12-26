package connect_backup

// Restoring notifications (https://github.com/sethkor/connect-backup/issues/257). Making a notification shows it to
// people, so one is restored only when its file is named, never by restore --all.

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// leaveNotifications says, when the backup has notifications, that a whole-backup restore leaves them alone
func (cr *ConnectRestore) leaveNotifications(ctx context.Context, m *mapper) error {
	files, err := m.files(ctx, joinSource(m.root, string(Notifications)))
	if err != nil {
		return fmt.Errorf("could not list the backup's %s: %w", Notifications, err)
	}
	if len(files) > 0 {
		m.say("Skipped %s: not restored by --all, as making one again shows it to people again (restore each file with "+
			"--type %s)", Notifications, Notifications)
	}
	return nil
}

// restoreNotification restores a notification file (as backupNotifications writes it). One the instance still has gets
// its content back, all Connect can change. One that's gone, or another instance's, is made again, which shows it to its
// recipients: only while it hasn't expired, and unless the instance has the same one already, so that a second restore
// doesn't show it twice. Every recipient is mapped before anything is written.
func (cr *ConnectRestore) restoreNotification(ctx context.Context) error {
	if cr.NewName != "" {
		return errors.New("--create doesn't apply to a notification, which has no name: restored without it, one the instance " +
			"doesn't have is made")
	}
	var n types.Notification
	if err := cr.readJSON(ctx, cr.Source, &n); err != nil {
		return err
	}
	if n.Id == nil || len(n.Content) == 0 {
		return errors.New("no Id and Content in notification source " + cr.Source)
	}
	id := *n.Id
	m := cr.mapper(n.Arn)
	svc := cr.connectAPI()

	if m.sameInstance() {
		out, err := svc.DescribeNotification(ctx, &connect.DescribeNotificationInput{InstanceId: cr.ConnectInstanceId, NotificationId: n.Id})
		if err == nil && out.Notification == nil {
			err = errors.New("Connect returned no notification")
		}
		if err == nil {
			return cr.updateNotification(ctx, svc, m, n, *out.Notification)
		}
		if !expected(err) {
			return fmt.Errorf("could not describe notification %s: %w", id, err)
		}
	}

	if err := canMakeNotification(n, time.Now()); err != nil {
		return fmt.Errorf("notification %s isn't in instance %s, and isn't made again: %w", id, m.target.id, err)
	}
	recipients, err := m.notificationRecipients(ctx, n.Recipients)
	if err != nil {
		return fmt.Errorf("notification %s: %w", id, err)
	}
	n.Recipients = recipients
	there, err := cr.sameNotification(ctx, svc, n)
	if err != nil {
		return fmt.Errorf("could not check whether instance %s has notification %s already: %w", m.target.id, id, err)
	}
	if there != "" {
		m.say("notification %s: the instance has the same one already, %s, so it isn't made again", id, there)
		return nil
	}
	m.warn("notification %s is made again, which shows it to its recipients (%d, where the whole instance counts as one)", id,
		len(recipients))
	made, err := svc.CreateNotification(ctx, &connect.CreateNotificationInput{
		InstanceId: cr.ConnectInstanceId, Content: n.Content, Recipients: recipients, ExpiresAt: n.ExpiresAt,
		Priority: types.ConfigurableNotificationPriority(n.Priority), Tags: restoredTags(n.Tags),
	})
	if err != nil {
		return fmt.Errorf("could not create notification %s: %w", id, err)
	}
	m.say("notification %s: made as %s", id, aws.ToString(made.NotificationId))
	return nil
}

// updateNotification restores the content of a notification the instance still has, current
func (cr *ConnectRestore) updateNotification(ctx context.Context, svc ConnectAPI, m *mapper, n, current types.Notification) error {
	m.say("notification %s: only its content is restored: Connect can't change its recipients, priority or expiry, and its "+
		"tags are left as they are", *n.Id)
	if maps.Equal(n.Content, current.Content) {
		return nil
	}
	if _, err := svc.UpdateNotificationContent(ctx, &connect.UpdateNotificationContentInput{
		InstanceId: cr.ConnectInstanceId, NotificationId: n.Id, Content: n.Content,
	}); err != nil {
		return fmt.Errorf("could not update the content of notification %s: %w", *n.Id, err)
	}
	return nil
}

// canMakeNotification refuses a notification that mustn't be made again at now, or can't be. One with no expiry in the
// backup is refused: Connect gives a new one with none a week from when it's made, so it may have expired long ago, and
// would be shown for another week.
func canMakeNotification(n types.Notification, now time.Time) error {
	switch {
	case n.ExpiresAt == nil:
		return errors.New("the backup doesn't say when it expires, so it may have expired already, and making it would show it again")
	case !n.ExpiresAt.After(now):
		return fmt.Errorf("it expired at %s, and making it would show it again", n.ExpiresAt.UTC().Format(time.RFC3339))
	case len(n.Recipients) == 0:
		return errors.New("the backup has no recipients for it")
	case !slices.Contains(types.ConfigurableNotificationPriority("").Values(), types.ConfigurableNotificationPriority(n.Priority)):
		return fmt.Errorf("its priority is %q, which Connect doesn't let anyone set", n.Priority)
	}
	return nil
}

// notificationRecipients maps a notification's recipients, users' ARNs or the instance's own. In another instance each
// must be the target's once mapped: anything else would leave the notification going to fewer people than it did.
func (m *mapper) notificationRecipients(ctx context.Context, recipients []string) ([]string, error) {
	var out []string
	var errs []error
	for _, r := range recipients {
		mapped, err := m.mapContent(ctx, &r)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if !m.sameInstance() {
			if i, ok := parseInstanceARN(*mapped); !ok || i.id != m.target.id {
				errs = append(errs, fmt.Errorf("%w: recipient %s isn't one of the backed-up instance's", ErrUnmapped, r))
				continue
			}
		}
		out = append(out, *mapped)
	}
	return out, errors.Join(errs...)
}

// sameNotification is the ID of a notification the instance has with n's content, recipients, priority and expiry, ""
// for none
func (cr *ConnectRestore) sameNotification(ctx context.Context, svc ConnectAPI, n types.Notification) (string, error) {
	list, err := (ConnectBackup{Svc: svc, ConnectInstance: types.Instance{Id: cr.ConnectInstanceId}}).listNotifications(ctx)
	if err != nil {
		return "", err
	}
	want := slices.Sorted(slices.Values(n.Recipients))
	for _, s := range list {
		out, err := svc.DescribeNotification(ctx, &connect.DescribeNotificationInput{InstanceId: cr.ConnectInstanceId, NotificationId: s.Id})
		if err != nil {
			if expected(err) {
				continue // gone since it was listed
			}
			return "", err
		}
		// Timestamps are to the second in a backup's file or Connect's answer
		if o := out.Notification; o != nil && maps.Equal(o.Content, n.Content) && o.Priority == n.Priority && o.ExpiresAt != nil &&
			o.ExpiresAt.Unix() == n.ExpiresAt.Unix() && slices.Equal(slices.Sorted(slices.Values(o.Recipients)), want) {
			return aws.ToString(s.Id), nil
		}
	}
	return "", nil
}
