package connect_backup

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

const testExtraUserID = "00000000-0000-0000-0000-0000000001e9" // assigned since the backup

// goldenWorkspace is the golden backup's workspace with pages, images and assignments
var goldenWorkspace = filepath.Join(goldenBackup, string(Workspaces), "example-workspace"+jsonExtn)

// restoreWorkspaceFrom restores source over svc's workspace, in the backed-up instance unless edit says otherwise, and
// gives what it said beside its error
func restoreWorkspaceFrom(svc ConnectAPI, source string, edit func(*ConnectRestore)) (string, error) {
	var out bytes.Buffer
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: source, Element: Workspaces, ConnectSvc: svc}
	if edit != nil {
		edit(&cr)
	}
	log.SetOutput(&out)
	defer log.SetOutput(os.Stderr)
	err := cr.Restore(context.Background())
	return out.String(), err
}

// restoredWorkspace is example-workspace as it is once restored: a fake whose workspace a restore has nothing to do to
func restoredWorkspace() fakeTargetWorkspace {
	w := testWorkspaces()[0]
	return fakeTargetWorkspace{now: &w, pages: testWorkspacePages(),
		media: []types.MediaItem{
			{Type: types.MediaTypeImageLogoLightHorizontal, Source: aws.String(base64.StdEncoding.EncodeToString([]byte(testLogo)))},
			{Type: types.MediaTypeImageLogoLightFavicon, Source: aws.String(base64.StdEncoding.EncodeToString([]byte(testFavicon)))},
		},
		associations: []types.WorkspaceAssociationSearchSummary{assignedTo("USER", testUserID), assignedTo("ROUTING_PROFILE", testProfileID)},
	}
}

func assignedTo(kind, id string) types.WorkspaceAssociationSearchSummary {
	return types.WorkspaceAssociationSearchSummary{ResourceId: aws.String(id), ResourceType: aws.String(kind),
		WorkspaceId: aws.String(testWorkspaceID)}
}

// TestRestoreWorkspaceNothingToChange writes nothing to a workspace that is as backed up, so a rerun is safe
func TestRestoreWorkspaceNothingToChange(t *testing.T) {
	target := &fakeTarget{workspace: restoredWorkspace()}
	for _, removeExtras := range []bool{false, true} {
		if _, err := restoreWorkspaceFrom(target, goldenWorkspace, func(cr *ConnectRestore) { cr.RemoveExtras = removeExtras }); err != nil {
			t.Fatal(err)
		}
	}
	if len(target.writes) != 0 {
		t.Errorf("changed the workspace: %s", describeCalls(target.writes))
	}
}

// changedWorkspace is example-workspace changed in every part since the backup, and hidden, with a page and a user added
func changedWorkspace() fakeTargetWorkspace {
	w := restoredWorkspace()
	w.now.Description, w.now.Title, w.now.Tags = aws.String("changed"), nil, nil
	w.now.Visibility = types.VisibilityNone
	w.now.Theme = &types.WorkspaceTheme{Light: &types.WorkspaceThemeConfig{
		Palette: &types.WorkspaceThemePalette{Canvas: &types.PaletteCanvas{PageBackground: aws.String("#000000")}},
		Images: &types.WorkspaceThemeImages{Logo: &types.ImagesLogo{Default: aws.String("https://images.example/now.png"),
			Favicon: aws.String("https://images.example/icon.png?X-Amz-Signature=" + testSignature)}}}}
	w.pages = []types.WorkspacePage{
		{Page: aws.String("HOME"), ResourceArn: aws.String(testInstanceArn + "/view/" + testEditedViewID), Slug: aws.String("added")},
		{Page: aws.String("Added page"), ResourceArn: aws.String(testInstanceArn + "/view/" + testViewID)},
	}
	w.media[0].Source = aws.String(base64.StdEncoding.EncodeToString([]byte("another logo")))
	w.associations = []types.WorkspaceAssociationSearchSummary{assignedTo("USER", testUserID), assignedTo("USER", testExtraUserID)}
	return w
}

// themedWorkspace is the golden workspace's file, its theme given a colour
func themedWorkspace(t *testing.T) string {
	return copyBackupWith(t, Workspaces, "example-workspace", func(b *workspaceBackup) {
		b.Theme.Light.Palette = &types.WorkspaceThemePalette{Canvas: &types.PaletteCanvas{PageBackground: aws.String("#ffffff")}}
	})
}

// TestRestoreWorkspaceInPlace puts back each part that changed, and only that, the visibility after them all. The added
// page is kept, and so is the added user unless RemoveExtras is set. The theme never gets the backup's link to an image,
// nor the workspace's own signed one.
func TestRestoreWorkspaceInPlace(t *testing.T) {
	in, id := aws.String(testInstanceID), aws.String(testWorkspaceID)
	pages := testWorkspacePages()
	for _, removeExtras := range []bool{false, true} {
		t.Run(fmt.Sprintf("remove extras %v", removeExtras), func(t *testing.T) {
			target := &fakeTarget{workspace: changedWorkspace()}
			logs, err := restoreWorkspaceFrom(target, themedWorkspace(t), func(cr *ConnectRestore) { cr.RemoveExtras = removeExtras })
			if err != nil {
				t.Fatal(err)
			}
			want := []any{
				&connect.UpdateWorkspaceMetadataInput{InstanceId: in, WorkspaceId: id, Name: aws.String("example-workspace"),
					Description: aws.String("example workspace description"), Title: aws.String("Example")},
				&connect.UpdateWorkspaceThemeInput{InstanceId: in, WorkspaceId: id, Theme: &types.WorkspaceTheme{
					Light: &types.WorkspaceThemeConfig{
						Palette: &types.WorkspaceThemePalette{Canvas: &types.PaletteCanvas{PageBackground: aws.String("#ffffff")}},
						Images:  &types.WorkspaceThemeImages{Logo: &types.ImagesLogo{Default: aws.String("https://images.example/now.png")}}}}},
				&connect.ImportWorkspaceMediaInput{InstanceId: in, WorkspaceId: id, MediaType: types.MediaTypeImageLogoLightHorizontal,
					MediaSource: aws.String("data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte(testLogo)))},
				// As backed up already, but the theme was written without the workspace's own link to it
				&connect.ImportWorkspaceMediaInput{InstanceId: in, WorkspaceId: id, MediaType: types.MediaTypeImageLogoLightFavicon,
					MediaSource: aws.String("data:image/x-icon;base64," + base64.StdEncoding.EncodeToString([]byte(testFavicon)))},
				&connect.UpdateWorkspacePageInput{InstanceId: in, WorkspaceId: id, Page: pages[0].Page,
					ResourceArn: pages[0].ResourceArn, Slug: aws.String("")},
				&connect.CreateWorkspacePageInput{InstanceId: in, WorkspaceId: id, Page: pages[1].Page,
					ResourceArn: pages[1].ResourceArn, InputData: pages[1].InputData, Slug: pages[1].Slug},
				&connect.AssociateWorkspaceInput{InstanceId: in, WorkspaceId: id,
					ResourceArns: []string{testInstanceArn + "/routing-profile/" + testProfileID}},
			}
			if removeExtras {
				want = append(want, &connect.DisassociateWorkspaceInput{InstanceId: in, WorkspaceId: id,
					ResourceArns: []string{testInstanceArn + "/agent/" + testExtraUserID}})
			}
			want = append(want,
				&connect.UpdateWorkspaceVisibilityInput{InstanceId: in, WorkspaceId: id, Visibility: types.VisibilityAssigned},
				&connect.TagResourceInput{ResourceArn: aws.String(testInstanceArn + "/workspace/" + testWorkspaceID),
					Tags: map[string]string{"team": "example"}})
			if !reflect.DeepEqual(target.writes, want) {
				t.Errorf("calls:%s\nwant:%s", describeCalls(target.writes), describeCalls(want))
			}
			if kept := strings.Contains(logs, "assignment to agent/"+testExtraUserID); kept == removeExtras {
				t.Errorf("the added user said to be kept: %v\n%s", kept, logs)
			}
		})
	}
}

// TestRestoreWorkspaceKeepsOwnImage checks a new theme doesn't lose the workspace's own image where the backup doesn't hold
// it and the link to it can't be written back: it's imported again after the theme, or the theme is left when it can't be read
func TestRestoreWorkspaceKeepsOwnImage(t *testing.T) {
	source := copyBackupWith(t, Workspaces, "example-workspace", func(b *workspaceBackup) {
		b.Theme.Light.Palette = &types.WorkspaceThemePalette{Canvas: &types.PaletteCanvas{PageBackground: aws.String("#ffffff")}}
		b.Media = nil
	})
	target := &fakeTarget{workspace: changedWorkspace()}
	if _, err := restoreWorkspaceFrom(target, source, nil); err != nil {
		t.Fatal(err)
	}
	theme := slices.Index(target.writeNames(), "UpdateWorkspaceTheme")
	if theme < 0 || theme+1 == len(target.writes) {
		t.Fatalf("calls %q, want the theme updated and an image after it", target.writeNames())
	}
	want := &connect.ImportWorkspaceMediaInput{InstanceId: aws.String(testInstanceID), WorkspaceId: aws.String(testWorkspaceID),
		MediaType:   types.MediaTypeImageLogoLightFavicon,
		MediaSource: aws.String("data:image/x-icon;base64," + base64.StdEncoding.EncodeToString([]byte(testFavicon)))}
	if !reflect.DeepEqual(target.writes[theme+1], any(want)) {
		t.Errorf("after the theme: %s, want %s", describeCalls(target.writes[theme+1:theme+2]), describeCalls([]any{want}))
	}

	unlisted := changedWorkspace()
	unlisted.media = unlisted.media[:1]
	denied := changedWorkspace()
	denied.errs = map[string]error{"ListWorkspaceMedia": errBoom}
	for name, w := range map[string]fakeTargetWorkspace{"not listed": unlisted, "can't be listed": denied} {
		target := &fakeTarget{workspace: w}
		_, err := restoreWorkspaceFrom(target, source, nil)
		if err == nil || !strings.Contains(err.Error(), "its theme is left as it is") {
			t.Errorf("%s: Restore() = %v, want the theme left", name, err)
		}
		if slices.Contains(target.writeNames(), "UpdateWorkspaceTheme") {
			t.Errorf("%s: the theme was updated: %q", name, target.writeNames())
		}
	}
}

// TestRestoreWorkspaceAssignedToNoOne keeps who a workspace is assigned to when the backup has no one, and says so
func TestRestoreWorkspaceAssignedToNoOne(t *testing.T) {
	target := &fakeTarget{workspace: restoredWorkspace()}
	source := copyBackupWith(t, Workspaces, "example-workspace", func(b *workspaceBackup) { b.Associations = []workspaceAssociation{} })
	logs, err := restoreWorkspaceFrom(target, source, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(target.writes) != 0 || !strings.Contains(logs, "assignment to agent/"+testUserID) {
		t.Errorf("wrote %s and said %q, want nothing written and the user said to be kept", describeCalls(target.writes), logs)
	}
}

// TestRestoreWorkspaceClears clears the description and title the backup doesn't have
func TestRestoreWorkspaceClears(t *testing.T) {
	target := &fakeTarget{workspace: restoredWorkspace()}
	source := copyBackupWith(t, Workspaces, "example-workspace", func(b *workspaceBackup) { b.Description, b.Title = nil, nil })
	if _, err := restoreWorkspaceFrom(target, source, nil); err != nil {
		t.Fatal(err)
	}
	want := []any{&connect.UpdateWorkspaceMetadataInput{InstanceId: aws.String(testInstanceID), WorkspaceId: aws.String(testWorkspaceID),
		Name: aws.String("example-workspace"), Description: aws.String(""), Title: aws.String("")}}
	if !reflect.DeepEqual(target.writes, want) {
		t.Errorf("calls:%s\nwant:%s", describeCalls(target.writes), describeCalls(want))
	}
}

// TestRestoreWorkspacePartFails carries on after each part that fails, but leaves the workspace hidden, and says what
// was and wasn't restored
func TestRestoreWorkspacePartFails(t *testing.T) {
	for method, part := range map[string]string{
		"UpdateWorkspaceMetadata": "name, description and title",
		"UpdateWorkspaceTheme":    "theme",
		"ImportWorkspaceMedia":    "images",
		"UpdateWorkspacePage":     "pages",
		"CreateWorkspacePage":     "pages",
		"AssociateWorkspace":      "assignments",
	} {
		t.Run(method, func(t *testing.T) {
			target := &fakeTarget{workspace: changedWorkspace()}
			target.workspace.errs = map[string]error{method: errBoom}
			_, err := restoreWorkspaceFrom(target, themedWorkspace(t), nil)
			if !errors.Is(err, errBoom) {
				t.Fatalf("Restore() = %v, want %v", err, errBoom)
			}
			done, not, _ := strings.Cut(err.Error(), "Not restored: ")
			if !strings.Contains(not, part+"; visibility (still NONE, not ASSIGNED)") || strings.Contains(done, part) {
				t.Errorf("Restore() = %v, want %s and the visibility alone not restored", err, part)
			}
			names := target.writeNames()
			if slices.Contains(names, "UpdateWorkspaceVisibility") || slices.Contains(names, "TagResource") {
				t.Errorf("a half-restored workspace was shown or tagged: %q", names)
			}
			if !slices.Contains(names, "AssociateWorkspace") {
				t.Errorf("stopped at the first failure: %q", names)
			}
		})
	}
	target := &fakeTarget{workspace: changedWorkspace()}
	target.workspace.errs = map[string]error{"UpdateWorkspaceVisibility": errBoom}
	if _, err := restoreWorkspaceFrom(target, themedWorkspace(t), nil); !errors.Is(err, errBoom) ||
		!strings.Contains(err.Error(), "Not restored: visibility (still NONE, not ASSIGNED): ") {
		t.Errorf("Restore() = %v, want the visibility alone not restored", err)
	}
}

// TestRestoreWorkspaceReadDenied changes nothing in a workspace that can't be read first
func TestRestoreWorkspaceReadDenied(t *testing.T) {
	for _, method := range []string{"DescribeWorkspace", "ListWorkspacePages", "ListWorkspaceMedia", "SearchWorkspaceAssociations"} {
		target := &fakeTarget{workspace: changedWorkspace()}
		target.workspace.errs = map[string]error{method: &types.AccessDeniedException{Message: aws.String("denied")}}
		_, err := restoreWorkspaceFrom(target, goldenWorkspace, nil)
		if denied := (*types.AccessDeniedException)(nil); !errors.As(err, &denied) || len(target.writes) != 0 {
			t.Errorf("%s denied: Restore() = %v, calls %q, want the denial and no calls", method, err, target.writeNames())
		}
	}
}

// TestRestoreWorkspaceSeenByFewer hides a workspace more people see than the backup says before anything is put in it,
// and puts nothing in it when that fails
func TestRestoreWorkspaceSeenByFewer(t *testing.T) {
	for _, now := range []types.Visibility{types.VisibilityPublic, types.VisibilityAll} {
		for _, fails := range []error{nil, errBoom} {
			target := &fakeTarget{workspace: changedWorkspace()}
			target.workspace.now.Visibility = now
			target.workspace.errs = map[string]error{"UpdateWorkspaceVisibility": fails}
			if _, err := restoreWorkspaceFrom(target, goldenWorkspace, nil); !errors.Is(err, fails) {
				t.Errorf("from %s: Restore() = %v, want %v", now, err, fails)
			}
			names := target.writeNames()
			if len(names) == 0 || names[0] != "UpdateWorkspaceVisibility" || slices.Contains(names[1:], "UpdateWorkspaceVisibility") ||
				(len(names) == 1) != (fails != nil) {
				t.Errorf("from %s, visibility failing with %v: calls %q", now, fails, names)
			}
		}
	}
}

// TestRestoreWorkspaceUnreadPart leaves what the backup couldn't read as it is, says so, and doesn't show the workspace
// to more people
func TestRestoreWorkspaceUnreadPart(t *testing.T) {
	target := &fakeTarget{workspace: changedWorkspace()}
	source := copyBackupWith(t, Workspaces, "example-workspace", func(b *workspaceBackup) { b.Pages, b.Associations = nil, nil })
	logs, err := restoreWorkspaceFrom(target, source, func(cr *ConnectRestore) { cr.RemoveExtras = true })
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range target.writeNames() {
		if strings.Contains(name, "Page") || strings.Contains(name, "ssociate") || name == "UpdateWorkspaceVisibility" {
			t.Errorf("called %s", name)
		}
	}
	if !strings.Contains(logs, "pages, assignments") || !strings.Contains(logs, "visibility is left at NONE") {
		t.Errorf("said %q, want what was left as it is", logs)
	}
}

// TestRestoreWorkspaceAssignsInBatches assigns more than one call takes, and fails naming each Connect says it refused,
// or doesn't mention
func TestRestoreWorkspaceAssignsInBatches(t *testing.T) {
	user := func(i int) string { return fmt.Sprintf("00000000-0000-0000-0000-0000000a%04d", i) }
	source := copyBackupWith(t, Workspaces, "example-workspace", func(b *workspaceBackup) {
		b.Associations = nil
		for i := range maxWorkspaceAssociations + 5 {
			b.Associations = append(b.Associations, workspaceAssociation{ResourceId: aws.String(user(i)), ResourceType: aws.String("USER")})
		}
	})
	target := &fakeTarget{workspace: restoredWorkspace()}
	target.workspace.associations = nil
	target.workspace.now.Visibility = types.VisibilityNone
	target.workspace.refused, target.workspace.unmentioned = []string{user(3)}, []string{user(27)}
	_, err := restoreWorkspaceFrom(target, source, nil)
	if err == nil || !strings.Contains(err.Error(), "agent/"+user(3)+": ExampleErrorCode: example refusal") ||
		!strings.Contains(err.Error(), "agent/"+user(27)+": Connect's answer doesn't say it did") || strings.Contains(err.Error(), user(4)) {
		t.Errorf("Restore() = %v, want the two not assigned", err)
	}
	var sizes []int
	for _, w := range target.writes {
		in, ok := w.(*connect.AssociateWorkspaceInput)
		if !ok {
			t.Errorf("%T called", w)
			continue
		}
		sizes = append(sizes, len(in.ResourceArns))
	}
	if !slices.Equal(sizes, []int{maxWorkspaceAssociations, 5}) {
		t.Errorf("batches of %v", sizes)
	}
}

// TestRestoreWorkspaceAssignedAlready takes an assignment Connect says is there already, which its search didn't give yet,
// as done, whether the answer or the call says so
func TestRestoreWorkspaceAssignedAlready(t *testing.T) {
	there := &types.ResourceConflictException{Message: aws.String("there already")}
	for _, inAnswer := range []bool{true, false} {
		target := &fakeTarget{workspace: restoredWorkspace()}
		target.workspace.associations = target.workspace.associations[:1]
		if inAnswer {
			target.workspace.refused, target.workspace.refusedCode = []string{testProfileID}, there.ErrorCode()
		} else {
			target.workspace.errs = map[string]error{"AssociateWorkspace": there}
		}
		if _, err := restoreWorkspaceFrom(target, goldenWorkspace, nil); err != nil {
			t.Errorf("in the answer %v: Restore() = %v, want nil", inAnswer, err)
		}
	}
}

// TestRestoreWorkspacePageThere updates a page Connect says is there, though it didn't list it, and gives both errors
// when that fails too
func TestRestoreWorkspacePageThere(t *testing.T) {
	there := aws.String("there already")
	for _, tt := range []struct{ conflict, fails error }{{&types.DuplicateResourceException{Message: there}, nil},
		{&types.DuplicateResourceException{Message: there}, errBoom}, {&types.ResourceConflictException{Message: there}, nil}} {
		conflict, fails := tt.conflict, tt.fails
		target := &fakeTarget{workspace: restoredWorkspace()}
		target.workspace.pages = testWorkspacePages()[:1]
		target.workspace.errs = map[string]error{"CreateWorkspacePage": conflict, "UpdateWorkspacePage": fails}
		_, err := restoreWorkspaceFrom(target, goldenWorkspace, nil)
		if !errors.Is(err, fails) || fails != nil && !errors.Is(err, conflict) {
			t.Errorf("Restore() = %v, want %v", err, fails)
		}
		if got := target.writeNames(); !slices.Equal(got, []string{"CreateWorkspacePage", "UpdateWorkspacePage"}) {
			t.Errorf("calls %q", got)
		}
	}
}

// TestRestoreWorkspaceCreate makes a workspace whose HOME page Connect makes with it, and stops, with nothing in it,
// when it can't be hidden
func TestRestoreWorkspaceCreate(t *testing.T) {
	create := func(cr *ConnectRestore) { cr.NewName = "example-copy" }
	target := &fakeTarget{}
	if _, err := restoreWorkspaceFrom(target, goldenWorkspace, create); err != nil {
		t.Fatal(err)
	}
	want := []string{"CreateWorkspace", "UpdateWorkspaceVisibility", "ImportWorkspaceMedia", "ImportWorkspaceMedia",
		"UpdateWorkspacePage", "CreateWorkspacePage", "AssociateWorkspace", "UpdateWorkspaceVisibility"}
	if got := target.writeNames(); !slices.Equal(got, want) {
		t.Errorf("calls %q, want %q", got, want)
	}

	target = &fakeTarget{}
	target.workspace.errs = map[string]error{"UpdateWorkspaceVisibility": errBoom}
	if _, err := restoreWorkspaceFrom(target, goldenWorkspace, create); !errors.Is(err, errBoom) {
		t.Errorf("Restore() = %v, want %v", err, errBoom)
	}
	if got := target.writeNames(); !slices.Equal(got, want[:2]) {
		t.Errorf("calls %q, want %q", got, want[:2])
	}
}

// TestRestoreWorkspaceDryRun prints what it would do, an image as its size, and does none of it
func TestRestoreWorkspaceDryRun(t *testing.T) {
	for _, newName := range []string{"", "example-copy"} {
		target := &fakeTarget{workspace: changedWorkspace()}
		var out bytes.Buffer
		if _, err := restoreWorkspaceFrom(target, themedWorkspace(t), func(cr *ConnectRestore) {
			cr.NewName, cr.DryRun, cr.Out = newName, true, &out
		}); err != nil {
			t.Fatal(err)
		}
		if len(target.writes) != 0 {
			t.Errorf("a dry run changed the instance: %q", target.writeNames())
		}
		want := []string{"would call ImportWorkspaceMedia ", "characters of base64", "would call CreateWorkspacePage ",
			"would call AssociateWorkspace ", "would call UpdateWorkspaceVisibility "}
		if newName != "" {
			want = append(want, "would call CreateWorkspace ")
		}
		for _, w := range want {
			if !strings.Contains(out.String(), w) {
				t.Errorf("dry run output has no %q:\n%s", w, out.String())
			}
		}
		if strings.Contains(out.String(), base64.StdEncoding.EncodeToString([]byte(testLogo))) {
			t.Errorf("dry run output holds the image:\n%s", out.String())
		}
	}
}

// workspaceNames are the types example-workspace and the pages below name objects of
var workspaceNames = []ConnectElement{Workspaces, Views, Users, RoutingProfiles, Queues}

// TestRestoreWorkspaceIntoAnotherInstance maps each page's view, one of Connect's own among them, the ARN and the ID in
// its InputData, and who the workspace is assigned to
func TestRestoreWorkspaceIntoAnotherInstance(t *testing.T) {
	const otherServiceARN = "arn:aws:cases:us-east-1:000000000000:domain/11111111-1111-1111-1111-1111111111fe"
	target := targetFrom(t, append(slices.Clone(workspaceNames), DataTables, Metrics)...)
	source := copyBackupWith(t, Workspaces, "example-workspace", func(b *workspaceBackup) {
		b.Pages[0].ResourceArn = aws.String("arn:aws:connect:us-east-1:aws:view/example-managed")
		b.Pages[1].InputData = aws.String(`{"queue":"` + testInstanceArn + "/queue/" + testQueueID + `","user":"` + testUserID + `","table":"` + testDataTableID + `","metric":"` + testEditedMetricID +
			`","domain":"` + otherServiceARN + `"}`)
	})
	if _, err := restoreWorkspaceFrom(target, source, intoTarget); err != nil {
		t.Fatal(err)
	}
	noSourceIDs(t, target.writes)
	got := map[string]*connect.UpdateWorkspacePageInput{}
	for _, w := range target.writes {
		switch in := w.(type) {
		case *connect.UpdateWorkspacePageInput:
			got[aws.ToString(in.Page)] = in
		case *connect.AssociateWorkspaceInput:
			if want := []string{targetInstanceArn + "/agent/" + targetID(testUserID),
				targetInstanceArn + "/routing-profile/" + targetID(testProfileID)}; !slices.Equal(in.ResourceArns, want) {
				t.Errorf("assigned to %q, want %q", in.ResourceArns, want)
			}
		}
	}
	if len(got) != 2 {
		t.Fatalf("pages restored: %s", describeCalls(target.writes))
	}
	if view := aws.ToString(got["HOME"].ResourceArn); view != "arn:aws:connect:eu-west-1:aws:view/example-managed" {
		t.Errorf("HOME shows %s, want Connect's own view in the target's Region", view)
	}
	page := got["Example page"]
	if want := targetInstanceArn + "/view/" + targetID(testEditedViewID); aws.ToString(page.ResourceArn) != want {
		t.Errorf("the page shows %s, want %s", aws.ToString(page.ResourceArn), want)
	}
	if want := `{"queue":"` + targetInstanceArn + "/queue/" + targetID(testQueueID) + `","user":"` + targetID(testUserID) +
		`","table":"` + targetID(testDataTableID) + `","metric":"` + targetID(testEditedMetricID) + `","domain":"` + otherServiceARN + `"}`; aws.ToString(page.InputData) != want {
		t.Errorf("the page's InputData is %s, want %s", aws.ToString(page.InputData), want)
	}
}

func intoTarget(cr *ConnectRestore) {
	cr.ConnectInstanceId, cr.IntoAnotherInstance = aws.String(targetInstanceID), true
}

// TestRestoreWorkspaceUnmapped refuses, before it changes anything, a workspace that names what the other instance
// doesn't have, or has two of
func TestRestoreWorkspaceUnmapped(t *testing.T) {
	page := func(edit func(*types.WorkspacePage)) func(*workspaceBackup) {
		return func(b *workspaceBackup) { edit(&b.Pages[1]) }
	}
	for name, tt := range map[string]struct {
		edit    func(*workspaceBackup)
		without ConnectElement
		want    string
	}{
		"no such view":            {without: Views, want: "example-edited-view"},
		"no such user":            {without: Users, want: "users"},
		"no such routing profile": {without: RoutingProfiles, want: "example-routing-profile"},
		"no such workspace":       {without: Workspaces, want: "--create"},
		"a view of no known form": {want: "isn't a view", edit: page(func(p *types.WorkspacePage) {
			p.ResourceArn = aws.String(testInstanceArn + "/view/example")
		})},
		"an ARN of no known form in InputData": {want: "isn't a known type's", edit: page(func(p *types.WorkspacePage) {
			p.InputData = aws.String(`{"a":"` + testInstanceArn + `/queue/example"}`)
		})},
		"an ID of nothing backed up in InputData": {want: testExtraUserID, edit: page(func(p *types.WorkspacePage) {
			p.InputData = aws.String(`{"a":"` + testExtraUserID + `"}`)
		})},
		"assigned to something else": {want: "neither a user nor a routing profile", edit: func(b *workspaceBackup) {
			b.Associations[0] = workspaceAssociation{ResourceType: aws.String("QUEUE"), ResourceId: aws.String(testQueueID),
				ResourceArn: aws.String(testInstanceArn + "/queue/" + testQueueID)}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			target := targetFrom(t, slices.DeleteFunc(slices.Clone(workspaceNames), func(e ConnectElement) bool { return e == tt.without })...)
			source := goldenWorkspace
			if tt.edit != nil {
				source = copyBackupWith(t, Workspaces, "example-workspace", tt.edit)
			}
			if _, err := restoreWorkspaceFrom(target, source, intoTarget); !errors.Is(err, ErrUnmapped) || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Restore() = %v, want ErrUnmapped with %q", err, tt.want)
			}
			if len(target.writes) != 0 {
				t.Errorf("changed the instance: %q", target.writeNames())
			}
		})
	}
	target := targetFrom(t, workspaceNames...)
	target.objects[Workspaces] = append(target.objects[Workspaces],
		objectRef{id: targetID(testExtraUserID), name: "example-workspace", own: "example-workspace"})
	if _, err := restoreWorkspaceFrom(target, goldenWorkspace, intoTarget); !errors.Is(err, ErrUnmapped) ||
		!strings.Contains(err.Error(), `2 of workspaces "example-workspace"`) || len(target.writes) != 0 {
		t.Errorf("Restore() = %v, want ErrUnmapped for the workspace named twice, and no calls: %q", err, target.writeNames())
	}
}

// TestRestoreWorkspaceThemeWarns says which image a theme links to that the backup doesn't hold
func TestRestoreWorkspaceThemeWarns(t *testing.T) {
	target := &fakeTarget{workspace: restoredWorkspace()}
	source := copyBackupWith(t, Workspaces, "example-workspace", func(b *workspaceBackup) { b.Media = b.Media[:1] })
	logs, err := restoreWorkspaceFrom(target, source, nil)
	if err != nil || len(target.writes) != 0 || !strings.Contains(logs, string(types.MediaTypeImageLogoLightFavicon)) {
		t.Errorf("Restore() = %v, said %q, calls %q", err, logs, target.writeNames())
	}
}

// TestImageURL checks an image is sent as the data: URL Connect takes, of its own kind
func TestImageURL(t *testing.T) {
	for data, kind := range map[string]string{
		testLogo:               "image/png",
		testFavicon:            "image/x-icon",
		"\xff\xd8\xff\xe0jpeg": "image/jpeg",
		"GIF89a example":       "image/gif",
		`<?xml version="1.0"?><svg xmlns="http://www.w3.org/2000/svg"/>`: "image/svg+xml",
		`<svg xmlns="http://www.w3.org/2000/svg"/>`:                      "image/svg+xml",
		"example": "text/plain", // no image: Connect says so
	} {
		if got, want := imageURL([]byte(data)), "data:"+kind+";base64,"+base64.StdEncoding.EncodeToString([]byte(data)); got != want {
			t.Errorf("imageURL(%q) = %s, want %s", data, got, want)
		}
	}
}

// TestWorkspaceMemberKind checks who a workspace is assigned to is told by its type, or else by its ARN, whatever type
// Connect gives it
func TestWorkspaceMemberKind(t *testing.T) {
	user, profile := testInstanceArn+"/agent/"+testUserID, testInstanceArn+"/routing-profile/"+testProfileID
	for _, tt := range []struct{ arn, id, kind, wantKind, wantID string }{
		{"", testUserID, "USER", workspaceUser, testUserID},
		{user, testUserID, "AGENT", workspaceUser, testUserID},
		{user, "", "", workspaceUser, testUserID},
		{profile, testProfileID, "a new type", workspaceProfile, testProfileID},
		{testInstanceArn + "/queue/" + testQueueID, testQueueID, "QUEUE", "", ""},
		{"", testUserID, "AGENT", "", ""},
	} {
		kind, id := workspaceAssociation{ResourceArn: aws.String(tt.arn), ResourceId: aws.String(tt.id), ResourceType: aws.String(tt.kind)}.member()
		if kind != tt.wantKind || id != tt.wantID {
			t.Errorf("%q of type %q: member() = %q, %q; want %q, %q", tt.arn, tt.kind, kind, id, tt.wantKind, tt.wantID)
		}
	}
}
