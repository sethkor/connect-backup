package connect_backup

// Restoring a workspace (https://github.com/sethkor/connect-backup/issues/257): its name and theme, images, pages,
// who it's assigned to, and who can see it

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
	"github.com/aws/smithy-go"
)

const (
	// maxWorkspaceAssociations is how many users and routing profiles Connect takes in one call (its API reference)
	maxWorkspaceAssociations = 25
	// maxThemeImage is the longest a theme's link to an image can be when it's written (its API reference)
	maxThemeImage = 254
)

// The parts of a workspace's ARN-named members: "<instance ARN>/agent/<ID>", "<instance ARN>/routing-profile/<ID>"
const (
	workspaceUser    = "agent"
	workspaceProfile = "routing-profile"
)

// workspaceNow is a workspace as the instance has it: what a restore compares the backup with, so it writes only what
// differs. media has the images the backup holds too, but for one that couldn't be read, which is written again.
type workspaceNow struct {
	types.Workspace
	id      *string
	pages   map[string]types.WorkspacePage
	members []string // as workspaceAssociation.member
	media   map[types.MediaType][]byte
}

// restoreWorkspace restores a workspace file in place, by the workspace's ID (in another instance, the workspace of its
// name there), or with --create as a new one of that name. What it names is mapped first, all of it, so one thing that
// can't be mapped stops the restore before it changes anything. Then the name, description and title, the theme, the
// images, the pages, who it's assigned to, and last who can see it (applyWorkspace), then its tags. Only what differs is
// written. Pages the backup doesn't hold are kept, and so are assignments, unless RemoveExtras is set.
func (cr *ConnectRestore) restoreWorkspace(ctx context.Context) error {
	var b workspaceBackup
	if err := cr.readJSON(ctx, cr.Source, &b); err != nil {
		return err
	}
	if b.Id == nil || b.Name == nil {
		return errors.New("no Id and Name in workspace source " + cr.Source)
	}
	name := *b.Name
	m := cr.mapper(b.Arn)
	svc := cr.connectAPI()

	var pagesErr, membersErr error
	b.Pages, pagesErr = m.mapWorkspacePages(ctx, name, b.Pages)
	members, membersErr := m.mapWorkspaceMembers(ctx, b.Associations)
	if err := errors.Join(pagesErr, membersErr); err != nil {
		return fmt.Errorf("could not map workspace %q to instance %s: %w", name, m.target.id, err)
	}

	if cr.NewName != "" {
		now, err := cr.createWorkspace(ctx, svc, m, b)
		if err != nil {
			return err
		}
		return cr.applyWorkspace(ctx, svc, m, cr.NewName, b, members, now)
	}

	id, err := m.objectID(ctx, Workspaces, b.Id, name)
	if err != nil {
		return err
	}
	if m.isMadeFrom(id, cr.Source) {
		return nil // made by this restore's create pass (restore --all --create-missing), with everything
	}
	now, err := cr.workspaceNow(ctx, svc, id, b)
	if err != nil {
		return fmt.Errorf("could not read workspace %q, so nothing in it was changed: %w", name, err)
	}
	if err := cr.applyWorkspace(ctx, svc, m, name, b, members, now); err != nil {
		return err
	}
	if hasTags(now.Tags, restoredTags(b.Tags)) {
		return nil
	}
	if err := cr.restoreTags(ctx, svc, b.Arn, id, b.Tags); err != nil {
		return fmt.Errorf("workspace %q: %w", name, err)
	}
	return nil
}

// createWorkspace makes a workspace from the backed-up one, without the links to its images (plainTheme), and hides it
// from everyone at once: the API reference doesn't say who can see a new one, and it has nothing in it yet. It may have
// pages already, so they're listed.
func (cr *ConnectRestore) createWorkspace(ctx context.Context, svc ConnectAPI, m *mapper, b workspaceBackup) (workspaceNow, error) {
	theme := plainTheme(b.Theme)
	out, err := svc.CreateWorkspace(ctx, &connect.CreateWorkspaceInput{
		InstanceId: cr.ConnectInstanceId, Name: aws.String(cr.NewName), Description: b.Description, Title: b.Title,
		Theme: theme, Tags: restoredTags(b.Tags),
	})
	if err != nil {
		return workspaceNow{}, fmt.Errorf("could not create workspace: %w", err)
	}
	if out.WorkspaceId == nil {
		return workspaceNow{}, errors.New("could not create workspace: Connect returned no ID")
	}
	m.made(Workspaces, objectRef{id: *b.Id, name: cr.NewName, own: cr.NewName}, out.WorkspaceId)
	now := workspaceNow{id: out.WorkspaceId, Workspace: types.Workspace{Name: aws.String(cr.NewName),
		Description: b.Description, Title: b.Title, Theme: theme, Visibility: types.VisibilityNone}}
	if err := cr.setVisibility(ctx, svc, now.id, types.VisibilityNone); err != nil {
		return workspaceNow{}, fmt.Errorf("workspace %q made, but not hidden while the rest is restored, so nothing else "+
			"was put in it: %w", cr.NewName, err)
	}
	if now.pages, err = cr.workspacePages(ctx, svc, now.id); err != nil {
		return workspaceNow{}, fmt.Errorf("workspace %q made, visible to no one, but nothing else was put in it: %w",
			cr.NewName, err)
	}
	return now, nil
}

// workspaceNow reads the workspace id as the instance has it, but for what the backup b has nothing to compare with
func (cr *ConnectRestore) workspaceNow(ctx context.Context, svc ConnectAPI, id *string, b workspaceBackup) (workspaceNow, error) {
	now := workspaceNow{id: id}
	o, err := workspaceReader{svc}.DescribeWorkspace(ctx, &connect.DescribeWorkspaceInput{InstanceId: cr.ConnectInstanceId, WorkspaceId: id})
	if err != nil {
		return now, fmt.Errorf("describe it: %w", err)
	}
	if o.Workspace == nil {
		return now, errors.New("describe it: Connect returned no workspace")
	}
	now.Workspace = *o.Workspace
	if len(b.Pages) > 0 {
		if now.pages, err = cr.workspacePages(ctx, svc, id); err != nil {
			return now, err
		}
	}
	if b.Associations != nil { // even when it's empty: one added since is kept, and said to be
		cb := ConnectBackup{Svc: svc, ConnectInstance: types.Instance{Id: cr.ConnectInstanceId}}
		all, err := cb.workspaceAssociations(ctx)
		if err != nil {
			return now, fmt.Errorf("search for who it's assigned to: %w", err)
		}
		for _, a := range all[aws.ToString(id)] {
			if kind, member := a.member(); kind != "" {
				now.members = append(now.members, kind+"/"+member)
			}
		}
	}
	if slices.ContainsFunc(b.Media, func(i workspaceMedia) bool { return len(i.Data) > 0 }) {
		media, err := svc.ListWorkspaceMedia(ctx, &connect.ListWorkspaceMediaInput{InstanceId: cr.ConnectInstanceId, WorkspaceId: id})
		if err != nil {
			return now, fmt.Errorf("list its images: %w", err)
		}
		now.media = map[types.MediaType][]byte{}
		for _, item := range media.Media {
			if !slices.ContainsFunc(b.Media, func(i workspaceMedia) bool { return i.Type == item.Type }) {
				continue
			}
			if data, err := mediaBytes(ctx, aws.ToString(item.Source)); err == nil {
				now.media[item.Type] = data
			}
		}
	}
	return now, nil
}

// workspacePages is the workspace's pages, by name
func (cr *ConnectRestore) workspacePages(ctx context.Context, svc ConnectAPI, id *string) (map[string]types.WorkspacePage, error) {
	list, err := allPages(ctx, connect.NewListWorkspacePagesPaginator(svc, &connect.ListWorkspacePagesInput{
		InstanceId: cr.ConnectInstanceId, WorkspaceId: id, MaxResults: aws.Int32(contentPage),
	}), func(o *connect.ListWorkspacePagesOutput) []types.WorkspacePage { return o.WorkspacePageList })
	if err != nil {
		return nil, fmt.Errorf("list its pages: %w", err)
	}
	pages := map[string]types.WorkspacePage{}
	for _, p := range list {
		pages[aws.ToString(p.Page)] = p
	}
	return pages, nil
}

// visibilityReach orders who can see a workspace, from no one to an instance's customers
var visibilityReach = map[types.Visibility]int{types.VisibilityNone: 1, types.VisibilityAssigned: 2,
	types.VisibilityAll: 3, types.VisibilityPublic: 4}

// fewerSee reports whether fewer people see a workspace with visibility a than with b, both known
func fewerSee(a, b types.Visibility) bool {
	return visibilityReach[a] > 0 && visibilityReach[a] < visibilityReach[b]
}

// applyWorkspace gives the workspace now, named name, what the backup b and members hold and it doesn't. A part that
// fails doesn't stop the others, but the workspace is shown to more people only once every part is in it, and the
// error says what was and wasn't restored. One that's to be seen by fewer people is made so first: what's put in it may
// not be for those who see it now (customers, with PUBLIC). A workspace in use otherwise keeps its visibility while it's
// restored: hiding it would take it from the agents working in it, for good if the restore then failed.
func (cr *ConnectRestore) applyWorkspace(ctx context.Context, svc ConnectAPI, m *mapper, name string, b workspaceBackup,
	members []string, now workspaceNow) error {
	in, id, visibility := cr.ConnectInstanceId, now.id, now.Visibility
	reach := b.Visibility != "" && b.Visibility != visibility
	if reach && fewerSee(b.Visibility, visibility) {
		if err := cr.setVisibility(ctx, svc, id, b.Visibility); err != nil {
			return fmt.Errorf("workspace %q: nothing in it was changed: %w", name, err)
		}
		visibility, reach = b.Visibility, false
	}

	var done, not []string
	var errs []error
	part := func(what string, err error) {
		if err != nil {
			not = append(not, what)
			errs = append(errs, err)
			return
		}
		done = append(done, what)
	}

	part("name, description and title", cr.restoreWorkspaceMetadata(ctx, svc, name, b, now))
	part("theme", cr.restoreWorkspaceTheme(ctx, svc, m, name, b, now))
	// What the backup couldn't read is left as the instance has it
	var unread []string
	if b.Media == nil {
		unread = append(unread, "images")
	} else {
		var failed []error
		for _, i := range b.Media {
			if len(i.Data) == 0 {
				m.warn("workspace %q: the backup lists its image %s without its data, so it's left as it is", name, i.Type)
				continue
			}
			if data, ok := now.media[i.Type]; ok && bytes.Equal(data, i.Data) {
				continue
			}
			_, err := svc.ImportWorkspaceMedia(ctx, &connect.ImportWorkspaceMediaInput{InstanceId: in, WorkspaceId: id,
				MediaType: i.Type, MediaSource: aws.String(imageURL(i.Data))})
			failed = append(failed, wrapf(err, "could not import its image %s", i.Type))
		}
		part("images", errors.Join(failed...))
	}
	if b.Pages == nil {
		unread = append(unread, "pages")
	} else {
		var failed []error
		for _, p := range b.Pages {
			failed = append(failed, wrapf(cr.restoreWorkspacePage(ctx, svc, id, p, now.pages), "could not restore its page %q",
				aws.ToString(p.Page)))
		}
		part("pages", errors.Join(failed...))
	}
	if b.Associations == nil {
		unread = append(unread, "assignments")
	} else {
		part("assignments", cr.restoreWorkspaceMembers(ctx, svc, m, name, id, members, now.members))
	}
	if len(unread) > 0 {
		m.warn("workspace %q: the backup doesn't have its %s (they couldn't be read), left as they are", name,
			strings.Join(unread, ", "))
	}

	if reach {
		what := fmt.Sprintf("visibility (still %s, not %s)", visibility, b.Visibility)
		switch {
		case len(errs) > 0:
			not = append(not, what)
		case len(unread) > 0:
			m.warn("workspace %q: its visibility is left at %s, not the backup's %s, as the backup doesn't have the whole of "+
				"it: check the workspace, then set it yourself", name, visibility, b.Visibility)
		default:
			if err := cr.setVisibility(ctx, svc, id, b.Visibility); err != nil {
				part(what, err)
			}
		}
	}
	if len(errs) == 0 {
		return nil
	}
	restored := "none of it"
	if len(done) > 0 {
		restored = strings.Join(done, "; ")
	}
	return fmt.Errorf("workspace %q (%s) is only partly restored. Restored: %s. Not restored: %s: %w", name,
		aws.ToString(id), restored, strings.Join(not, "; "), errors.Join(errs...))
}

func (cr *ConnectRestore) setVisibility(ctx context.Context, svc ConnectAPI, id *string, v types.Visibility) error {
	_, err := svc.UpdateWorkspaceVisibility(ctx, &connect.UpdateWorkspaceVisibilityInput{
		InstanceId: cr.ConnectInstanceId, WorkspaceId: id, Visibility: v,
	})
	return wrapf(err, "could not set its visibility to %s", v)
}

// imageURL is an image as Connect takes it, a data: URL. Its API reference says "a base64-encoded string", but Connect
// refuses base64 alone ("Image source must be either valid base64 data URL or a presigned S3 URL", seen 2026-12-26).
func imageURL(data []byte) string {
	kind, _, _ := strings.Cut(http.DetectContentType(data), ";")
	if strings.HasPrefix(kind, "text/") && bytes.Contains(data, []byte("<svg")) {
		kind = "image/svg+xml" // text, as far as DetectContentType knows
	}
	return "data:" + kind + ";base64," + base64.StdEncoding.EncodeToString(data)
}

// orCleared is the backed-up text want as an update takes it, where nil leaves what's there: an empty one when the
// workspace has text and the backup none
func orCleared(want, now *string) *string {
	if want == nil && aws.ToString(now) != "" {
		return aws.String("")
	}
	return want
}

func sameText(a, b *string) bool { return aws.ToString(a) == aws.ToString(b) }

func (cr *ConnectRestore) restoreWorkspaceMetadata(ctx context.Context, svc ConnectAPI, name string, b workspaceBackup, now workspaceNow) error {
	if name == aws.ToString(now.Name) && sameText(b.Description, now.Description) && sameText(b.Title, now.Title) {
		return nil
	}
	_, err := svc.UpdateWorkspaceMetadata(ctx, &connect.UpdateWorkspaceMetadataInput{
		InstanceId: cr.ConnectInstanceId, WorkspaceId: now.id, Name: aws.String(name),
		Description: orCleared(b.Description, now.Description), Title: orCleared(b.Title, now.Title),
	})
	return wrapf(err, "could not update its name, description and title")
}

// plainTheme is a theme's colours and fonts, without its links to images, nil when it has none. The backup's links have
// lost their query, where a signature would be, and are the backed-up workspace's own, so they may be dead: restore never
// writes one. The images themselves are imported.
func plainTheme(t *types.WorkspaceTheme) *types.WorkspaceTheme {
	if t == nil {
		return nil
	}
	plain := func(c *types.WorkspaceThemeConfig) *types.WorkspaceThemeConfig {
		if c == nil || c.Palette == nil && c.Typography == nil {
			return nil
		}
		return &types.WorkspaceThemeConfig{Palette: c.Palette, Typography: c.Typography}
	}
	out := types.WorkspaceTheme{Dark: plain(t.Dark), Light: plain(t.Light)}
	if out.Dark == nil && out.Light == nil {
		return nil
	}
	return &out
}

// themeImages is a theme's links to images, by the type each is imported as
func themeImages(t *types.WorkspaceTheme) map[types.MediaType]string {
	links := map[types.MediaType]string{}
	add := func(c *types.WorkspaceThemeConfig, logo, favicon types.MediaType) {
		if c == nil || c.Images == nil || c.Images.Logo == nil {
			return
		}
		for kind, link := range map[types.MediaType]*string{logo: c.Images.Logo.Default, favicon: c.Images.Logo.Favicon} {
			if aws.ToString(link) != "" {
				links[kind] = *link
			}
		}
	}
	if t != nil {
		add(t.Dark, types.MediaTypeImageLogoDarkHorizontal, types.MediaTypeImageLogoDarkFavicon)
		add(t.Light, types.MediaTypeImageLogoLightHorizontal, types.MediaTypeImageLogoLightFavicon)
	}
	return links
}

// restoreWorkspaceTheme gives the workspace the backup's colours and fonts when they differ. An update may replace the
// whole theme, so the links the workspace itself has to its images go with them. One that's signed or too long can't be
// written back, as it would soon be dead, or be refused: that image is imported again after the update, from the backup, or
// else as the workspace has it now. The theme is left alone when it can't be read.
func (cr *ConnectRestore) restoreWorkspaceTheme(ctx context.Context, svc ConnectAPI, m *mapper, name string, b workspaceBackup, now workspaceNow) error {
	have := themeImages(now.Theme)
	if b.Media != nil {
		backedUp := themeImages(b.Theme)
		for _, kind := range types.MediaType("").Values() {
			held := slices.ContainsFunc(b.Media, func(i workspaceMedia) bool { return i.Type == kind })
			if backedUp[kind] != "" && !held {
				m.warn("workspace %q: its theme links to an image (%s) the backup doesn't hold, and the link may be dead, so "+
					"that image is left as it is", name, kind)
			}
		}
	}
	theme := plainTheme(b.Theme)
	if reflect.DeepEqual(theme, plainTheme(now.Theme)) {
		return nil
	}
	if theme == nil {
		m.warn("workspace %q: the backup has no colours or fonts for it, and it has some: they're left as they are", name)
		return nil
	}
	var again []types.MediaType
	keep := func(kind types.MediaType) *string {
		link := have[kind]
		if link == "" {
			return nil
		}
		if strings.Contains(link, "?") || len(link) > maxThemeImage {
			imported := slices.ContainsFunc(b.Media, func(i workspaceMedia) bool { return i.Type == kind && len(i.Data) > 0 })
			if !imported {
				again = append(again, kind)
			}
			// Imported again even if it's as backed up (applyWorkspace): the update may take the workspace's link to it away
			delete(now.media, kind)
			return nil
		}
		return &link
	}
	images := func(c **types.WorkspaceThemeConfig, logo, favicon types.MediaType) {
		l := types.ImagesLogo{Default: keep(logo), Favicon: keep(favicon)}
		if l.Default == nil && l.Favicon == nil {
			return
		}
		if *c == nil {
			*c = &types.WorkspaceThemeConfig{}
		}
		(*c).Images = &types.WorkspaceThemeImages{Logo: &l}
	}
	images(&theme.Dark, types.MediaTypeImageLogoDarkHorizontal, types.MediaTypeImageLogoDarkFavicon)
	images(&theme.Light, types.MediaTypeImageLogoLightHorizontal, types.MediaTypeImageLogoLightFavicon)
	own, err := cr.workspaceImages(ctx, svc, now.id, again)
	if err != nil {
		return fmt.Errorf("its theme is left as it is, as changing it could lose an image: %w", err)
	}
	if _, err := svc.UpdateWorkspaceTheme(ctx, &connect.UpdateWorkspaceThemeInput{
		InstanceId: cr.ConnectInstanceId, WorkspaceId: now.id, Theme: theme,
	}); err != nil {
		return fmt.Errorf("could not update its theme: %w", err)
	}
	var errs []error
	for _, i := range own {
		_, err := svc.ImportWorkspaceMedia(ctx, &connect.ImportWorkspaceMediaInput{InstanceId: cr.ConnectInstanceId,
			WorkspaceId: now.id, MediaType: i.Type, MediaSource: aws.String(imageURL(i.Data))})
		errs = append(errs, wrapf(err, "its theme was updated, but its own image %s could not be put back: check it's still there", i.Type))
	}
	return errors.Join(errs...)
}

// workspaceImages reads the workspace's own images of the types kinds, all of them or an error
func (cr *ConnectRestore) workspaceImages(ctx context.Context, svc ConnectAPI, id *string, kinds []types.MediaType) ([]workspaceMedia, error) {
	if len(kinds) == 0 {
		return nil, nil
	}
	out, err := svc.ListWorkspaceMedia(ctx, &connect.ListWorkspaceMediaInput{InstanceId: cr.ConnectInstanceId, WorkspaceId: id})
	if err != nil {
		return nil, fmt.Errorf("list its images: %w", err)
	}
	var images []workspaceMedia
	for _, kind := range kinds {
		at := slices.IndexFunc(out.Media, func(i types.MediaItem) bool { return i.Type == kind && aws.ToString(i.Source) != "" })
		if at < 0 {
			return nil, fmt.Errorf("its theme links to an image %s that Connect doesn't list", kind)
		}
		data, err := mediaBytes(ctx, *out.Media[at].Source)
		if err != nil {
			return nil, fmt.Errorf("read its image %s: %w", kind, err)
		}
		images = append(images, workspaceMedia{Type: kind, Data: data})
	}
	return images, nil
}

// restoreWorkspacePage updates the page when the workspace has it (a new workspace may have its system pages, HOME and
// AGENT_EXPERIENCE, already), and makes it otherwise. One Connect then says is there, though it didn't list it, is updated.
func (cr *ConnectRestore) restoreWorkspacePage(ctx context.Context, svc ConnectAPI, id *string, p types.WorkspacePage,
	pages map[string]types.WorkspacePage) error {
	have, ok := pages[aws.ToString(p.Page)]
	if ok && sameText(p.ResourceArn, have.ResourceArn) && sameText(p.InputData, have.InputData) && sameText(p.Slug, have.Slug) {
		return nil
	}
	var createErr error
	if !ok {
		_, createErr = svc.CreateWorkspacePage(ctx, &connect.CreateWorkspacePageInput{
			InstanceId: cr.ConnectInstanceId, WorkspaceId: id, Page: p.Page, ResourceArn: p.ResourceArn, InputData: p.InputData,
			Slug: p.Slug,
		})
		if createErr == nil || !errAlreadyDone(createErr, false) {
			return createErr
		}
	}
	if _, err := svc.UpdateWorkspacePage(ctx, &connect.UpdateWorkspacePageInput{
		InstanceId: cr.ConnectInstanceId, WorkspaceId: id, Page: p.Page, ResourceArn: p.ResourceArn,
		InputData: orCleared(p.InputData, have.InputData), Slug: orCleared(p.Slug, have.Slug),
	}); err != nil {
		return errors.Join(createErr, err) // the conflict too: another page may have its slug
	}
	return nil
}

// restoreWorkspaceMembers assigns the workspace to each of want it isn't assigned to (now). One it's assigned to and the
// backup doesn't hold is kept, and said so, unless RemoveExtras is set.
func (cr *ConnectRestore) restoreWorkspaceMembers(ctx context.Context, svc ConnectAPI, m *mapper, name string, id *string,
	want, now []string) error {
	without := func(list, in []string) []string {
		return slices.DeleteFunc(slices.Clone(list), func(s string) bool { return slices.Contains(in, s) })
	}
	missing, extra := without(want, now), without(now, want)
	if len(extra) > 0 && !cr.RemoveExtras {
		for _, e := range extra {
			m.say("Kept workspace %q's assignment to %s: the backup doesn't hold it (--remove-extras would remove it)", name, e)
		}
		extra = nil
	}
	if len(missing)+len(extra) == 0 {
		return nil
	}
	instance, err := m.memberInstance(ctx)
	if err != nil {
		return err
	}
	return errors.Join(
		eachMemberBatch(instance, missing, "assign it to", false, func(arns []string) ([]types.SuccessfulBatchAssociationSummary, []types.FailedBatchAssociationSummary, error) {
			o, err := svc.AssociateWorkspace(ctx, &connect.AssociateWorkspaceInput{
				InstanceId: cr.ConnectInstanceId, WorkspaceId: id, ResourceArns: arns})
			if err != nil {
				return nil, nil, err
			}
			return o.SuccessfulList, o.FailedList, nil
		}),
		eachMemberBatch(instance, extra, "remove its assignment to", true, func(arns []string) ([]types.SuccessfulBatchAssociationSummary, []types.FailedBatchAssociationSummary, error) {
			o, err := svc.DisassociateWorkspace(ctx, &connect.DisassociateWorkspaceInput{
				InstanceId: cr.ConnectInstanceId, WorkspaceId: id, ResourceArns: arns})
			if err != nil {
				return nil, nil, err
			}
			return o.SuccessfulList, o.FailedList, nil
		}))
}

// eachMemberBatch makes call for members, at most maxWorkspaceAssociations at a time, and checks the answer for each: one
// Connect says failed, or doesn't mention, is an error, but not one already as it should be (errAlreadyDone, wantGone for
// a disassociate): the search that says who's assigned may lag. A batch that fails doesn't stop the next.
func eachMemberBatch(instance string, members []string, what string, wantGone bool,
	call func(arns []string) ([]types.SuccessfulBatchAssociationSummary, []types.FailedBatchAssociationSummary, error)) error {
	var errs []error
	for batch := range slices.Chunk(members, maxWorkspaceAssociations) {
		arns := make([]string, len(batch))
		for i, member := range batch {
			arns[i] = instance + "/" + member
		}
		succeeded, failed, err := call(arns)
		if len(batch) == 1 && errAlreadyDone(err, wantGone) {
			continue
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("could not %s %s: %w", what, strings.Join(batch, ", "), err))
			continue
		}
		for _, member := range batch {
			is := func(a *string) bool { return strings.HasSuffix(aws.ToString(a), "/"+member) }
			if i := slices.IndexFunc(failed, func(f types.FailedBatchAssociationSummary) bool { return is(f.ResourceArn) }); i >= 0 {
				why := &smithy.GenericAPIError{Code: aws.ToString(failed[i].ErrorCode), Message: aws.ToString(failed[i].ErrorMessage)}
				if !errAlreadyDone(why, wantGone) {
					errs = append(errs, fmt.Errorf("could not %s %s: %s: %s", what, member, why.Code, why.Message))
				}
			} else if !slices.ContainsFunc(succeeded, func(s types.SuccessfulBatchAssociationSummary) bool { return is(s.ResourceArn) }) {
				errs = append(errs, fmt.Errorf("could not %s %s: Connect's answer doesn't say it did", what, member))
			}
		}
	}
	return errors.Join(errs...)
}

// memberInstance is the ARN of the instance restored into, which its users' and routing profiles' start with
func (m *mapper) memberInstance(ctx context.Context) (string, error) {
	if m.sameInstance() && m.source.id != "" {
		return m.source.String(), nil
	}
	target, err := m.targetInstance(ctx)
	if err != nil {
		return "", err
	}
	return target.String(), nil
}

// member is the kind (workspaceUser or workspaceProfile) and ID of what an association assigns the workspace to: "" for
// any other kind, or one without an ID. The ARN tells the kind where Connect gives a type its API reference doesn't have.
func (a workspaceAssociation) member() (kind, id string) {
	resource := aws.ToString(a.ResourceArn)
	switch aws.ToString(a.ResourceType) {
	case "USER":
		kind = workspaceUser
	case "ROUTING_PROFILE":
		kind = workspaceProfile
	default:
		for _, k := range []string{workspaceUser, workspaceProfile} {
			if strings.Contains(resource, "/"+k+"/") {
				kind = k
			}
		}
	}
	if id = aws.ToString(a.ResourceId); id == "" {
		id = resource
	}
	if id = id[strings.LastIndex(id, "/")+1:]; id == "" || kind == "" {
		return "", ""
	}
	return kind, id
}

// mapWorkspaceMembers is who the workspace is assigned to in the instance restored into, each as "<kind>/<ID>" (member)
func (m *mapper) mapWorkspaceMembers(ctx context.Context, associations []workspaceAssociation) ([]string, error) {
	var out []string
	var errs []error
	for _, a := range associations {
		kind, id := a.member()
		element := Users
		switch kind {
		case workspaceProfile:
			element = RoutingProfiles
		case "":
			errs = append(errs, fmt.Errorf("%w: it's assigned to %q, of type %q, neither a user nor a routing profile", ErrUnmapped,
				aws.ToString(a.ResourceArn), aws.ToString(a.ResourceType)))
			continue
		}
		mapped, err := m.refID(ctx, element, &id, "")
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if member := kind + "/" + *mapped; !slices.Contains(out, member) {
			out = append(out, member)
		}
	}
	return out, errors.Join(errs...)
}

// managedViewPattern is the start of the ARN of one of Connect's own views, the same in every instance but for its
// partition and Region
var managedViewPattern = regexp.MustCompile(arnPart + `connect:[a-z0-9-]+:aws:view/`)

// mapWorkspacePages maps each page's view, and the ARNs and IDs in its InputData, into the instance restored into. nil
// stays nil. A page Connect listed without a name or a view can't be written, and is left out with a warning.
func (m *mapper) mapWorkspacePages(ctx context.Context, workspace string, pages []types.WorkspacePage) ([]types.WorkspacePage, error) {
	if pages == nil {
		return nil, nil
	}
	out := []types.WorkspacePage{}
	var errs []error
	for _, p := range pages {
		if aws.ToString(p.Page) == "" || aws.ToString(p.ResourceArn) == "" {
			m.warn("workspace %q: its page %q has no name or no view in the backup, so it's left as it is", workspace,
				aws.ToString(p.Page))
			continue
		}
		var viewErr, inputErr error
		p.ResourceArn, viewErr = m.mapPageView(ctx, p.ResourceArn)
		p.InputData, inputErr = m.mapPageInput(ctx, p.InputData)
		errs = append(errs, wrapf(viewErr, "page %q's view", aws.ToString(p.Page)),
			wrapf(inputErr, "page %q's InputData", aws.ToString(p.Page)))
		out = append(out, p)
	}
	return out, errors.Join(errs...)
}

// mapPageView maps a page's view: in another instance, the view of the same name, or Connect's own in its Region
func (m *mapper) mapPageView(ctx context.Context, view *string) (*string, error) {
	if !m.sameInstance() && !managedViewPattern.MatchString(*view) {
		g := connectARNPattern.FindStringSubmatch(*view)
		if g == nil || g[0] != *view || g[4] != m.source.id || arnTypes[g[5]] != Views {
			return nil, fmt.Errorf("%w: %s isn't a view of the backed-up instance", ErrUnmapped, *view)
		}
	}
	return m.mapWorkspaceARNs(ctx, view)
}

// mapWorkspaceARNs is mapContent, for what a page names: Connect's own views are named in the target's Region too, and
// an ARN of the backed-up instance that mapContent wouldn't know as an object's is refused, not half mapped
func (m *mapper) mapWorkspaceARNs(ctx context.Context, s *string) (*string, error) {
	if s == nil || m.sameInstance() {
		return m.mapContent(ctx, s)
	}
	for _, g := range connectARNPattern.FindAllStringSubmatchIndex(*s, -1) {
		// Matched as the instance's alone (no type, group 5), with more after it
		if g[10] < 0 && (*s)[g[8]:g[9]] == m.source.id && strings.HasPrefix((*s)[g[1]:], "/") {
			return nil, fmt.Errorf("%w: it names something of the backed-up instance by an ARN that isn't a known type's",
				ErrUnmapped)
		}
	}
	target, err := m.targetInstance(ctx)
	if err != nil {
		return nil, err
	}
	mapped, err := m.mapContent(ctx, s)
	if err != nil {
		return nil, err
	}
	return aws.String(managedViewPattern.ReplaceAllLiteralString(*mapped,
		"arn:"+target.partition+":connect:"+target.region+":aws:view/")), nil
}

// workspaceInputRefs are the types an ID on its own in a page's InputData is looked for among, in the backup
var workspaceInputRefs = append(slices.Clone(ruleFunctionRefs), Views, EmailAddresses, DataTables, Metrics,
	TestCases, ExtractionDefinitions)

// mapPageInput maps what a page gives its view, a JSON string: its ARNs, and each ID on its own, as a rule's conditions
// are (mapRuleFunction). In another instance, an ID on its own that's no backed-up object's can't be mapped: it may be a
// Cases template's, say, which is another there. Another service's ARN is left as it is, as in a flow (mapContent).
func (m *mapper) mapPageInput(ctx context.Context, input *string) (*string, error) {
	mapped, err := m.mapWorkspaceARNs(ctx, input)
	if err != nil || mapped == nil {
		return mapped, err
	}
	s := *mapped
	arns := anyARNPattern.FindAllStringIndex(s, -1)
	var errs []error
	var out strings.Builder
	last := 0
	for _, loc := range bareIDPattern.FindAllStringIndex(s, -1) {
		if inSpan(loc, arns) || !standsAlone(s, loc) {
			continue
		}
		id, err := m.mapInputID(ctx, s[loc[0]:loc[1]])
		if err != nil {
			errs = append(errs, err)
			continue
		}
		out.WriteString(s[last:loc[0]] + id)
		last = loc[1]
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return aws.String(out.String() + s[last:]), nil
}

// mapInputID is mapBareID, for an ID in a page's InputData
func (m *mapper) mapInputID(ctx context.Context, id string) (string, error) {
	for _, element := range workspaceInputRefs {
		if made, ok := m.created[element][id]; ok {
			return made, nil
		}
	}
	if m.sameInstance() {
		return id, nil
	}
	if id == m.source.id {
		return m.target.id, nil
	}
	for _, element := range workspaceInputRefs {
		x, err := m.sourceIndex(ctx, element)
		if err != nil {
			return "", err
		}
		if _, ok := x.byID[id]; ok {
			mapped, err := m.refID(ctx, element, &id, "")
			if err != nil {
				return "", err
			}
			return *mapped, nil
		}
	}
	return "", fmt.Errorf("%w: %s is no object's in the backup, so it can't be matched in instance %s", ErrUnmapped, id,
		m.target.id)
}

// hasTags reports whether an object with the tags now has each of want already
func hasTags(now, want map[string]string) bool {
	for k, v := range want {
		if have, ok := now[k]; !ok || have != v {
			return false
		}
	}
	return true
}
