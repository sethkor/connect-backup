package connect_backup

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// The fake instance's views' IDs
const (
	testViewID      = "00000000-0000-0000-0000-0000000000c2"
	testSavedViewID = "00000000-0000-0000-0000-0000000000c3"
)

// testViews are the fake instance's customer-managed views, as DescribeView answers for them: a published one, at its
// second version, with tags, and one only saved, never published
func testViews() []types.View {
	view := func(id, name string, status types.ViewStatus, version int32) types.View {
		return types.View{
			Arn:  aws.String(testInstanceArn + "/view/" + id),
			Id:   aws.String(id),
			Name: aws.String(name),
			Content: &types.ViewContent{
				Actions:     []string{"Submit"},
				InputSchema: aws.String(`{"type":"object"}`),
				Template:    aws.String(`{"Head":{"Title":"` + name + `"},"Body":[]}`),
			},
			Status:  status,
			Type:    types.ViewTypeCustomerManaged,
			Version: version,
		}
	}
	published := view(testViewID, "example-view", types.ViewStatusPublished, 2)
	published.Description = aws.String("example view description")
	published.VersionDescription = aws.String("example version description")
	published.Tags = map[string]string{"team": "example"}
	published.ViewContentSha256 = aws.String("0000000000000000000000000000000000000000000000000000000000000000")
	return []types.View{published, view(testSavedViewID, "example-saved-view", types.ViewStatusSaved, 0)}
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
// two pages; the saved view has none
func testViewVersions(id string) [][]types.ViewVersionSummary {
	if id != testViewID {
		return [][]types.ViewVersionSummary{{}}
	}
	version := func(v int32) types.ViewVersionSummary {
		return types.ViewVersionSummary{Arn: aws.String(testInstanceArn + "/view/" + testViewID), Id: aws.String(testViewID),
			Name: aws.String("example-view"), Type: types.ViewTypeCustomerManaged, Version: v}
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

// DescribeView describes the listed view the ID names: a saved view only as $SAVED, as Connect refuses to describe the
// latest published content of a view that has none
func (f *fakeConnect) DescribeView(_ context.Context, in *connect.DescribeViewInput, _ ...func(*connect.Options)) (*connect.DescribeViewOutput, error) {
	if err := f.errs["DescribeView"]; err != nil {
		return nil, err
	}
	if f.noView {
		return &connect.DescribeViewOutput{}, nil
	}
	for _, v := range testViews() {
		id := aws.ToString(v.Id)
		if v.Status == types.ViewStatusSaved {
			id += viewSaved
		}
		if id == aws.ToString(in.ViewId) {
			return &connect.DescribeViewOutput{View: &v}, nil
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
