package connect_backup

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// notificationHTTPClient answers a list or a describe of notifications with at as each one's times
type notificationHTTPClient struct{ at string }

func (c notificationHTTPClient) Do(r *http.Request) (*http.Response, error) {
	notification := `{"Arn":"arn","Id":"id","Content":{"en_US":"a <b>notice</b> & more"},"Recipients":["user"],"CreatedAt":` + c.at +
		`,"ExpiresAt":` + c.at + `,"LastModifiedTime":` + c.at + `,"Tags":{"ExpiresAt":"2020-01-01T00:00:00Z"}}`
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Request: r,
		Body: io.NopCloser(strings.NewReader(`{"Notification":` + notification + `,"NotificationSummaryList":[` + notification + `]}`))}, nil
}

// TestReadNotificationTimes checks a notification is listed and described whether Connect gives its times as strings or
// as numbers, with the rest of the answer as it was, and that a string that's no time still fails
func TestReadNotificationTimes(t *testing.T) {
	want := time.UnixMilli(1700000000999)
	for at, reads := range map[string]bool{`1700000000.999`: true, `"1.700000000999E9"`: true, `"2023-11-14T22:13:20.999Z"`: true,
		`"yesterday"`: false} {
		t.Run(at, func(t *testing.T) {
			cb := ConnectBackup{ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
				Svc: connect.New(connect.Options{Region: "eu-west-1", Retryer: aws.NopRetryer{},
					Credentials: credentials.NewStaticCredentialsProvider("AKIDEXAMPLE", "SECRETEXAMPLE", ""),
					HTTPClient:  notificationHTTPClient{at}})}
			list, listErr := cb.listNotifications(context.Background())
			one, oneErr := cb.describeNotification(context.Background(), aws.String("id"))
			if !reads {
				if listErr == nil || oneErr == nil {
					t.Fatalf("list: %v, describe: %v; want both to fail", listErr, oneErr)
				}
				return
			}
			if listErr != nil || oneErr != nil || len(list) != 1 {
				t.Fatalf("list: %v, describe: %v, %d listed; want one", listErr, oneErr, len(list))
			}
			for _, n := range append(list, one) {
				for _, got := range []*time.Time{n.CreatedAt, n.ExpiresAt, n.LastModifiedTime} {
					if !aws.ToTime(got).Equal(want) {
						t.Errorf("a time is %v, want %v", got, want)
					}
				}
				if n.Content["en_US"] != "a <b>notice</b> & more" || n.Tags["ExpiresAt"] != "2020-01-01T00:00:00Z" {
					t.Errorf("content %v and tags %v; want them as they were", n.Content, n.Tags)
				}
			}
		})
	}
}

// workspaceHTTPClient answers a list or a describe of workspaces with modified as each one's LastModifiedTime
type workspaceHTTPClient struct{ modified string }

func (c workspaceHTTPClient) Do(r *http.Request) (*http.Response, error) {
	workspace := `{"Arn":"arn","Id":"id","Name":"a <name> & more","LastModifiedTime":` + c.modified +
		`,"Tags":{"LastModifiedTime":"2020-01-01T00:00:00Z"}}`
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Request: r,
		Body: io.NopCloser(strings.NewReader(`{"Workspace":` + workspace + `,"WorkspaceSummaryList":[` + workspace + `,` +
			workspace + `],"NextToken":"next"}`))}, nil
}

// TestReadWorkspaceTimes checks a workspace is read whether Connect gives its time as a string or as a number, with the
// rest of the answer as it was, and that a string that's no time still fails
func TestReadWorkspaceTimes(t *testing.T) {
	want := time.UnixMilli(1700000000999)
	for _, tt := range []struct {
		modified string
		want     time.Time
		fails    bool
	}{
		{modified: `1700000000.999`, want: want},
		{modified: `"1700000000.999"`, want: want},
		{modified: `"1.700000000999E9"`, want: want},
		{modified: `"2023-11-14T22:13:20.999Z"`, want: want},
		{modified: `"2023-11-14T22:13:20.999123456Z"`, want: want},
		{modified: `"2023-11-15T08:13:20.999+10:00"`, want: want},
		{modified: `"2023-11-14T22:13:20.999+0000"`, want: want},
		{modified: `"2023-11-14T22:13:20Z"`, want: time.Unix(1700000000, 0)},
		{modified: `"yesterday"`, fails: true},
		{modified: `""`, fails: true},
	} {
		t.Run(tt.modified, func(t *testing.T) {
			svc := workspaceReader{connect.New(connect.Options{Region: "eu-west-1", Retryer: aws.NopRetryer{},
				Credentials: credentials.NewStaticCredentialsProvider("AKIDEXAMPLE", "SECRETEXAMPLE", ""),
				HTTPClient:  workspaceHTTPClient{tt.modified}})}
			in := aws.String(testInstanceID)
			list, listErr := svc.ListWorkspaces(context.Background(), &connect.ListWorkspacesInput{InstanceId: in})
			one, oneErr := svc.DescribeWorkspace(context.Background(), &connect.DescribeWorkspaceInput{InstanceId: in, WorkspaceId: aws.String("id")})
			if tt.fails {
				if listErr == nil || oneErr == nil {
					t.Fatalf("list: %v, describe: %v; want both to fail", listErr, oneErr)
				}
				return
			}
			if listErr != nil || oneErr != nil {
				t.Fatalf("list: %v, describe: %v", listErr, oneErr)
			}
			if len(list.WorkspaceSummaryList) != 2 || aws.ToString(list.NextToken) != "next" {
				t.Fatalf("%d workspaces, next %q; want 2 and the token", len(list.WorkspaceSummaryList), aws.ToString(list.NextToken))
			}
			for _, w := range list.WorkspaceSummaryList {
				if !aws.ToTime(w.LastModifiedTime).Equal(tt.want) || aws.ToString(w.Name) != "a <name> & more" {
					t.Errorf("listed %q, changed %v; want %v", aws.ToString(w.Name), w.LastModifiedTime, tt.want)
				}
			}
			w := one.Workspace
			if !aws.ToTime(w.LastModifiedTime).Equal(tt.want) || aws.ToString(w.Name) != "a <name> & more" ||
				w.Tags["LastModifiedTime"] != "2020-01-01T00:00:00Z" {
				t.Errorf("described %q, changed %v, tags %v; want %v and the tag kept", aws.ToString(w.Name), w.LastModifiedTime, w.Tags, tt.want)
			}
		})
	}
}
