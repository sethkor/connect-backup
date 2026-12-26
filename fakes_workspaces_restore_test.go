package connect_backup

import (
	"context"
	"slices"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// fakeTargetWorkspace is what every workspace of a fakeTarget holds. With nothing set, one that was there has only a
// name, no one sees it, and it has the golden backup's pages showing another view; one the restore made has only HOME.
type fakeTargetWorkspace struct {
	now          *types.Workspace
	pages        []types.WorkspacePage
	media        []types.MediaItem
	associations []types.WorkspaceAssociationSearchSummary
	// errs makes a call fail, by the method's name
	errs map[string]error
	// refused are the IDs of the users and routing profiles an answer says failed, with refusedCode ("" for
	// ExampleErrorCode), and unmentioned those it leaves out
	refused, unmentioned []string
	refusedCode          string
}

// answer is what associating or disassociating arns gives
func (w fakeTargetWorkspace) answer(arns []string) (done []types.SuccessfulBatchAssociationSummary, failed []types.FailedBatchAssociationSummary) {
	code := w.refusedCode
	if code == "" {
		code = "ExampleErrorCode"
	}
	for _, a := range arns {
		id := a[strings.LastIndex(a, "/")+1:]
		switch {
		case slices.Contains(w.refused, id):
			failed = append(failed, types.FailedBatchAssociationSummary{ResourceArn: aws.String(a),
				ErrorCode: aws.String(code), ErrorMessage: aws.String("example refusal")})
		case !slices.Contains(w.unmentioned, id):
			done = append(done, types.SuccessfulBatchAssociationSummary{ResourceArn: aws.String(a)})
		}
	}
	return done, failed
}

func (f *fakeTarget) ListWorkspaces(context.Context, *connect.ListWorkspacesInput, ...func(*connect.Options)) (*connect.ListWorkspacesOutput, error) {
	return &connect.ListWorkspacesOutput{WorkspaceSummaryList: summaries(f, Workspaces, func(id, arn, name *string) types.WorkspaceSummary {
		return types.WorkspaceSummary{Id: id, Arn: arn, Name: name}
	})}, nil
}

func (f *fakeTarget) DescribeWorkspace(_ context.Context, in *connect.DescribeWorkspaceInput, _ ...func(*connect.Options)) (*connect.DescribeWorkspaceOutput, error) {
	if err := f.workspace.errs["DescribeWorkspace"]; err != nil {
		return nil, err
	}
	if f.workspace.now != nil {
		return &connect.DescribeWorkspaceOutput{Workspace: f.workspace.now}, nil
	}
	w := &types.Workspace{Id: in.WorkspaceId, Visibility: types.VisibilityNone}
	for _, r := range f.objects[Workspaces] {
		if r.id == aws.ToString(in.WorkspaceId) {
			w.Name = aws.String(r.own)
		}
	}
	return &connect.DescribeWorkspaceOutput{Workspace: w}, nil
}

func (f *fakeTarget) ListWorkspacePages(_ context.Context, in *connect.ListWorkspacePagesInput, _ ...func(*connect.Options)) (*connect.ListWorkspacePagesOutput, error) {
	if err := f.workspace.errs["ListWorkspacePages"]; err != nil {
		return nil, err
	}
	pages := f.workspace.pages
	if pages == nil {
		view := aws.String("arn:aws:connect:eu-west-1:aws:view/example-default")
		pages = []types.WorkspacePage{{Page: aws.String("HOME"), ResourceArn: view}}
		if !strings.HasPrefix(aws.ToString(in.WorkspaceId), "22222222-") {
			pages = append(pages, types.WorkspacePage{Page: aws.String("Example page"), ResourceArn: view})
		}
	}
	return &connect.ListWorkspacePagesOutput{WorkspacePageList: pages}, nil
}

func (f *fakeTarget) ListWorkspaceMedia(context.Context, *connect.ListWorkspaceMediaInput, ...func(*connect.Options)) (*connect.ListWorkspaceMediaOutput, error) {
	return &connect.ListWorkspaceMediaOutput{Media: f.workspace.media}, f.workspace.errs["ListWorkspaceMedia"]
}

func (f *fakeTarget) SearchWorkspaceAssociations(context.Context, *connect.SearchWorkspaceAssociationsInput, ...func(*connect.Options)) (*connect.SearchWorkspaceAssociationsOutput, error) {
	return &connect.SearchWorkspaceAssociationsOutput{WorkspaceAssociations: f.workspace.associations},
		f.workspace.errs["SearchWorkspaceAssociations"]
}

func (f *fakeTarget) CreateWorkspace(_ context.Context, in *connect.CreateWorkspaceInput, _ ...func(*connect.Options)) (*connect.CreateWorkspaceOutput, error) {
	f.writes = append(f.writes, in)
	if err := f.workspace.errs["CreateWorkspace"]; err != nil {
		return nil, err
	}
	return &connect.CreateWorkspaceOutput{WorkspaceId: f.made()}, nil
}

// CreateWorkspacePage counts as something made, as every Create call does (TestRestoreBackupCreateMissing)
func (f *fakeTarget) CreateWorkspacePage(_ context.Context, in *connect.CreateWorkspacePageInput, _ ...func(*connect.Options)) (*connect.CreateWorkspacePageOutput, error) {
	f.writes = append(f.writes, in)
	f.made()
	return &connect.CreateWorkspacePageOutput{}, f.workspace.errs["CreateWorkspacePage"]
}

func (f *fakeTarget) UpdateWorkspaceMetadata(_ context.Context, in *connect.UpdateWorkspaceMetadataInput, _ ...func(*connect.Options)) (*connect.UpdateWorkspaceMetadataOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.UpdateWorkspaceMetadataOutput{}, f.workspace.errs["UpdateWorkspaceMetadata"]
}

func (f *fakeTarget) UpdateWorkspaceTheme(_ context.Context, in *connect.UpdateWorkspaceThemeInput, _ ...func(*connect.Options)) (*connect.UpdateWorkspaceThemeOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.UpdateWorkspaceThemeOutput{}, f.workspace.errs["UpdateWorkspaceTheme"]
}

func (f *fakeTarget) UpdateWorkspaceVisibility(_ context.Context, in *connect.UpdateWorkspaceVisibilityInput, _ ...func(*connect.Options)) (*connect.UpdateWorkspaceVisibilityOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.UpdateWorkspaceVisibilityOutput{}, f.workspace.errs["UpdateWorkspaceVisibility"]
}

func (f *fakeTarget) UpdateWorkspacePage(_ context.Context, in *connect.UpdateWorkspacePageInput, _ ...func(*connect.Options)) (*connect.UpdateWorkspacePageOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.UpdateWorkspacePageOutput{}, f.workspace.errs["UpdateWorkspacePage"]
}

func (f *fakeTarget) ImportWorkspaceMedia(_ context.Context, in *connect.ImportWorkspaceMediaInput, _ ...func(*connect.Options)) (*connect.ImportWorkspaceMediaOutput, error) {
	if !strings.HasPrefix(aws.ToString(in.MediaSource), "data:image/") {
		return nil, &types.InvalidRequestException{Message: aws.String("Image source must be either valid base64 data URL or a presigned S3 URL")}
	}
	f.writes = append(f.writes, in)
	return &connect.ImportWorkspaceMediaOutput{}, f.workspace.errs["ImportWorkspaceMedia"]
}

func (f *fakeTarget) AssociateWorkspace(_ context.Context, in *connect.AssociateWorkspaceInput, _ ...func(*connect.Options)) (*connect.AssociateWorkspaceOutput, error) {
	f.writes = append(f.writes, in)
	if err := f.workspace.errs["AssociateWorkspace"]; err != nil {
		return nil, err
	}
	done, failed := f.workspace.answer(in.ResourceArns)
	return &connect.AssociateWorkspaceOutput{SuccessfulList: done, FailedList: failed}, nil
}

func (f *fakeTarget) DisassociateWorkspace(_ context.Context, in *connect.DisassociateWorkspaceInput, _ ...func(*connect.Options)) (*connect.DisassociateWorkspaceOutput, error) {
	f.writes = append(f.writes, in)
	if err := f.workspace.errs["DisassociateWorkspace"]; err != nil {
		return nil, err
	}
	done, failed := f.workspace.answer(in.ResourceArns)
	return &connect.DisassociateWorkspaceOutput{SuccessfulList: done, FailedList: failed}, nil
}
