package connect_backup

import (
	"bytes"
	"context"
	"io"
	"regexp"

	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/smithy-go/middleware"
	smithyhttp "github.com/aws/smithy-go/transport/http"
)

// Connect's ListContactFlowVersions gives each version's number as a string ("Version":"1"), where its API model, and
// so the SDK, has a number: the SDK fails to read the answer ("deserialization failed, expected number, got "1"",
// seen against Connect on 2026-12-22 with SDK v1.223.0). versionLister lists flow and module versions with the numbers
// put right before the SDK reads them. An answer that has numbers already is left as it is.
//
// TODO: remove this file, its test and versionLister's uses once the SDK reads Connect's answer. SDK v1.224.1 still
// can't. The integration run lists versions without it and says when it's no longer needed
// (checkVersionNumbersStillNeeded).
type versionLister struct{ ConnectAPI }

func (l versionLister) ListContactFlowVersions(ctx context.Context, in *connect.ListContactFlowVersionsInput, opts ...func(*connect.Options)) (*connect.ListContactFlowVersionsOutput, error) {
	return l.ConnectAPI.ListContactFlowVersions(ctx, in, append(opts, readVersionNumbers)...)
}

func (l versionLister) ListContactFlowModuleVersions(ctx context.Context, in *connect.ListContactFlowModuleVersionsInput, opts ...func(*connect.Options)) (*connect.ListContactFlowModuleVersionsOutput, error) {
	return l.ConnectAPI.ListContactFlowModuleVersions(ctx, in, append(opts, readVersionNumbers)...)
}

// quotedVersion is a Version member holding a number as a string. Text can't match: a quote within it is escaped.
var quotedVersion = regexp.MustCompile(`"Version"\s*:\s*"([0-9]+)"`)

// readVersionNumbers is the request option that rewrites the response's quotedVersions as numbers
func readVersionNumbers(o *connect.Options) {
	o.APIOptions = append(o.APIOptions, func(stack *middleware.Stack) error {
		// After: nearest the response, so before the SDK's own reading of it
		return stack.Deserialize.Add(middleware.DeserializeMiddlewareFunc("connectBackupVersionNumbers",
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
				body = quotedVersion.ReplaceAll(body, []byte(`"Version":$1`))
				resp.Body, resp.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
				return out, metadata, nil
			}), middleware.After)
	})
}
