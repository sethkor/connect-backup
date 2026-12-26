package connect_backup

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

const (
	testNotificationID      = "00000000-0000-0000-0000-0000000001d1"
	testOtherNotificationID = "00000000-0000-0000-0000-0000000001d2"
)

// testNotifications are the instance's notifications: one to a user, in two languages, and one to everyone
func testNotifications() []types.Notification {
	return []types.Notification{
		{
			Arn: aws.String(testInstanceArn + "/notification/" + testNotificationID), Content: map[string]string{
				"en_US": "Example <b>notice</b>", "fr_FR": "Avis d'exemple é"}, CreatedAt: aws.Time(testTime),
			ExpiresAt: aws.Time(testTime.AddDate(0, 0, 7)), Id: aws.String(testNotificationID), LastModifiedTime: aws.Time(testTime),
			Priority: types.NotificationPriorityHigh, Recipients: []string{testInstanceArn + "/agent/" + testUserID},
			Tags: map[string]string{"team": "example"},
		},
		{
			Arn: aws.String(testInstanceArn + "/notification/" + testOtherNotificationID), Content: map[string]string{"en_US": "Example"},
			Id: aws.String(testOtherNotificationID), LastModifiedTime: aws.Time(testTime), Priority: types.NotificationPriorityLow,
			Recipients: []string{testInstanceArn},
		},
	}
}

// ListNotifications lists the notifications one to a page, by ID and ARN alone, so the backup must follow NextToken and
// describe each
func (f *fakeConnect) ListNotifications(_ context.Context, in *connect.ListNotificationsInput, _ ...func(*connect.Options)) (*connect.ListNotificationsOutput, error) {
	if err := f.errs["ListNotifications"]; err != nil {
		return nil, err
	}
	if err := f.errs["ListNotifications later page"]; err != nil && in.NextToken != nil {
		return nil, err
	}
	if err := checkList(in.InstanceId, in.MaxResults); err != nil {
		return nil, err
	}
	var pages [][]types.Notification
	for _, n := range testNotifications() {
		pages = append(pages, []types.Notification{{Arn: n.Arn, Id: n.Id, LastModifiedTime: n.LastModifiedTime}})
	}
	page, next, err := pageOf(pages, in.NextToken)
	if err != nil {
		return nil, err
	}
	return &connect.ListNotificationsOutput{NotificationSummaryList: page, NextToken: next}, nil
}

func (f *fakeConnect) DescribeNotification(_ context.Context, in *connect.DescribeNotificationInput, _ ...func(*connect.Options)) (*connect.DescribeNotificationOutput, error) {
	if err := f.errs["DescribeNotification"]; err != nil {
		return nil, err
	}
	if f.noNewerTypeInAnswer {
		return &connect.DescribeNotificationOutput{}, nil
	}
	for _, n := range testNotifications() {
		if aws.ToString(n.Id) == aws.ToString(in.NotificationId) {
			return &connect.DescribeNotificationOutput{Notification: &n}, inInstance(in.InstanceId)
		}
	}
	return nil, &types.ResourceNotFoundException{Message: aws.String("fake: no such notification")}
}
