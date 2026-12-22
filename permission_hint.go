package connect_backup

import (
	"errors"
	"regexp"

	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// releaseVersion is a release's version, as the build sets it: a local build's isn't one
var releaseVersion = regexp.MustCompile(`^\d+\.\d+\.\d+$`)

// PermissionHint says where to read which IAM actions version needs, when err, a backup's or restore's failure, holds a
// call Connect denied: a new version calls more of Connect than the one the role was set up for. "" for any other
// error. version is the release's, without its v; for anything else the hint points at master's README.
func PermissionHint(err error, version string) string {
	var denied *types.AccessDeniedException
	if !errors.As(err, &denied) {
		return ""
	}
	ref := "master"
	if releaseVersion.MatchString(version) {
		ref = "v" + version
	}
	return "Connect denied a call. If you've just upgraded, this version may need IAM actions your role doesn't have yet. " +
		"What each version adds, and the whole policy: https://github.com/sethkor/connect-backup/blob/" + ref + "/README.md#upgrading"
}
