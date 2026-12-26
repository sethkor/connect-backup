package connect_backup

import (
	"maps"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// TestBackupNotificationsReadBack reads the notifications of every page back, as the describe gives them: the list's
// have no content here
func TestBackupNotificationsReadBack(t *testing.T) {
	out, cb, err := backupFake(t, &fakeConnect{})
	if err != nil {
		t.Fatal(err)
	}
	checkNewer(t, out, cb, Notifications, nil, len(testNotifications()), 0, 0)
	for _, want := range testNotifications() {
		var got types.Notification
		readBackup(t, out, Notifications, aws.ToString(want.Id), &got)
		if !maps.Equal(got.Content, want.Content) || len(got.Recipients) != 1 || got.Recipients[0] != want.Recipients[0] ||
			got.Priority != want.Priority || (got.ExpiresAt == nil) != (want.ExpiresAt == nil) {
			t.Errorf("read back %+v, want %+v", got, want)
		}
	}
}
