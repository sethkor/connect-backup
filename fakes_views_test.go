package connect_backup

import (
	"context"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// The fake instance's views' IDs
const (
	testViewID       = "00000000-0000-0000-0000-0000000000c2"
	testSavedViewID  = "00000000-0000-0000-0000-0000000000c3"
	testEditedViewID = "00000000-0000-0000-0000-0000000000c4"
)

// fakeView is one of the fake instance's views: saved is what DescribeView gives for <ID>:$SAVED, its newest content,
// and published what it gives for the ID alone ($LATEST), nil for a view never published
type fakeView struct {
	saved     types.View
	published *types.View
}

// testFakeViews are the fake instance's customer-managed views: a published one, at its second version, with tags; one
// only saved, never published; and one published and then edited and saved, its published content another
func testFakeViews() []fakeView {
	view := func(id, name, title string, status types.ViewStatus, version int32) types.View {
		return types.View{
			Arn:  aws.String(testInstanceArn + "/view/" + id),
			Id:   aws.String(id),
			Name: aws.String(name),
			Content: &types.ViewContent{
				Actions:     []string{"Submit"},
				InputSchema: aws.String(`{"type":"object"}`),
				Template:    aws.String(`{"Head":{"Title":"` + title + `"},"Body":[]}`),
			},
			Status:  status,
			Type:    types.ViewTypeCustomerManaged,
			Version: version,
		}
	}
	published := view(testViewID, "example-view", "example-view", types.ViewStatusPublished, 2)
	published.Description = aws.String("example view description")
	published.VersionDescription = aws.String("example version description")
	published.Tags = map[string]string{"team": "example"}
	published.ViewContentSha256 = aws.String("0000000000000000000000000000000000000000000000000000000000000000")
	editedPublished := view(testEditedViewID, "example-edited-view", "example-edited-view", types.ViewStatusPublished, 0)
	return []fakeView{
		{saved: savedAs(published), published: &published},
		{saved: view(testSavedViewID, "example-saved-view", "example-saved-view", types.ViewStatusSaved, 0)},
		{saved: view(testEditedViewID, "example-edited-view", "example-edited-view draft", types.ViewStatusSaved, 0),
			published: &editedPublished},
	}
}

// savedAs is a published view as Connect gives it for <ID>:$SAVED: its status is SAVED
func savedAs(v types.View) types.View {
	v.Status = types.ViewStatusSaved
	return v
}

// file is the view at the top of its backup file, and the published content under Published: the published view
// alone when its content is the newest
func (v fakeView) file() (types.View, *types.View) {
	if v.published != nil && sameContent(v.published.Content, v.saved.Content) {
		return *v.published, nil
	}
	return v.saved, v.published
}

// testViews are the fake instance's views as their backup files give them
func testViews() []types.View {
	var views []types.View
	for _, v := range testFakeViews() {
		view, _ := v.file()
		views = append(views, view)
	}
	return views
}

// testViewPages are the views as ListViews lists them, one to a page, so the backup must follow NextToken to get them
// all
func testViewPages() [][]types.ViewSummary {
	var pages [][]types.ViewSummary
	for _, v := range testViews() {
		pages = append(pages, []types.ViewSummary{{Arn: v.Arn, Id: v.Id, Name: v.Name, Status: v.Status, Type: v.Type,
			Description: v.Description}})
	}
	return pages
}

// testViewVersions are a view's versions as ListViewVersions lists them: the published view's first and second, in
// two pages; the others have none
func testViewVersions(id string) [][]types.ViewVersionSummary {
	if id != testViewID {
		return [][]types.ViewVersionSummary{{}}
	}
	version := func(v int32) types.ViewVersionSummary {
		return types.ViewVersionSummary{Arn: aws.String(fmt.Sprintf("%s/view/%s:%d", testInstanceArn, testViewID, v)),
			Id: aws.String(testViewID), Name: aws.String("example-view"), Type: types.ViewTypeCustomerManaged, Version: v}
	}
	second := version(2)
	second.VersionDescription = aws.String("example version description")
	return [][]types.ViewVersionSummary{{version(1)}, {second}}
}

func (f *fakeConnect) ListViews(_ context.Context, in *connect.ListViewsInput, _ ...func(*connect.Options)) (*connect.ListViewsOutput, error) {
	if err := f.errs["ListViews"]; err != nil {
		return nil, err
	}
	if in.Type != types.ViewTypeCustomerManaged {
		// Connect's own views aren't backed up: the fake has none to list
		return &connect.ListViewsOutput{}, nil
	}
	page, next, err := pageOf(testViewPages(), in.NextToken)
	if err != nil {
		return nil, err
	}
	return &connect.ListViewsOutput{ViewsSummaryList: page, NextToken: next}, nil
}

// DescribeView describes the listed view the ID names: its newest content for <ID>:$SAVED, its published content for the
// ID alone, which Connect refuses (InvalidRequestException, assumed: unchecked against Connect) for a view never
// published
func (f *fakeConnect) DescribeView(_ context.Context, in *connect.DescribeViewInput, _ ...func(*connect.Options)) (*connect.DescribeViewOutput, error) {
	if err := f.errs["DescribeView"]; err != nil {
		return nil, err
	}
	if f.noView {
		return &connect.DescribeViewOutput{}, nil
	}
	for _, v := range testFakeViews() {
		switch aws.ToString(in.ViewId) {
		case aws.ToString(v.saved.Id) + viewSaved:
			return &connect.DescribeViewOutput{View: &v.saved}, nil
		case aws.ToString(v.saved.Id):
			if v.published == nil {
				return nil, &types.InvalidRequestException{Message: aws.String("fake: the view has no published content")}
			}
			if err := f.errs["DescribeView published"]; err != nil {
				return nil, err
			}
			return &connect.DescribeViewOutput{View: v.published}, nil
		}
	}
	return nil, &types.ResourceNotFoundException{Message: aws.String("fake: no such view")}
}

func (f *fakeConnect) ListViewVersions(_ context.Context, in *connect.ListViewVersionsInput, _ ...func(*connect.Options)) (*connect.ListViewVersionsOutput, error) {
	if err := f.errs["ListViewVersions"]; err != nil {
		return nil, err
	}
	page, next, err := pageOf(testViewVersions(aws.ToString(in.ViewId)), in.NextToken)
	if err != nil {
		return nil, err
	}
	return &connect.ListViewVersionsOutput{ViewVersionSummaryList: page, NextToken: next}, nil
}

// testNewViewID is the ID CreateView gives the view it makes
const testNewViewID = "00000000-0000-0000-0000-0000000000c9"

func (f *fakeConnect) CreateView(_ context.Context, in *connect.CreateViewInput, _ ...func(*connect.Options)) (*connect.CreateViewOutput, error) {
	f.calls = append(f.calls, in)
	if err := f.errs["CreateView"]; err != nil {
		return nil, err
	}
	return &connect.CreateViewOutput{View: &types.View{Id: aws.String(testNewViewID),
		Arn: aws.String(testInstanceArn + "/view/" + testNewViewID), Name: in.Name}}, nil
}

func (f *fakeConnect) UpdateViewMetadata(_ context.Context, in *connect.UpdateViewMetadataInput, _ ...func(*connect.Options)) (*connect.UpdateViewMetadataOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.UpdateViewMetadataOutput{}, f.errs["UpdateViewMetadata"]
}

func (f *fakeConnect) UpdateViewContent(_ context.Context, in *connect.UpdateViewContentInput, _ ...func(*connect.Options)) (*connect.UpdateViewContentOutput, error) {
	f.calls = append(f.calls, in)
	// "UpdateViewContent SAVED" fails the call that saves content alone
	if err := f.errs["UpdateViewContent "+string(in.Status)]; err != nil {
		return nil, err
	}
	return &connect.UpdateViewContentOutput{}, f.errs["UpdateViewContent"]
}
