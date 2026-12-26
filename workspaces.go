package connect_backup

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"mime"
	"net/url"
	"strings"
	"sync"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// maxWorkspaceMedia caps one downloaded image, in bytes. Connect takes one as text of up to 533,333 characters, or by a
// link, for which it gives no limit. Tests lower it.
var maxWorkspaceMedia int64 = 5 << 20

// workspaceBackup is one workspace's backup file: the workspace as DescribeWorkspace gives it, its members at the top of
// the file, then its pages (the view each shows, by ARN), who it's assigned to, and its images. Each list is "[]" when it
// has none and left out when it couldn't be read.
type workspaceBackup struct {
	types.Workspace
	Pages        []types.WorkspacePage
	Associations []workspaceAssociation
	Media        []workspaceMedia
}

// workspaceAssociation is a user or routing profile a workspace is assigned to. Connect gives its name too, left out
// here: a user's is the username.
type workspaceAssociation struct {
	ResourceArn  *string
	ResourceId   *string
	ResourceType *string
}

// workspaceMedia is one of a workspace's images, its bytes as base64, which is how ImportWorkspaceMedia takes them. Data
// is left out for an image Connect lists without a source.
type workspaceMedia struct {
	Type types.MediaType
	Data []byte
}

// backupWorkspaces writes each workspace to its own file, named for the workspace (Connect keeps their names unique in
// an instance). The associations of every workspace are searched for once, at the first.
func (cb ConnectBackup) backupWorkspaces(ctx context.Context) error {
	associations := sync.OnceValues(func() (map[string][]workspaceAssociation, error) { return cb.workspaceAssociations(ctx) })
	return backupListed(cb, Workspaces, "Workspaces", func() ([]types.WorkspaceSummary, error) {
		return allPages(ctx, connect.NewListWorkspacesPaginator(workspaceReader{cb.Svc}, &connect.ListWorkspacesInput{
			InstanceId: cb.ConnectInstance.Id, MaxResults: aws.Int32(listPage),
		}),
			func(o *connect.ListWorkspacesOutput) []types.WorkspaceSummary { return o.WorkspaceSummaryList })
	}, func(w types.WorkspaceSummary) error { return cb.backupWorkspace(ctx, w, associations) })
}

// backupWorkspace writes one listed workspace. One deleted since it was listed, whichever call says so, is skipped. One
// whose pages, associations or images can't be read is counted as failed, and written without them only where it has no
// file yet (writeItem).
func (cb ConnectBackup) backupWorkspace(ctx context.Context, w types.WorkspaceSummary, associations func() (map[string][]workspaceAssociation, error)) error {
	name := aws.ToString(w.Name)
	instance := cb.ConnectInstance.Id
	describe := &connect.DescribeWorkspaceInput{InstanceId: instance, WorkspaceId: w.Id}
	o, err := workspaceReader{cb.Svc}.DescribeWorkspace(ctx, describe)
	if err != nil {
		return cb.describeFailed(Workspaces, err, "describe workspace %q", name)
	}
	if o.Workspace == nil || o.Workspace.Id == nil || o.Workspace.Name == nil {
		return cb.done(Workspaces, fmt.Errorf("describe workspace %q: Connect returned no workspace", name))
	}

	b := workspaceBackup{Workspace: *o.Workspace}
	unsignTheme(b.Theme)
	var pagesErr, mediaErr error
	b.Pages, pagesErr = wholeList(ctx, connect.NewListWorkspacePagesPaginator(cb.Svc,
		&connect.ListWorkspacePagesInput{InstanceId: instance, WorkspaceId: w.Id, MaxResults: aws.Int32(contentPage)}),
		func(o *connect.ListWorkspacePagesOutput) []types.WorkspacePage { return o.WorkspacePageList })
	media, mediaErr := cb.Svc.ListWorkspaceMedia(ctx, &connect.ListWorkspaceMediaInput{InstanceId: instance, WorkspaceId: w.Id})
	if err := deletedSince(func() error {
		_, err := workspaceReader{cb.Svc}.DescribeWorkspace(ctx, describe)
		return err
	}, pagesErr, mediaErr); err != nil {
		return cb.describeFailed(Workspaces, err, "describe workspace %q again", name)
	}
	if mediaErr == nil {
		b.Media, mediaErr = readMedia(ctx, media.Media)
	}
	all, associationsErr := associations()
	if associationsErr == nil {
		b.Associations = append([]workspaceAssociation{}, all[aws.ToString(w.Id)]...)
	}

	partErr := errors.Join(
		wrapf(pagesErr, "workspace %q: list its pages", name),
		wrapf(associationsErr, "workspace %q: search for who it's assigned to", name),
		wrapf(mediaErr, "workspace %q: read its images", name))
	return cb.item(Workspaces, errors.Join(partErr,
		wrapf(cb.writeItem(b, partErr == nil), "write workspace %q", name)), "workspace %q", name)
}

// workspaceAssociations is who each workspace, by ID, is assigned to. The search isn't narrowed to a workspace, as
// Connect doesn't say what it calls the field, so one search does for them all.
func (cb ConnectBackup) workspaceAssociations(ctx context.Context) (map[string][]workspaceAssociation, error) {
	found, err := wholeList(ctx, connect.NewSearchWorkspaceAssociationsPaginator(cb.Svc,
		&connect.SearchWorkspaceAssociationsInput{InstanceId: cb.ConnectInstance.Id, MaxResults: aws.Int32(contentPage)}),
		func(o *connect.SearchWorkspaceAssociationsOutput) []types.WorkspaceAssociationSearchSummary {
			return o.WorkspaceAssociations
		})
	if err != nil {
		return nil, err
	}
	byWorkspace := map[string][]workspaceAssociation{}
	for _, a := range found {
		id := aws.ToString(a.WorkspaceId)
		if id == "" { // optional in the answer, like the ARN, which ends with it
			_, id, _ = strings.Cut(aws.ToString(a.WorkspaceArn), "/workspace/")
		}
		if id == "" {
			return nil, errors.New("an association names no workspace")
		}
		byWorkspace[id] = append(byWorkspace[id], workspaceAssociation{
			ResourceArn: a.ResourceArn, ResourceId: a.ResourceId, ResourceType: a.ResourceType})
	}
	return byWorkspace, nil
}

// readMedia is a workspace's images with their bytes, or nil and an error, naming the image's type, if one can't be read
func readMedia(ctx context.Context, items []types.MediaItem) ([]workspaceMedia, error) {
	all := []workspaceMedia{}
	for _, item := range items {
		m := workspaceMedia{Type: item.Type}
		if source := aws.ToString(item.Source); source != "" {
			var err error
			if m.Data, err = mediaBytes(ctx, source); err != nil {
				return nil, fmt.Errorf("%s: %w", item.Type, err)
			}
		}
		all = append(all, m)
	}
	return all, nil
}

// mediaBytes is the image a media item's source holds: a link to download it from, a data: URL, or the bytes as base64
// (Connect's API reference says "the source URL or data"). A link may be signed, so it's never written, and no error
// holds it.
func mediaBytes(ctx context.Context, source string) ([]byte, error) {
	encoded, isData := source, strings.HasPrefix(source, "data:")
	if !isData && strings.Contains(source, "://") {
		d, err := download(ctx, source, maxWorkspaceMedia, "an image")
		if err != nil {
			return nil, fmt.Errorf("download: %w", err)
		}
		// A page asking for a sign-in, say, isn't the image
		if t, _, err := mime.ParseMediaType(d.contentType); err == nil && strings.HasPrefix(t, "text/") {
			return nil, fmt.Errorf("download: the answer is %s, not an image", t)
		}
		return d.data, nil
	}
	if isData {
		head, data, _ := strings.Cut(source, ",")
		if !strings.HasSuffix(head, ";base64") {
			return nil, errors.New("a data: URL that isn't base64")
		}
		encoded = data
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, errors.New("its source is neither a link nor base64")
	}
	return data, nil
}

// unsignTheme takes the query, where a signature would be, off a link to an image in a workspace's theme: the image
// itself is in Media
func unsignTheme(theme *types.WorkspaceTheme) {
	if theme == nil {
		return
	}
	for _, c := range []*types.WorkspaceThemeConfig{theme.Dark, theme.Light} {
		if c == nil || c.Images == nil || c.Images.Logo == nil {
			continue
		}
		for _, link := range []*string{c.Images.Logo.Default, c.Images.Logo.Favicon} {
			if link == nil || !strings.Contains(*link, "://") {
				continue
			}
			bare, _, _ := strings.Cut(*link, "?")
			if u, err := url.Parse(bare); err == nil {
				u.User = nil
				bare = u.String()
			}
			*link = bare
		}
	}
}
