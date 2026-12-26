//go:build awsintegration

package connect_backup

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/png"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
	"github.com/aws/smithy-go"
)

// seedWorkspace starts the name of each workspace the test makes; a run's ID ends it
const seedWorkspace = seedPrefix + "workspace "

// deleteTestWorkspaces deletes every workspace of the instance the test made, a stopped run's too, with its pages and
// assignments
func deleteTestWorkspaces(ctx context.Context, svc *connect.Client, in *string) error {
	all, err := allPages(ctx, connect.NewListWorkspacesPaginator(workspaceReader{svc}, &connect.ListWorkspacesInput{InstanceId: in,
		MaxResults: aws.Int32(listPage)}), func(o *connect.ListWorkspacesOutput) []types.WorkspaceSummary { return o.WorkspaceSummaryList })
	if err != nil {
		return wrapf(err, "list workspaces")
	}
	for _, w := range all {
		if !strings.HasPrefix(aws.ToString(w.Name), seedWorkspace) {
			continue
		}
		if _, err := svc.DeleteWorkspace(ctx, &connect.DeleteWorkspaceInput{InstanceId: in, WorkspaceId: w.Id}); err != nil {
			return wrapf(err, "delete workspace %q", aws.ToString(w.Name))
		}
	}
	return nil
}

// checkWorkspaceTimesStillNeeded describes a workspace as the SDK reads it, without workspaceReader, and logs how Connect
// gives its time. Once that works workspaceReader isn't needed, and a notice in the run's summary says so.
func checkWorkspaceTimesStillNeeded(ctx context.Context, t *testing.T, svc ConnectAPI, in, id *string) {
	t.Helper()
	if _, err := svc.DescribeWorkspace(ctx, &connect.DescribeWorkspaceInput{InstanceId: in, WorkspaceId: id}); err != nil {
		t.Logf("the SDK alone doesn't read a workspace: %s", errorCode(err))
		return
	}
	const done = "The SDK now reads Connect's workspace times itself: remove workspace_times.go (its TODO)"
	t.Log(done)
	// On a line of its own, where GitHub Actions looks for it
	fmt.Println("\n::notice::" + done)
}

// identifier is a word of a message that could name something in the account: the rest is about the test's own image
var identifier = regexp.MustCompile(`\S*(arn:|://|[0-9]{6}|[0-9a-f]{8}-)\S*`)

// importTestImage gives the workspace an image, and returns how many it then has. AWS documents neither the sizes nor the
// forms Connect takes, so it tries some, logs why each is refused, and stops at the first that's taken. Only the first
// form, base64 alone, is what a restore sends (restoreWorkspace): a test in which another one is needed fails.
func importTestImage(ctx context.Context, t *testing.T, svc *connect.Client, in, id *string) int {
	t.Helper()
	for _, form := range []string{"", "data:image/png;base64,"} {
		for _, try := range []struct {
			kind          types.MediaType
			width, height int
		}{
			{types.MediaTypeImageLogoLightFavicon, 32, 32}, {types.MediaTypeImageLogoLightFavicon, 16, 16},
			{types.MediaTypeImageLogoLightFavicon, 48, 48}, {types.MediaTypeImageLogoLightFavicon, 64, 64},
			{types.MediaTypeImageLogoLightHorizontal, 220, 40}, {types.MediaTypeImageLogoLightHorizontal, 200, 50},
		} {
			what := fmt.Sprintf("a %dx%d PNG as %s, sent as %q and base64", try.width, try.height, try.kind, form)
			var logo bytes.Buffer
			if err := png.Encode(&logo, image.NewNRGBA(image.Rect(0, 0, try.width, try.height))); err != nil {
				t.Fatal(err)
			}
			_, err := svc.ImportWorkspaceMedia(ctx, &connect.ImportWorkspaceMediaInput{InstanceId: in, WorkspaceId: id,
				MediaType: try.kind, MediaSource: aws.String(form + base64.StdEncoding.EncodeToString(logo.Bytes()))})
			skipDenied(t, "importing an image", err)
			if err == nil {
				t.Logf("Connect took %s", what)
				if form != "" {
					t.Error("Connect takes an image only in a form a restore doesn't send")
				}
				return 1
			}
			why := errorCode(err)
			var refused smithy.APIError
			if errors.As(err, &refused) {
				why += ": " + identifier.ReplaceAllString(refused.ErrorMessage(), "…")
			}
			t.Logf("Connect refused %s: %s", what, why)
			time.Sleep(time.Second)
		}
	}
	t.Error("Connect took no image, so the restore of images isn't checked")
	return 0
}

// testWorkspaceRestore makes a workspace (https://github.com/sethkor/connect-backup/issues/257) of the seeded view, user
// and routing profile, backs it up, changes it, restores it in place and as a new one, and deletes both. Only the seeded
// user, whom no one signs in as, can ever see either. It's skipped where the role is denied a call.
func testWorkspaceRestore(t *testing.T, e *awsEnv, s *seeded) {
	ctx, in := t.Context(), aws.String(e.source)
	view := s.viewIDs[seedView]
	if view == "" {
		t.Skip("the view a workspace's page needs isn't seeded")
	}
	must := func(what string, err error) {
		t.Helper()
		if err != nil {
			skipDenied(t, what, err)
			t.Fatalf("%s: %s", what, errorCode(err)) // the code alone: the logs are public, and a message can hold an ARN
		}
	}
	// A role that may not delete one makes none
	_, err := e.connect.DeleteWorkspace(ctx, &connect.DeleteWorkspaceInput{InstanceId: in, WorkspaceId: aws.String(notAnItem)})
	skipDenied(t, "deleting a workspace", err)
	must("deleting a stopped run's workspaces", deleteTestWorkspaces(ctx, e.connect, in))

	name := seedWorkspace + e.run
	t.Cleanup(func() {
		if err := deleteTestWorkspaces(context.Background(), e.connect, in); err != nil {
			t.Errorf("a test workspace may be left in the instance, and the next run deletes it: %s", errorCode(err))
		}
	})
	made, err := e.connect.CreateWorkspace(ctx, &connect.CreateWorkspaceInput{InstanceId: in, Name: aws.String(name),
		Description: aws.String(seedDescription), Title: aws.String("cbit title")})
	must("making a workspace", err)
	id := made.WorkspaceId
	visibility := func(v types.Visibility) {
		t.Helper()
		_, err := e.connect.UpdateWorkspaceVisibility(ctx, &connect.UpdateWorkspaceVisibilityInput{InstanceId: in, WorkspaceId: id, Visibility: v})
		must("setting a workspace's visibility", err)
	}
	visibility(types.VisibilityNone)

	described, err := workspaceReader{e.connect}.DescribeWorkspace(ctx, &connect.DescribeWorkspaceInput{InstanceId: in, WorkspaceId: id})
	must("describing the workspace", err)
	checkWorkspaceTimesStillNeeded(ctx, t, e.connect, in, id)
	instance, _, _ := strings.Cut(aws.ToString(described.Workspace.Arn), "/workspace/")
	const page = seedPrefix + "page"
	_, err = e.connect.CreateWorkspacePage(ctx, &connect.CreateWorkspacePageInput{InstanceId: in, WorkspaceId: id,
		Page: aws.String(page), ResourceArn: aws.String(instance + "/view/" + view), Slug: aws.String("cbit-page")})
	must("making a page", err)
	members := []string{instance + "/agent/" + s.userID, instance + "/routing-profile/" + s.routingProfileID}
	assigned, err := e.connect.AssociateWorkspace(ctx, &connect.AssociateWorkspaceInput{InstanceId: in, WorkspaceId: id, ResourceArns: members})
	must("assigning the workspace", err)
	if len(assigned.FailedList) > 0 || len(assigned.SuccessfulList) != len(members) {
		t.Fatalf("assigning the workspace: %d done and %d failed of %d", len(assigned.SuccessfulList), len(assigned.FailedList), len(members))
	}
	images := importTestImage(ctx, t, e.connect, in, id)
	visibility(types.VisibilityAssigned)

	cb := ConnectBackup{Svc: e.connect, ConnectInstance: types.Instance{Id: in}}
	// The search for who a workspace is assigned to may lag behind a change
	waitAssigned := func(id *string) {
		t.Helper()
		for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(5 * time.Second) {
			all, err := cb.workspaceAssociations(ctx)
			must("searching for assignments", err)
			if len(all[aws.ToString(id)]) == len(members) {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("%d assignments found, want %d", len(all[aws.ToString(id)]), len(members))
			}
		}
	}
	waitAssigned(id)
	root := t.TempDir()
	files := &FileWriter{BasePath: root}
	if err := files.init(e.source); err != nil {
		t.Fatal(err)
	}
	cb.TheWriter = files
	must("backing up the workspace", cb.backupWorkspace(ctx, types.WorkspaceSummary{Id: id, Name: aws.String(name)},
		func() (map[string][]workspaceAssociation, error) { return cb.workspaceAssociations(ctx) }))
	source := filepath.Join(root, e.source, string(Workspaces), safeFileName(name))

	_, err = e.connect.UpdateWorkspaceMetadata(ctx, &connect.UpdateWorkspaceMetadataInput{InstanceId: in, WorkspaceId: id,
		Name: aws.String(name), Description: aws.String("changed by the test"), Title: aws.String("changed")})
	must("changing the workspace", err)
	_, err = e.connect.UpdateWorkspacePage(ctx, &connect.UpdateWorkspacePageInput{InstanceId: in, WorkspaceId: id,
		Page: aws.String(page), Slug: aws.String("cbit-changed")})
	must("changing the page", err)
	removed, err := e.connect.DisassociateWorkspace(ctx, &connect.DisassociateWorkspaceInput{InstanceId: in, WorkspaceId: id,
		ResourceArns: members[:1]})
	must("removing an assignment", err)
	if len(removed.FailedList) > 0 {
		t.Fatalf("removing an assignment: %s", aws.ToString(removed.FailedList[0].ErrorCode))
	}
	visibility(types.VisibilityNone)
	for deadline := time.Now().Add(2 * time.Minute); time.Now().Before(deadline); time.Sleep(5 * time.Second) {
		all, err := cb.workspaceAssociations(ctx)
		must("searching for assignments", err)
		if len(all[aws.ToString(id)]) < len(members) {
			break
		}
	}

	check := func(what, wantName string, id *string) {
		t.Helper()
		got, err := workspaceReader{e.connect}.DescribeWorkspace(ctx, &connect.DescribeWorkspaceInput{InstanceId: in, WorkspaceId: id})
		must("describing the workspace", err)
		w := got.Workspace
		if aws.ToString(w.Name) != wantName || aws.ToString(w.Description) != seedDescription || aws.ToString(w.Title) != "cbit title" ||
			w.Visibility != types.VisibilityAssigned {
			t.Errorf("%s: %q, description %q, title %q, visibility %s; want the backup's", what, aws.ToString(w.Name),
				aws.ToString(w.Description), aws.ToString(w.Title), w.Visibility)
		}
		cr := ConnectRestore{ConnectInstanceId: in}
		pages, err := cr.workspacePages(ctx, e.connect, id)
		must("listing the pages", err)
		if p := pages[page]; aws.ToString(p.Slug) != "cbit-page" || !strings.Contains(aws.ToString(p.ResourceArn), view) {
			t.Errorf("%s: the page is %q showing %s", what, aws.ToString(p.Slug), aws.ToString(p.ResourceArn))
		}
		media, err := e.connect.ListWorkspaceMedia(ctx, &connect.ListWorkspaceMediaInput{InstanceId: in, WorkspaceId: id})
		must("listing the images", err)
		if len(media.Media) != images {
			t.Errorf("%s: %d images, want %d", what, len(media.Media), images)
		}
		waitAssigned(id)
	}
	restore := func(newName string) {
		t.Helper()
		cr := ConnectRestore{ConnectInstanceId: in, Config: e.cfg, Source: source, Element: Workspaces, NewName: newName,
			ConnectSvc: e.connect, S3Svc: e.s3}
		must("restoring the workspace", cr.Restore(ctx))
	}
	restore("")
	check("restored in place", name, id)

	restore(name + " copy")
	all, err := allPages(ctx, connect.NewListWorkspacesPaginator(workspaceReader{e.connect}, &connect.ListWorkspacesInput{InstanceId: in,
		MaxResults: aws.Int32(listPage)}), func(o *connect.ListWorkspacesOutput) []types.WorkspaceSummary { return o.WorkspaceSummaryList })
	must("listing workspaces", err)
	for _, w := range all {
		if aws.ToString(w.Name) == name+" copy" {
			check("restored as a new one", name+" copy", w.Id)
			return
		}
	}
	t.Error("the new workspace isn't listed")
}
