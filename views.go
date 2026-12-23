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
	"github.com/aws/smithy-go"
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
	cb.start(Views, "Views")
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
// match (viewBackup), lists its versions and writes it. A view whose versions can't be listed, or which has versions but
// whose published content Connect refuses to describe, is counted as failed, and written without them only where it has
// no file yet (writeItem); one deleted since it was listed is skipped.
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
	published, refused, err := cb.publishedView(ctx, v.Id)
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
	var publishedErr error
	if refused != nil && len(b.Versions) > 0 {
		// Only published content gets a version, so the view was published: what's here is the saved content alone
		publishedErr = fmt.Errorf("view %q has versions, so it was published, but describing its published content "+
			"failed: %w", name, refused)
	} else if refused != nil && listErr == nil {
		cb.infof("View %q: taken as never published, as Connect gave no published content (%s)", name,
			refused.ErrorCode())
	}
	return cb.item(Views, errors.Join(publishedErr, wrapf(listErr, "list view %q's versions", name),
		wrapf(cb.writeItem(b, publishedErr == nil && listErr == nil), "write view %q", name)), "view %q", name)
}

// publishedView is the view's latest published content ($LATEST). For a view never published it's nil, with Connect's
// refusal: its API reference says it gives an error, not which, so an InvalidRequestException or a
// ResourceNotFoundException is taken as that, unless the view has versions (backupView). A view deleted meanwhile
// answers the latter too; its versions' list then skips it.
func (cb ConnectBackup) publishedView(ctx context.Context, id *string) (view *types.View, refused smithy.APIError, err error) {
	result, err := cb.Svc.DescribeView(ctx, &connect.DescribeViewInput{InstanceId: cb.ConnectInstance.Id, ViewId: id})
	var invalid *types.InvalidRequestException
	var notFound *types.ResourceNotFoundException
	if errors.As(err, &invalid) {
		return nil, invalid, nil
	}
	if errors.As(err, &notFound) {
		return nil, notFound, nil
	}
	if err != nil {
		return nil, nil, err
	}
	return result.View, nil, nil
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

// restoreView restores a view file (as backupView writes it) in place, by the view's ID (in another instance, the view
// of its name there), or with --create as a new view of that name: its name and description, then its content
// (template and actions). A file with Published (a view published and then edited and saved) has its published content
// published first and its newest content saved over it, so the view gets both back; otherwise the newest content goes
// back with its status, PUBLISHED or SAVED. Its tags are added last (tags.go). A view refers to nothing restore maps.
// Its versions aren't restored: Connect numbers a view's versions itself, as each is made.
func (cr *ConnectRestore) restoreView(ctx context.Context) error {
	var b viewBackup
	if err := cr.readJSON(ctx, cr.Source, &b); err != nil {
		return err
	}
	if b.Id == nil || b.Name == nil || b.Content == nil {
		return errors.New("no Id, Name and Content in view source " + cr.Source)
	}
	if b.Type != "" && b.Type != types.ViewTypeCustomerManaged {
		log.Printf("view %q is of type %q, not CUSTOMER_MANAGED: restore can't make or change it, so it's left as it is",
			aws.ToString(b.Name), b.Type)
		return nil
	}
	// contents are what the view's content calls send, in order: the published content, if the file has it apart
	// from the newest, then the newest
	type viewContent struct {
		content *types.ViewInputContent
		status  types.ViewStatus
	}
	var contents []viewContent
	if b.Status != types.ViewStatusPublished && b.Published != nil && b.Published.Content != nil {
		contents = append(contents, viewContent{inputContent(b.Published.Content), types.ViewStatusPublished})
	}
	status := b.Status
	if status == "" {
		status = types.ViewStatusSaved
	}
	contents = append(contents, viewContent{inputContent(b.Content), status})
	m := cr.mapper(b.Arn)
	svc := cr.connectAPI()

	var id *string
	if cr.NewName != "" {
		out, err := svc.CreateView(ctx, &connect.CreateViewInput{
			InstanceId: cr.ConnectInstanceId, Name: aws.String(cr.NewName), Description: b.Description,
			Content: contents[0].content, Status: contents[0].status, Tags: restoredTags(b.Tags),
		})
		if err != nil {
			return fmt.Errorf("could not create view: %w", err)
		}
		if out.View == nil || out.View.Id == nil {
			return errors.New("could not create view: Connect returned no view")
		}
		id = out.View.Id
		m.made(Views, objectRef{id: *b.Id, name: cr.NewName, own: cr.NewName}, id)
		contents = contents[1:]
	} else {
		var err error
		if id, err = m.objectID(ctx, Views, b.Id, aws.ToString(b.Name)); err != nil {
			return err
		}
		if _, err := svc.UpdateViewMetadata(ctx, &connect.UpdateViewMetadataInput{
			InstanceId: cr.ConnectInstanceId, ViewId: id, Name: b.Name, Description: b.Description,
		}); err != nil {
			return fmt.Errorf("could not update view metadata: %w", err)
		}
	}
	for i, c := range contents {
		if _, err := svc.UpdateViewContent(ctx, &connect.UpdateViewContentInput{
			InstanceId: cr.ConnectInstanceId, ViewId: id, Content: c.content, Status: c.status,
		}); err != nil {
			err = fmt.Errorf("could not update view content (%s): %w", c.status, err)
			if cr.NewName != "" {
				return fmt.Errorf("view %q made: %w", cr.NewName, err)
			}
			if i > 0 {
				return fmt.Errorf("view %q: its published content is restored, its newer saved content isn't: %w",
					aws.ToString(b.Name), err)
			}
			return fmt.Errorf("view %q: %w", aws.ToString(b.Name), err)
		}
	}
	if cr.NewName != "" {
		return nil // made with its tags
	}
	return cr.restoreTags(ctx, svc, b.Arn, id, b.Tags)
}

// inputContent is a view's content as CreateView and UpdateViewContent take it: Connect makes the input schema itself
func inputContent(c *types.ViewContent) *types.ViewInputContent {
	return &types.ViewInputContent{Template: c.Template, Actions: c.Actions}
}
