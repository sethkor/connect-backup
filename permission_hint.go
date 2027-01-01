package connect_backup

import (
	"errors"
	"regexp"
	"slices"

	"github.com/aws/aws-sdk-go-v2/service/connect/types"
	"github.com/aws/smithy-go"
)

// releaseVersion is a release's version, as the build sets it: a local build's isn't one
var releaseVersion = regexp.MustCompile(`^\d+\.\d+\.\d+$`)

// holdsDenial reports whether any error in err, joined ones included, is AWS denying a call with the code Connect and
// Lex use, AccessDeniedException, whichever service sent it (S3's, AccessDenied, isn't one). It goes by the code since Lex's
// SDK has no type for it, and looks at each error since errors.As would stop at the first API error.
func holdsDenial(err error) bool {
	switch e := err.(type) {
	case nil:
		return false
	case smithy.APIError:
		return e.ErrorCode() == (&types.AccessDeniedException{}).ErrorCode()
	case interface{ Unwrap() []error }:
		return slices.ContainsFunc(e.Unwrap(), holdsDenial)
	}
	return holdsDenial(errors.Unwrap(err))
}

// PermissionHint says where to read which IAM actions version needs, when err, a backup's or restore's failure, holds a
// call that was denied (holdsDenial): a new version makes more calls than the one the role was set up for. "" for any other
// error. version is the release's, without its v; for anything else the hint points at master's README.
func PermissionHint(err error, version string) string {
	if !holdsDenial(err) {
		return ""
	}
	ref := "master"
	if releaseVersion.MatchString(version) {
		ref = "v" + version
	}
	return "AWS denied a call. If you've just upgraded, this version may need IAM actions your role doesn't have yet. " +
		"What each version adds, and the whole policy: https://github.com/sethkor/connect-backup/blob/" + ref + "/README.md#upgrading"
}
