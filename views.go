package connect_backup

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// viewBackup is one customer-managed view's backup file, its members at the top of the file: the view's newest
// content, as DescribeView gives it for the ID alone ($LATEST, status PUBLISHED) when that's the content last
// published, or for <ID>:$SAVED (status SAVED: Connect updates $SAVED on every save and every publish, and gives it as
// SAVED even when it's what was published, as the integration run showed) when it's only saved; then, for that, the
// content last published under Published (left out for a view never published); and its versions (ListViewVersions,
// every page; "[]" when it has none) under Versions, left out when they couldn't be listed.
type viewBackup struct {
	types.View
	Published *types.View
	Versions  []types.ViewVersionSummary
}

// viewSaved qualifies a view's ID to name its newest content, saved or published: DescribeView without a qualifier
// gives the latest published content ($LATEST), and refuses a view that has none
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

// backupView describes one listed view's newest content and its published content, keeping the latter alone when they
// match (viewBackup), lists
// its versions and writes it. A view whose versions can't be listed is still written, without them, and counted as
// failed; one deleted since it was listed is skipped.
func (cb ConnectBackup) backupView(ctx context.Context, v types.ViewSummary) error {
	name := aws.ToString(v.Name)
	result, err := cb.Svc.DescribeView(ctx, &connect.DescribeViewInput{
		InstanceId: cb.ConnectInstance.Id,
		ViewId:     aws.String(aws.ToString(v.Id) + viewSaved),
	})
	if err != nil {
		return cb.describeFailed(Views, err, "describe view %q", name)
	}
	if result.View == nil || result.View.Id == nil || result.View.Name == nil {
		return cb.done(Views, fmt.Errorf("describe view %q: Connect returned no view", name))
	}
	b := viewBackup{View: *result.View}
	published, err := cb.publishedView(ctx, v.Id)
	if err != nil {
		return cb.describeFailed(Views, err, "describe view %q's published content", name)
	}
	if published != nil && sameContent(published.Content, b.Content) {
		b.View = *published
	} else {
		b.Published = published
	}
	listErr := cb.viewVersions(ctx, v.Id, &b)
	if listErr != nil && expected(listErr) {
		return cb.describeFailed(Views, listErr, "list view %q's versions", name)
	}
	return cb.done(Views, errors.Join(wrapf(listErr, "list view %q's versions", name),
		wrapf(cb.TheWriter.write(b), "write view %q", name)))
}

// publishedView is the view's latest published content ($LATEST), nil for a view never published, which Connect
// answers with an InvalidRequestException or ResourceNotFoundException. A view deleted meanwhile answers the latter
// too, and is then written without Published; its versions' list then skips it.
func (cb ConnectBackup) publishedView(ctx context.Context, id *string) (*types.View, error) {
	result, err := cb.Svc.DescribeView(ctx, &connect.DescribeViewInput{InstanceId: cb.ConnectInstance.Id, ViewId: id})
	var invalid *types.InvalidRequestException
	var notFound *types.ResourceNotFoundException
	if errors.As(err, &invalid) || errors.As(err, &notFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return result.View, nil
}

// sameContent reports whether two views' contents hold the same template and actions
func sameContent(a, b *types.ViewContent) bool {
	return a != nil && b != nil && aws.ToString(a.Template) == aws.ToString(b.Template) &&
		slices.Equal(a.Actions, b.Actions)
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
