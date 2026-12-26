package connect_backup

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/connect"
)

// Connect's ListWorkspaces and DescribeWorkspace give a workspace's LastModifiedTime as a string, where its API model,
// and so the SDK, has a number of seconds: the SDK fails to read the answer, so no workspace could be backed up or
// restored (seen against Connect on 2026-12-26 with SDK v1.224.1). workspaceReader reads workspaces with the times put
// right before the SDK reads them. An answer that has numbers already is left as it is.
//
// TODO: remove this file, its test and workspaceReader's uses once the SDK reads Connect's answer. The integration run
// describes a workspace without it and says when it's no longer needed (checkWorkspaceTimesStillNeeded).
type workspaceReader struct{ ConnectAPI }

func (r workspaceReader) ListWorkspaces(ctx context.Context, in *connect.ListWorkspacesInput, opts ...func(*connect.Options)) (*connect.ListWorkspacesOutput, error) {
	return r.ConnectAPI.ListWorkspaces(ctx, in, append(opts, readWorkspaceTimes)...)
}

func (r workspaceReader) DescribeWorkspace(ctx context.Context, in *connect.DescribeWorkspaceInput, opts ...func(*connect.Options)) (*connect.DescribeWorkspaceOutput, error) {
	return r.ConnectAPI.DescribeWorkspace(ctx, in, append(opts, readWorkspaceTimes)...)
}

// readWorkspaceTimes is the request option that rewrites the response's workspace times as numbers
var readWorkspaceTimes = rewriteAnswer("connectBackupWorkspaceTimes", numberWorkspaceTimes)

// numberWorkspaceTimes gives the answer body with the LastModifiedTime of each workspace a number, where it's a string
// that holds a time or a number. Only the workspaces' own: a tag can have that name too. Anything else is left for the
// SDK to read, or to say what's wrong with it.
func numberWorkspaceTimes(body []byte) []byte {
	var answer map[string]json.RawMessage
	if json.Unmarshal(body, &answer) != nil {
		return body
	}
	changed := false
	number := func(workspace map[string]json.RawMessage) {
		const member = "LastModifiedTime"
		var text string
		if json.Unmarshal(workspace[member], &text) != nil {
			return
		}
		if seconds, ok := epochSeconds(text); ok {
			workspace[member], changed = json.RawMessage(seconds), true
		}
	}
	put := func(member string, v any) {
		if data, err := json.Marshal(v); err == nil {
			answer[member] = data
		}
	}
	var one map[string]json.RawMessage
	if json.Unmarshal(answer["Workspace"], &one) == nil && one != nil {
		number(one)
		put("Workspace", one)
	}
	var list []map[string]json.RawMessage
	if json.Unmarshal(answer["WorkspaceSummaryList"], &list) == nil && list != nil {
		for _, w := range list {
			number(w)
		}
		put("WorkspaceSummaryList", list)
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
