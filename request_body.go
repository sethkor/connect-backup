package connect_backup

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"

	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/smithy-go/middleware"
	smithyhttp "github.com/aws/smithy-go/transport/http"
)

// The SDK holds some numbers as a plain int32 and leaves a zero out of the request, where Connect takes a missing one
// as something else. The request options that put the zeros back (sendZeroScores, sendZeroTimes) edit the request's
// body with editBody and editJSON.

// editBody has edit change the body of the request o is for, before it's signed. id names the step.
func editBody(o *connect.Options, id string, edit func([]byte) ([]byte, error)) {
	o.APIOptions = append(o.APIOptions, func(stack *middleware.Stack) error {
		return stack.Build.Add(middleware.BuildMiddlewareFunc(id,
			func(ctx context.Context, in middleware.BuildInput, next middleware.BuildHandler) (
				middleware.BuildOutput, middleware.Metadata, error) {
				req, ok := in.Request.(*smithyhttp.Request)
				if !ok || req.GetStream() == nil {
					return next.HandleBuild(ctx, in)
				}
				body, err := io.ReadAll(req.GetStream())
				if err != nil {
					return middleware.BuildOutput{}, middleware.Metadata{}, err
				}
				if body, err = edit(body); err != nil {
					return middleware.BuildOutput{}, middleware.Metadata{}, err
				}
				r, err := req.SetStream(bytes.NewReader(body))
				if err != nil {
					return middleware.BuildOutput{}, middleware.Metadata{}, err
				}
				r.ContentLength = int64(len(body))
				in.Request = r
				return next.HandleBuild(ctx, in)
			}), middleware.Before)
	})
}

// editJSON is body, a request's JSON object, as edit changes it. Numbers pass through as they were written, and text
// isn't HTML-escaped.
func editJSON(body []byte, edit func(map[string]any)) ([]byte, error) {
	var v map[string]any
	d := json.NewDecoder(bytes.NewReader(body))
	d.UseNumber()
	if err := d.Decode(&v); err != nil {
		return nil, fmt.Errorf("request body: %w", err)
	}
	edit(v)
	var out bytes.Buffer
	e := json.NewEncoder(&out)
	e.SetEscapeHTML(false)
	if err := e.Encode(v); err != nil {
		return nil, fmt.Errorf("request body: %w", err)
	}
	return bytes.TrimSuffix(out.Bytes(), []byte("\n")), nil
}
