package connect_backup

import (
	"context"
	"encoding/base64"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

const (
	testWorkspaceID      = "00000000-0000-0000-0000-0000000001e1"
	testEmptyWorkspaceID = "00000000-0000-0000-0000-0000000001e2"
	testNewWorkspaceID   = "00000000-0000-0000-0000-0000000001e3" // what CreateWorkspace makes
	// The workspace's images: one Connect gives by a signed link (fakeAudioServer answers it), one as base64
	testLogoPath     = "/logo.png"
	testLogoURL      = "https://" + testAudioHost + testLogoPath + "?X-Amz-Signature=" + testSignature
	testLogo         = "\x89PNG\r\n\x1a\nexample logo"
	testFavicon      = "\x00\x00\x01\x00example favicon"
	testAssignedUser = "assigned-username" // the name the search gives for a user, which no file or log may hold
)

// testWorkspaces are the instance's workspaces: one with pages, images, a theme and assignments, and one with nothing
func testWorkspaces() []types.Workspace {
	return []types.Workspace{
		{
			Arn: aws.String(testInstanceArn + "/workspace/" + testWorkspaceID), Description: aws.String("example workspace description"),
			Id: aws.String(testWorkspaceID), LastModifiedTime: aws.Time(testTime), Name: aws.String("example-workspace"),
			Tags: map[string]string{"team": "example"}, Theme: &types.WorkspaceTheme{Light: &types.WorkspaceThemeConfig{
				Images: &types.WorkspaceThemeImages{Logo: &types.ImagesLogo{Default: aws.String(testLogoURL), Favicon: aws.String("favicon")}}}},
			Title: aws.String("Example"), Visibility: types.VisibilityAssigned,
		},
		{
			Arn: aws.String(testInstanceArn + "/workspace/" + testEmptyWorkspaceID), Id: aws.String(testEmptyWorkspaceID),
			LastModifiedTime: aws.Time(testTime), Name: aws.String("example-empty-workspace"), Visibility: types.VisibilityNone,
		},
	}
}

// ListWorkspaces lists the workspaces one to a page
func (f *fakeConnect) ListWorkspaces(_ context.Context, in *connect.ListWorkspacesInput, _ ...func(*connect.Options)) (*connect.ListWorkspacesOutput, error) {
	if err := f.errs["ListWorkspaces"]; err != nil {
		return nil, err
	}
	if err := f.errs["ListWorkspaces later page"]; err != nil && in.NextToken != nil {
		return nil, err
	}
	if err := checkList(in.InstanceId, in.MaxResults); err != nil {
		return nil, err
	}
	var pages [][]types.WorkspaceSummary
	for _, w := range testWorkspaces() {
		pages = append(pages, []types.WorkspaceSummary{{Arn: w.Arn, Id: w.Id, Name: w.Name}})
	}
	page, next, err := pageOf(pages, in.NextToken)
	if err != nil {
		return nil, err
	}
	return &connect.ListWorkspacesOutput{WorkspaceSummaryList: page, NextToken: next}, nil
}

func (f *fakeConnect) DescribeWorkspace(_ context.Context, in *connect.DescribeWorkspaceInput, _ ...func(*connect.Options)) (*connect.DescribeWorkspaceOutput, error) {
	if err := f.errs["DescribeWorkspace"]; err != nil {
		return nil, err
	}
	if err := f.describedAgain("DescribeWorkspace", in.WorkspaceId); err != nil {
		return nil, err
	}
	if f.noNewerTypeInAnswer {
		return &connect.DescribeWorkspaceOutput{}, nil
	}
	for _, w := range testWorkspaces() {
		if aws.ToString(w.Id) == aws.ToString(in.WorkspaceId) {
			return &connect.DescribeWorkspaceOutput{Workspace: &w}, inInstance(in.InstanceId)
		}
	}
	return nil, &types.ResourceNotFoundException{Message: aws.String("fake: no such workspace")}
}

// testWorkspacePages are example-workspace's pages: a system page and its own
func testWorkspacePages() []types.WorkspacePage {
	return []types.WorkspacePage{
		{Page: aws.String("HOME"), ResourceArn: aws.String(testInstanceArn + "/view/" + testViewID)},
		{InputData: aws.String(`{"a":1}`), Page: aws.String("Example page"),
			ResourceArn: aws.String(testInstanceArn + "/view/" + testEditedViewID), Slug: aws.String("example-page")},
	}
}

// ListWorkspacePages gives example-workspace its two pages, a page each
func (f *fakeConnect) ListWorkspacePages(_ context.Context, in *connect.ListWorkspacePagesInput, _ ...func(*connect.Options)) (*connect.ListWorkspacePagesOutput, error) {
	if err := f.errs["ListWorkspacePages"]; err != nil {
		return nil, err
	}
	if err := checkList(in.InstanceId, in.MaxResults); err != nil {
		return nil, err
	}
	if aws.ToString(in.WorkspaceId) != testWorkspaceID {
		return &connect.ListWorkspacePagesOutput{}, nil
	}
	var pages [][]types.WorkspacePage
	for _, p := range testWorkspacePages() {
		pages = append(pages, []types.WorkspacePage{p})
	}
	page, next, err := pageOf(pages, in.NextToken)
	if err != nil {
		return nil, err
	}
	return &connect.ListWorkspacePagesOutput{WorkspacePageList: page, NextToken: next}, nil
}

// ListWorkspaceMedia gives example-workspace its images, or the fake's workspaceMedia when it's set
func (f *fakeConnect) ListWorkspaceMedia(_ context.Context, in *connect.ListWorkspaceMediaInput, _ ...func(*connect.Options)) (*connect.ListWorkspaceMediaOutput, error) {
	if err := f.errs["ListWorkspaceMedia"]; err != nil {
		return nil, err
	}
	if err := inInstance(in.InstanceId); err != nil {
		return nil, err
	}
	if aws.ToString(in.WorkspaceId) != testWorkspaceID {
		return &connect.ListWorkspaceMediaOutput{}, nil
	}
	if f.workspaceMedia != nil {
		return &connect.ListWorkspaceMediaOutput{Media: f.workspaceMedia}, nil
	}
	return &connect.ListWorkspaceMediaOutput{Media: []types.MediaItem{
		{Source: aws.String(testLogoURL), Type: types.MediaTypeImageLogoLightHorizontal},
		{Source: aws.String(base64.StdEncoding.EncodeToString([]byte(testFavicon))), Type: types.MediaTypeImageLogoLightFavicon},
	}}, nil
}

// associatedArn is how the routing profile's association names its workspace, by ARN alone, or not at all
func (f *fakeConnect) associatedArn() *string {
	if f.noWorkspaceInAssociation {
		return nil
	}
	return aws.String(testInstanceArn + "/workspace/" + testWorkspaceID)
}

// SearchWorkspaceAssociations gives every workspace's associations, a page each: example-workspace's user and routing
// profile
func (f *fakeConnect) SearchWorkspaceAssociations(_ context.Context, in *connect.SearchWorkspaceAssociationsInput, _ ...func(*connect.Options)) (*connect.SearchWorkspaceAssociationsOutput, error) {
	f.workspaceSearches++
	if err := f.errs["SearchWorkspaceAssociations"]; err != nil {
		return nil, err
	}
	if err := checkList(in.InstanceId, in.MaxResults); err != nil {
		return nil, err
	}
	page, next, err := pageOf([][]types.WorkspaceAssociationSearchSummary{
		{{ResourceArn: aws.String(testInstanceArn + "/agent/" + testUserID), ResourceId: aws.String(testUserID),
			ResourceName: aws.String(testAssignedUser), ResourceType: aws.String("USER"), WorkspaceId: aws.String(testWorkspaceID)}},
		{{ResourceArn: aws.String(testInstanceArn + "/routing-profile/" + testProfileID), ResourceId: aws.String(testProfileID),
			ResourceName: aws.String("example-routing-profile"), ResourceType: aws.String("ROUTING_PROFILE"),
			WorkspaceArn: f.associatedArn()}},
	}, in.NextToken)
	if err != nil {
		return nil, err
	}
	return &connect.SearchWorkspaceAssociationsOutput{WorkspaceAssociations: page, NextToken: next}, nil
}

// The calls a restore of a workspace makes, recorded

func (f *fakeConnect) CreateWorkspace(_ context.Context, in *connect.CreateWorkspaceInput, _ ...func(*connect.Options)) (*connect.CreateWorkspaceOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.CreateWorkspaceOutput{WorkspaceId: aws.String(testNewWorkspaceID),
		WorkspaceArn: aws.String(testInstanceArn + "/workspace/" + testNewWorkspaceID)}, f.errs["CreateWorkspace"]
}

func (f *fakeConnect) UpdateWorkspaceMetadata(_ context.Context, in *connect.UpdateWorkspaceMetadataInput, _ ...func(*connect.Options)) (*connect.UpdateWorkspaceMetadataOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.UpdateWorkspaceMetadataOutput{}, f.errs["UpdateWorkspaceMetadata"]
}

func (f *fakeConnect) UpdateWorkspaceTheme(_ context.Context, in *connect.UpdateWorkspaceThemeInput, _ ...func(*connect.Options)) (*connect.UpdateWorkspaceThemeOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.UpdateWorkspaceThemeOutput{}, f.errs["UpdateWorkspaceTheme"]
}

func (f *fakeConnect) UpdateWorkspaceVisibility(_ context.Context, in *connect.UpdateWorkspaceVisibilityInput, _ ...func(*connect.Options)) (*connect.UpdateWorkspaceVisibilityOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.UpdateWorkspaceVisibilityOutput{}, f.errs["UpdateWorkspaceVisibility"]
}

func (f *fakeConnect) CreateWorkspacePage(_ context.Context, in *connect.CreateWorkspacePageInput, _ ...func(*connect.Options)) (*connect.CreateWorkspacePageOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.CreateWorkspacePageOutput{}, f.errs["CreateWorkspacePage"]
}

func (f *fakeConnect) UpdateWorkspacePage(_ context.Context, in *connect.UpdateWorkspacePageInput, _ ...func(*connect.Options)) (*connect.UpdateWorkspacePageOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.UpdateWorkspacePageOutput{}, f.errs["UpdateWorkspacePage"]
}

func (f *fakeConnect) ImportWorkspaceMedia(_ context.Context, in *connect.ImportWorkspaceMediaInput, _ ...func(*connect.Options)) (*connect.ImportWorkspaceMediaOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.ImportWorkspaceMediaOutput{}, f.errs["ImportWorkspaceMedia"]
}

func (f *fakeConnect) AssociateWorkspace(_ context.Context, in *connect.AssociateWorkspaceInput, _ ...func(*connect.Options)) (*connect.AssociateWorkspaceOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.AssociateWorkspaceOutput{SuccessfulList: associated(in.ResourceArns)}, f.errs["AssociateWorkspace"]
}

func (f *fakeConnect) DisassociateWorkspace(_ context.Context, in *connect.DisassociateWorkspaceInput, _ ...func(*connect.Options)) (*connect.DisassociateWorkspaceOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.DisassociateWorkspaceOutput{SuccessfulList: associated(in.ResourceArns)}, f.errs["DisassociateWorkspace"]
}
