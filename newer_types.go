package connect_backup

// What the newer object types (https://github.com/sethkor/connect-backup/issues/127) share: each is a list, then a
// describe of each item, of a feature an instance or Region may not have

import (
	"context"
	"errors"
	"reflect"

	"github.com/aws/smithy-go"
)

// The page sizes these types' lists ask for: listPage for a list of items, contentPage for a list of what's in one. The
// API reference has a size as optional and allows at least 100, but Connect has refused both a list without one and one
// over a limit the reference doesn't give (email_addresses.go), and a list of items it refuses would be taken for a
// missing feature (featureMissing). So items ask for well under the limit, and a table's values, of which there can be
// many, for more.
const (
	listPage    = 50
	contentPage = 100
)

// allPages is every item of every page p lists, items giving a page's: an empty list, not nil, when there are none.
// With an error it's the items of the pages before the one that failed.
func allPages[O, T any](ctx context.Context, p paginator[O], items func(O) []T) ([]T, error) {
	all := []T{}
	err := eachPage(ctx, p, func(o O) { all = append(all, items(o)...) })
	return all, err
}

// wholeList is allPages for a list that's part of an item: nil with an error, so the item's file leaves it out
func wholeList[O, T any](ctx context.Context, p paginator[O], items func(O) []T) ([]T, error) {
	all, err := allPages(ctx, p, items)
	if err != nil {
		return nil, err
	}
	return all, nil
}

// deletedSince is describe's error when an item was deleted after it was described: a list of what's in it, whose errors
// errs are, didn't find it, and neither does describe, which describes it again. It's nil when the item is still there: a
// list that finds nothing is then a failure like any other, or the item would be skipped by every backup.
func deletedSince(describe func() error, errs ...error) error {
	for _, err := range errs {
		if err != nil && expected(err) {
			if again := describe(); again != nil && expected(again) {
				return again
			}
			return nil
		}
	}
	return nil
}

// featureMissing reports whether err, from listing a type, is Connect saying the instance or Region hasn't the feature,
// not that the list failed: it refuses the request (notAvailable), finds nothing for an instance that's there, or
// doesn't know the call. Access denied isn't taken as that: a role without the permission is answered the same.
func featureMissing(err error) bool {
	var apiErr smithy.APIError
	return notAvailable(err) || expected(err) || errors.As(err, &apiErr) && apiErr.ErrorCode() == "UnknownOperationException"
}

// backupListed backs up each item list gives with one. A list Connect refuses for want of the feature (featureMissing)
// is logged and counted as skipped, with a warning when Connect only calls the request invalid, which it could for another
// reason. Any other failure of it, a refusal after an item was listed included, is returned, once the items listed before
// it are backed up. title names the type in the log.
func backupListed[T any](cb ConnectBackup, kind ConnectElement, title string, list func() ([]T, error), one func(T) error) error {
	cb.start(kind, title)
	items, err := list()
	if err != nil && len(items) == 0 && featureMissing(err) {
		// Not listed in the manifest when Connect only refuses the request: files of an earlier backup may be current then
		if !notAvailable(err) {
			cb.seen.listed(kind)
		}
		cb.skipf(kind, "%s, which Connect doesn't offer this instance: %v", kind, err)
		if notAvailable(err) {
			cb.warnf("The backup has no %s: Connect refused to list them, which is taken as this instance not having the feature. If it has some, please report this.", kind)
		}
		return nil
	}
	var errs []error
	for _, item := range items {
		errs = append(errs, one(item))
	}
	return errors.Join(append(errs, cb.listed(kind, err, "list "+string(kind)))...)
}

// savedAndPublished is the two contents an item can have, as Connect holds them: the newest, saved or published, and
// the last published
type savedAndPublished[T any] struct {
	newest    *T
	published *T // nil when it's the newest, or there is none
	// refused is Connect's refusal to give the published content of an item it lists as published: the item is incomplete
	refused error
	// unpublished is that refusal for an item listed as saved, which is taken as never published
	unpublished error
}

// describeBoth describes an item's saved content and its published one. Connect refuses, or doesn't find, one that isn't
// there. When only one is, it's the newest; when both are and same says they match, the published one is. An item with
// neither gives Connect's answer as the error. listedPublished is whether the list has the item as published: its
// published content is then there to be had, so refused is set when Connect won't give it, unless the item has been
// deleted meanwhile, which is the error.
func describeBoth[T any](describe func(saved bool) (*T, error), listedPublished bool, same func(saved, published T) bool) (savedAndPublished[T], error) {
	none := savedAndPublished[T]{}
	saved, savedErr := describe(true)
	if savedErr != nil && !notThere(savedErr) {
		return none, savedErr
	}
	published, publishedErr := describe(false)
	if publishedErr != nil && !notThere(publishedErr) {
		return none, publishedErr
	}
	switch {
	case savedErr != nil && publishedErr != nil:
		if expected(savedErr) { // deleted, unless the other answer is a refusal, which is then the failure
			return none, publishedErr
		}
		return none, savedErr
	case savedErr != nil:
		return savedAndPublished[T]{newest: published}, nil
	case publishedErr != nil:
		if !listedPublished {
			return savedAndPublished[T]{newest: saved, unpublished: publishedErr}, nil
		}
		if _, err := describe(true); err != nil {
			return none, err
		}
		return savedAndPublished[T]{newest: saved, refused: publishedErr}, nil
	case same(*saved, *published):
		return savedAndPublished[T]{newest: published}, nil
	}
	return savedAndPublished[T]{newest: saved, published: published}, nil
}

// logUnpublished reports an item, what naming it, taken as never published because of err, if it was
func (cb ConnectBackup) logUnpublished(err error, what string) {
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		cb.infof("%s: taken as never published, as Connect gave nothing published for it (%s)", what, apiErr.ErrorCode())
	}
}

// notThere is Connect refusing to describe one of an item's contents, or not finding it
func notThere(err error) bool { return notAvailable(err) || expected(err) }

// sameBut reports whether a and b, two contents of one item, are equal once clear has cleared the members that tell a
// saved content from a published one whatever they hold (their status, say)
func sameBut[T any](a, b T, clear func(*T)) bool {
	clear(&a)
	clear(&b)
	return reflect.DeepEqual(a, b)
}
