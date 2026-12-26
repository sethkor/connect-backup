package connect_backup

import (
	"bytes"
	"context"
	"io"

	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/smithy-go/middleware"
	smithyhttp "github.com/aws/smithy-go/transport/http"
)

// rewriteAnswer is the request option that puts Connect's answer through rewrite before the SDK reads it, for an answer
// that isn't as Connect's API model, and so the SDK, has it. name is the step's, unique in a request.
func rewriteAnswer(name string, rewrite func([]byte) []byte) func(*connect.Options) {
	return func(o *connect.Options) {
		o.APIOptions = append(o.APIOptions, func(stack *middleware.Stack) error {
			// After: nearest the response, so before the SDK's own reading of it
			return stack.Deserialize.Add(middleware.DeserializeMiddlewareFunc(name,
				func(ctx context.Context, in middleware.DeserializeInput, next middleware.DeserializeHandler) (
					middleware.DeserializeOutput, middleware.Metadata, error) {
					out, metadata, err := next.HandleDeserialize(ctx, in)
					resp, ok := out.RawResponse.(*smithyhttp.Response)
					if err != nil || !ok || resp.Body == nil {
						return out, metadata, err
					}
					body, err := io.ReadAll(resp.Body)
					_ = resp.Body.Close()
					if err != nil {
						return out, metadata, err
					}
					body = rewrite(body)
					resp.Body, resp.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
					return out, metadata, nil
				}), middleware.After)
		})
	}
}
