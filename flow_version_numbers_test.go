package connect_backup

import (
	"context"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// versionsHTTPClient answers a list of flow or module versions as Connect does, each number a string, or as its API
// model says, a number
type versionsHTTPClient struct{ version string }

func (c versionsHTTPClient) Do(r *http.Request) (*http.Response, error) {
	list := `SummaryList":[{"Arn":"arn","Version":` + c.version + `,"VersionDescription":"a \"Version\":\"9\""}]`
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Request: r,
		Body: io.NopCloser(strings.NewReader(`{"ContactFlowVersion` + list + `,"ContactFlowModuleVersion` + list + `}`))}, nil
}

// TestListVersionsQuotedNumbers checks a list of versions is read whether Connect gives their numbers as strings or as
// numbers
func TestListVersionsQuotedNumbers(t *testing.T) {
	for _, version := range []string{`"12"`, `12`} {
		cb := ConnectBackup{ConnectInstance: types.Instance{Id: aws.String(testInstanceID)}, Svc: connect.New(connect.Options{
			Region: "eu-west-1", Credentials: credentials.NewStaticCredentialsProvider("AKIDEXAMPLE", "SECRETEXAMPLE", ""),
			HTTPClient: versionsHTTPClient{version}, Retryer: aws.NopRetryer{},
		})}
		for kind, list := range map[string]func(context.Context, *string) ([]*int64, error){
			"flow": cb.flowVersionCalls().versions, "module": cb.flowModuleVersionCalls().versions,
		} {
			got, err := list(context.Background(), aws.String(testFlowID))
			if err != nil {
				t.Errorf("%s versions given as %s: %v", kind, version, err)
				continue
			}
			if !slices.Equal(aws.ToInt64Slice(got), []int64{12}) {
				t.Errorf("%s versions given as %s: %v, want 12", kind, version, aws.ToInt64Slice(got))
			}
		}
	}
}
