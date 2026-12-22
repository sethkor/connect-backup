package connect_backup

import (
	"context"
	"fmt"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/arn"
	"github.com/aws/aws-sdk-go-v2/service/connect"
)

// Tags are backed up with each object: every Describe the backup makes returns the object's tags, so no
// ListTagsForResource is needed. Restore puts them back with these two helpers: restoredTags for a create call's Tags,
// and restoreTags for an object restored in place.
//
// Restore only adds and updates tags; it never removes one. A tag added since the backup (by a tag policy, a cost tool
// or by hand) is kept, and a backup that holds no tags, one of an untagged object or written before the object was
// tagged, changes no tags at all rather than strip every tag off the object.

// restoredTags is the backup's tags as Connect takes them: nil for none, and without the "aws:" keys AWS sets itself,
// which no caller may set
func restoredTags(tags map[string]string) map[string]string {
	var out map[string]string
	for k, v := range tags {
		if strings.HasPrefix(strings.ToLower(k), "aws:") {
			continue
		}
		if out == nil {
			out = map[string]string{}
		}
		out[k] = v
	}
	return out
}

// errTagsNotRestored starts restoreTags's errors. It's the last step of an in-place restore, so everything else is
// back by then: the message says so, and that connect:TagResource is what it needs.
const errTagsNotRestored = "restored, but could not restore its tags (connect:TagResource)"

// restoreTags puts the backup's tags on an object restored in place, with id the object written to and backedUpARN
// the backup's ARN for it, as the restore's last step. A backup with no tags makes no call, and nor does an object this
// restore has tagged already, made with its tags (--create-missing's first pass) or restored before.
func (cr *ConnectRestore) restoreTags(ctx context.Context, svc ConnectAPI, backedUpARN, id *string, tags map[string]string) error {
	want := restoredTags(tags)
	if len(want) == 0 || (cr.m != nil && cr.m.tagged[aws.ToString(id)]) {
		return nil
	}
	target, err := cr.tagTarget(ctx, backedUpARN, id)
	if err != nil {
		return fmt.Errorf("%s: %w", errTagsNotRestored, err)
	}
	if _, err := svc.TagResource(ctx, &connect.TagResourceInput{ResourceArn: aws.String(target), Tags: want}); err != nil {
		return fmt.Errorf("%s: %w", errTagsNotRestored, err)
	}
	if cr.m != nil {
		cr.m.setTagged(aws.ToString(id))
	}
	return nil
}

// tagTarget is the ARN of the object a restore writes to: the backup's ARN (instance/<instance>/<kind>/<id>) with the
// instance restored into and id in place of the backed-up ones. Restoring into another instance (remap.go), the
// partition, account and Region are the target instance's too, which may be in another account or Region.
func (cr *ConnectRestore) tagTarget(ctx context.Context, backedUpARN, id *string) (string, error) {
	a, err := arn.Parse(aws.ToString(backedUpARN))
	if err != nil {
		return "", fmt.Errorf("the backup's ARN %q: %w", aws.ToString(backedUpARN), err)
	}
	parts := strings.Split(a.Resource, "/")
	if len(parts) != 4 || parts[0] != "instance" {
		return "", fmt.Errorf("the backup's ARN %q isn't an instance's object's", aws.ToString(backedUpARN))
	}
	instance := aws.ToString(cr.ConnectInstanceId)
	// --instance may be the instance's ARN, which Connect's calls take too
	if in, err := arn.Parse(instance); err == nil {
		instance = strings.TrimPrefix(in.Resource, "instance/")
	}
	if instance == "" || aws.ToString(id) == "" {
		return "", fmt.Errorf("no instance or object ID to tag for %q", aws.ToString(backedUpARN))
	}
	parts[1], parts[3] = instance, aws.ToString(id)
	a.Resource = strings.Join(parts, "/")
	if m := cr.m; m != nil && !m.sameInstance() {
		target, err := m.targetInstance(ctx)
		if err != nil {
			return "", err
		}
		a.Partition, a.Region, a.AccountID = target.partition, target.region, target.account
	}
	return a.String(), nil
}
