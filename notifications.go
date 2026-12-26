package connect_backup

import (
	"context"
	"errors"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// backupNotifications writes each notification to its own file, named for its ID (it has no name), as
// DescribeNotification gives it: its text in each language, its recipients by ARN, its priority and when it expires
func (cb ConnectBackup) backupNotifications(ctx context.Context) error {
	return backupListed(cb, Notifications, "Notifications", func() ([]types.Notification, error) {
		return cb.listNotifications(ctx)
	}, func(n types.Notification) error {
		id := aws.ToString(n.Id)
		described, err := cb.describeNotification(ctx, n.Id)
		if err != nil {
			return cb.describeFailed(Notifications, err, "describe notification %s", id)
		}
		return cb.wrote(Notifications, cb.TheWriter.write(described), "notification %s", id)
	})
}

// describeNotification gives a notification as DescribeNotification does
func (cb ConnectBackup) describeNotification(ctx context.Context, id *string) (types.Notification, error) {
	o, err := notificationReader{cb.Svc}.DescribeNotification(ctx, &connect.DescribeNotificationInput{
		InstanceId: cb.ConnectInstance.Id, NotificationId: id,
	})
	if err != nil {
		return types.Notification{}, err
	}
	if o.Notification == nil || o.Notification.Id == nil {
		return types.Notification{}, errors.New("no notification in the answer")
	}
	return *o.Notification, nil
}

// listNotifications lists every notification. The SDK has no paginator for ListNotifications.
func (cb ConnectBackup) listNotifications(ctx context.Context) ([]types.Notification, error) {
	var all []types.Notification
	var next *string
	for {
		o, err := notificationReader{cb.Svc}.ListNotifications(ctx, &connect.ListNotificationsInput{
			InstanceId: cb.ConnectInstance.Id, MaxResults: aws.Int32(listPage), NextToken: next,
		})
		if err != nil {
			return all, err
		}
		all = append(all, o.NotificationSummaryList...)
		if aws.ToString(o.NextToken) == "" {
			return all, nil
		}
		next = o.NextToken
	}
}
