package connect_backup

import (
	"context"
	"errors"
	"fmt"
	"log"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// viewBackup is one customer-managed view's backup file: the view as DescribeView returns it, its members at the top of
// the file, and its versions (ListViewVersions, every page; "[]" when it has none) under Versions. A file without
// Versions is one whose versions couldn't be listed.
type viewBackup struct {
	types.View
	Versions []types.ViewVersionSummary
}

// viewSaved qualifies a view's ID to name its saved content: a view never published has no other, and DescribeView
// without a qualifier gives the latest published content ($LATEST), refusing a view that has none
const viewSaved = ":$SAVED"

// backupViews describes every customer-managed view (step-by-step guides and the like; Connect's own views are the
// same in every instance) and writes each to its own file, named for the view
func (cb ConnectBackup) backupViews(ctx context.Context) error {
	log.Println("Backing up Views")
	var errs []error
	err := eachPage(ctx, connect.NewListViewsPaginator(cb.Svc, &connect.ListViewsInput{
		InstanceId: cb.ConnectInstance.Id,
		Type:       types.ViewTypeCustomerManaged,
	}), func(output *connect.ListViewsOutput) {
		for _, v := range output.ViewsSummaryList {
			errs = append(errs, cb.backupView(ctx, v))
		}
	})
	if err != nil {
		errs = append(errs, cb.done(Views, wrapf(err, "list views")))
	}
	return errors.Join(errs...)
}

// backupView describes one listed view, its saved content when that's its status and its latest published content
// otherwise, lists its versions and writes it. A view whose versions can't be listed is still written, without them,
// and counted as failed; one deleted since it was described is skipped.
func (cb ConnectBackup) backupView(ctx context.Context, v types.ViewSummary) error {
	name := aws.ToString(v.Name)
	id := aws.ToString(v.Id)
	if v.Status == types.ViewStatusSaved {
		id += viewSaved
	}
	result, err := cb.Svc.DescribeView(ctx, &connect.DescribeViewInput{
		InstanceId: cb.ConnectInstance.Id,
		ViewId:     aws.String(id),
	})
	if err != nil {
		return cb.describeFailed(Views, err, "describe view %q", name)
	}
	if result.View == nil || result.View.Id == nil || result.View.Name == nil {
		return cb.done(Views, fmt.Errorf("describe view %q: Connect returned no view", name))
	}
	b := viewBackup{View: *result.View}
	listErr := cb.viewVersions(ctx, v.Id, &b)
	if listErr != nil && expected(listErr) {
		return cb.describeFailed(Views, listErr, "list view %q's versions", name)
	}
	return cb.done(Views, errors.Join(wrapf(listErr, "list view %q's versions", name),
		wrapf(cb.TheWriter.write(b), "write view %q", name)))
}

// viewVersions lists the view's versions, every page, into b. On a failure b gets none.
func (cb ConnectBackup) viewVersions(ctx context.Context, viewID *string, b *viewBackup) error {
	list := []types.ViewVersionSummary{}
	err := eachPage(ctx, connect.NewListViewVersionsPaginator(cb.Svc, &connect.ListViewVersionsInput{
		InstanceId: cb.ConnectInstance.Id, ViewId: viewID,
	}), func(o *connect.ListViewVersionsOutput) {
		list = append(list, o.ViewVersionSummaryList...)
	})
	if err != nil {
		return err
	}
	b.Versions = list
	return nil
}
