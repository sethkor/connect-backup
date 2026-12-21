package connect_backup

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/service/connect"
)

// TagResource records its input in calls and fails with errs["TagResource"]
func (f *fakeConnect) TagResource(_ context.Context, in *connect.TagResourceInput, _ ...func(*connect.Options)) (*connect.TagResourceOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.TagResourceOutput{}, f.errs["TagResource"]
}
