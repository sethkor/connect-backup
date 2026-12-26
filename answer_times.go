package connect_backup

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/connect"
)

// Connect gives the times of a workspace (ListWorkspaces, DescribeWorkspace) and of a notification (ListNotifications,
// DescribeNotification) as strings, where its API model, and so the SDK, has a number of seconds: the SDK fails to read
// the answer, so none could be backed up or restored (seen against Connect on 2026-12-26 with SDK v1.224.1, a number in
// quotes such as "1.700000000999E9"). workspaceReader and notificationReader read them with the times put right before
// the SDK reads them. An answer that has numbers already is left as it is.
//
// TODO: remove each reader and its uses once the SDK reads Connect's answer, and this file and its test with the last. The
// integration run describes one of each without its reader and says when that's no longer needed (checkTimesStillNeeded).
type workspaceReader struct{ ConnectAPI }

func (r workspaceReader) ListWorkspaces(ctx context.Context, in *connect.ListWorkspacesInput, opts ...func(*connect.Options)) (*connect.ListWorkspacesOutput, error) {
	return r.ConnectAPI.ListWorkspaces(ctx, in, append(opts, readWorkspaceTimes)...)
}

func (r workspaceReader) DescribeWorkspace(ctx context.Context, in *connect.DescribeWorkspaceInput, opts ...func(*connect.Options)) (*connect.DescribeWorkspaceOutput, error) {
	return r.ConnectAPI.DescribeWorkspace(ctx, in, append(opts, readWorkspaceTimes)...)
}

type notificationReader struct{ ConnectAPI }

func (r notificationReader) ListNotifications(ctx context.Context, in *connect.ListNotificationsInput, opts ...func(*connect.Options)) (*connect.ListNotificationsOutput, error) {
	return r.ConnectAPI.ListNotifications(ctx, in, append(opts, readNotificationTimes)...)
}

func (r notificationReader) DescribeNotification(ctx context.Context, in *connect.DescribeNotificationInput, opts ...func(*connect.Options)) (*connect.DescribeNotificationOutput, error) {
	return r.ConnectAPI.DescribeNotification(ctx, in, append(opts, readNotificationTimes)...)
}

// The request options that rewrite the response's times as numbers
var (
	readWorkspaceTimes = rewriteAnswer("connectBackupWorkspaceTimes",
		numberTimes("Workspace", "WorkspaceSummaryList", "LastModifiedTime"))
	readNotificationTimes = rewriteAnswer("connectBackupNotificationTimes",
		numberTimes("Notification", "NotificationSummaryList", "CreatedAt", "ExpiresAt", "LastModifiedTime"))
)

// numberTimes makes the function that gives an answer body with the times of its items, the one under the member one and
// each under list, a number, where they're a string that holds a time or a number. Only the items' own: a tag can have
// that name too. Anything else is left for the SDK to read, or to say what's wrong with it.
func numberTimes(one, list string, times ...string) func([]byte) []byte {
	return func(body []byte) []byte {
		var answer map[string]json.RawMessage
		if json.Unmarshal(body, &answer) != nil {
			return body
		}
		changed := false
		number := func(item map[string]json.RawMessage) {
			for _, member := range times {
				var text string
				if json.Unmarshal(item[member], &text) != nil {
					continue
				}
				if seconds, ok := epochSeconds(text); ok {
					item[member], changed = json.RawMessage(seconds), true
				}
			}
		}
		put := func(member string, v any) {
			if data, err := json.Marshal(v); err == nil {
				answer[member] = data
			}
		}
		var item map[string]json.RawMessage
		if json.Unmarshal(answer[one], &item) == nil && item != nil {
			number(item)
			put(one, item)
		}
		var items []map[string]json.RawMessage
		if json.Unmarshal(answer[list], &items) == nil && items != nil {
			for _, i := range items {
				number(i)
			}
			put(list, items)
		}
		if !changed {
			return body
		}
		data, err := json.Marshal(answer)
		if err != nil {
			return body
		}
		return data
	}
}

// epochSeconds is text, a time or a number of seconds, as a JSON number of seconds, to the millisecond as the SDK reads it
func epochSeconds(text string) (string, bool) {
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05Z0700"} { // each takes a fraction of a second too
		if at, err := time.Parse(layout, text); err == nil {
			return strconv.FormatFloat(float64(at.UnixMilli())/1000, 'f', -1, 64), true
		}
	}
	if json.Valid([]byte(text)) {
		if _, err := strconv.ParseFloat(text, 64); err == nil {
			return text, true
		}
	}
	return "", false
}
