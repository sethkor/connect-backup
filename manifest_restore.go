package connect_backup

// Which of a backup folder's files a restore goes by (https://github.com/sethkor/connect-backup/issues/269): those its
// manifest lists (manifest.go), so a file left from before an object was renamed or deleted can't win over the current
// one.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// ErrOlderFiles is returned, wrapped, by a restore that would have to go by files the last backup may not have written
var ErrOlderFiles = errors.New("which of the backup's files are current isn't known")

// olderFilesFlag is how to go on all the same
const olderFilesFlag = "--include-older-files restores every file"

// folderFile is a file in a backup's folder, and when it was written
type folderFile struct {
	name     string
	modified time.Time
}

// base is a file's name in its folder
func base(source string) string { return path.Base(filepath.ToSlash(source)) }

// readManifest reads the backup's manifest, once: none for a backup made before there was one, or with
// IncludeOlderFiles. A restore of one object only matches by it, so it goes on without one it can't read.
func (cr *ConnectRestore) readManifest(ctx context.Context, m *mapper) error {
	if m.manifestRead || cr.IncludeOlderFiles {
		return nil
	}
	err := cr.loadManifest(ctx, m)
	if err != nil && !m.all && ctx.Err() == nil {
		m.manifestRead = true
		m.say("Matching by every file of the backup, older ones included, without its manifest: %v", err)
		return nil
	}
	if err != nil {
		return fmt.Errorf("%w (%s)", err, olderFilesFlag)
	}
	return nil
}

func (cr *ConnectRestore) loadManifest(ctx context.Context, m *mapper) error {
	source := joinSource(m.root, common, string(Manifest)+jsonExtn)
	data, err := cr.readSource(ctx, source)
	if isNotFound(err) {
		m.manifestRead = true
		return nil
	}
	if isForbidden(err) {
		// How S3 answers for a missing object to a caller that may not list the bucket
		if there, listErr := cr.sourceListed(ctx, source); listErr == nil && !there {
			m.manifestRead = true
			return nil
		}
	}
	if err != nil {
		return err
	}
	var x manifest
	if err := json.Unmarshal(data, &x); err != nil {
		return fmt.Errorf("could not read the backup's manifest %s: %w", source, err)
	}
	if x.FormatVersion > manifestVersion {
		return fmt.Errorf("the backup's manifest %s is from a newer version of connect-backup (format %d, and this one reads up to %d): "+
			"restore with that version", source, x.FormatVersion, manifestVersion)
	}
	if x.FormatVersion < 1 || x.Types == nil {
		return fmt.Errorf("%s isn't a backup's manifest", source)
	}
	for kind, t := range x.Types {
		if t == nil {
			return fmt.Errorf("the backup's manifest %s has nothing for %s", source, kind)
		}
		for _, o := range t.Objects {
			if o.File != "" && !safeManifestName(o.File) {
				return fmt.Errorf("the backup's manifest %s lists a file of %s outside its folder", source, kind)
			}
		}
	}
	m.manifest, m.manifestRead = &x, true
	return nil
}

// readRefs reads the backed-up object of each of files
func (m *mapper) readRefs(ctx context.Context, element ConnectElement, files []folderFile) ([]objectRef, error) {
	var refs []objectRef
	for _, f := range files {
		data, err := m.read(ctx, f.name)
		if err != nil {
			return nil, err
		}
		// A backup written into a folder an older version used keeps that version's list of the type, such as
		// prompts/prompts.json or quick-connects/quick-connects.json: a JSON array, not an object of the type
		if trimmed := bytes.TrimSpace(data); len(trimmed) > 0 && trimmed[0] == '[' {
			continue
		}
		r, err := backedUpRef(element, data)
		if err != nil {
			err = fmt.Errorf("%s: %w", f.name, err)
			switch element {
			case PhoneNumbers:
				err = hideNumber(f.name, err)
			case EmailAddresses:
				err = hideAddress(f.name, err)
			}
			return nil, err
		}
		r.source, r.written = f.name, f.modified
		refs = append(refs, r)
	}
	return refs, nil
}

// newer reports whether r's file is of a later state of its object than o's: by the times the object says it changed,
// when both do and they differ, else by when the files were written. The later in the list wins a tie.
func (r objectRef) newer(o objectRef) bool {
	if !r.changed.IsZero() && !o.changed.IsZero() && !r.changed.Equal(o.changed) {
		return r.changed.After(o.changed)
	}
	return !r.written.Before(o.written)
}

// newestRefs is refs with the newest file of each object alone, and the others. Hierarchy groups are left as they are:
// groupIndex chooses among theirs, by path too.
func newestRefs(element ConnectElement, refs []objectRef) (newest, others []objectRef) {
	if element == UserHierarchyGroups {
		return refs, nil
	}
	at := map[string]int{}
	for _, r := range refs {
		i, ok := at[r.id]
		switch {
		case !ok:
			at[r.id] = len(newest)
			newest = append(newest, r)
		case r.newer(newest[i]):
			others = append(others, newest[i])
			newest[i] = r
		default:
			others = append(others, r)
		}
	}
	return newest, others
}

// chooseFiles reads the backed-up objects of element to restore or match by, noting in m.older the files passed over.
//
// With a manifest these are the files it lists, and, for an object the backup saw but couldn't write, the newest older
// file with its ID. A listed file that's gone, or has another object in it now, refuses a whole-backup restore; one of one
// object only matches by the rest. In that, stale is the objects only older files have: something the file
// restored names may be one. Without a manifest, or for a type it didn't list in a restore of one object, it's every
// file, the newest of each object.
func (m *mapper) chooseFiles(ctx context.Context, element ConnectElement) (refs, stale []objectRef, err error) {
	folder := joinSource(m.root, string(element))
	files, err := m.files(ctx, folder)
	if err != nil {
		return nil, nil, fmt.Errorf("could not list the backup's %s: %w", element, err)
	}
	var t *manifestType
	if m.manifest != nil {
		t = m.manifest.Types[element]
		if t == nil {
			t = &manifestType{}
		}
		if !t.Listed && m.all && len(files) > 0 {
			return nil, nil, unlistedError([]ConnectElement{element})
		}
	}
	if t == nil || !t.Listed {
		all, err := m.readRefs(ctx, element, files)
		if err != nil {
			return nil, nil, err
		}
		refs, older := newestRefs(element, all)
		m.passOver(element, older)
		return refs, nil, nil
	}

	var listed, others []folderFile
	want := map[string]string{} // each listed file's object
	fileless := map[string]bool{}
	for _, o := range t.Objects {
		if o.File == "" {
			fileless[o.Id] = true
			continue
		}
		want[o.File] = o.Id
		listed = append(listed, folderFile{name: joinSource(folder, o.File)})
	}
	for _, f := range files {
		if _, ok := want[base(f.name)]; !ok {
			others = append(others, f)
		}
	}
	slices.SortFunc(listed, func(a, b folderFile) int { return strings.Compare(a.name, b.name) })
	for _, f := range listed {
		id := want[base(f.name)]
		r, err := m.readRefs(ctx, element, []folderFile{f})
		if isNotFound(err) {
			if !m.all {
				fileless[id] = true
				continue
			}
			if element == Users {
				err = withoutPath(err) // the file is named for the username
			}
			return nil, nil, fmt.Errorf("%w: a file of %s the last backup wrote is missing (backup ID %s): back up again, or restore a "+
				"whole copy of the folder (%s): %w", ErrOlderFiles, element, id, olderFilesFlag, err)
		}
		if err != nil {
			return nil, nil, err
		}
		if len(r) != 1 || r[0].id != id {
			if !m.all {
				fileless[id] = true
				others = append(others, f)
				continue
			}
			return nil, nil, fmt.Errorf("%w: a file of %s has changed since the backup that wrote the manifest finished, with "+
				"another object in it now (backup ID %s): back up again (%s)", ErrOlderFiles, element, id, olderFilesFlag)
		}
		refs = append(refs, r[0])
	}
	if len(fileless) == 0 && m.all {
		m.older[element] = append(m.older[element], others...)
		return refs, nil, nil
	}
	older, err := m.readRefs(ctx, element, others)
	if err != nil {
		return nil, nil, err
	}
	older, passed := newestRefs(element, older)
	for _, r := range older {
		if fileless[r.id] {
			refs = append(refs, r)
			continue
		}
		stale = append(stale, r)
		passed = append(passed, r)
	}
	m.passOver(element, passed)
	for id := range fileless {
		if !slices.ContainsFunc(refs, func(r objectRef) bool { return r.id == id }) {
			m.unwritten[element] = append(m.unwritten[element], id)
		}
	}
	slices.Sort(m.unwritten[element])
	if m.all {
		stale = nil
	}
	return refs, stale, nil
}

// passOver notes the files of refs as passed over
func (m *mapper) passOver(element ConnectElement, refs []objectRef) {
	for _, r := range refs {
		m.older[element] = append(m.older[element], folderFile{r.source, r.written})
	}
}

func kindNames(kinds []ConnectElement) string {
	names := make([]string, 0, len(kinds))
	for _, k := range kinds {
		names = append(names, string(k))
	}
	return strings.Join(names, ", ")
}

func unlistedError(kinds []ConnectElement) error {
	return fmt.Errorf("%w: the last backup couldn't read the whole of %s, so the files there may be of objects deleted since: "+
		"back up again, or if every backup says Connect refuses to list them, delete those files, as the instance may no "+
		"longer have the feature (%s)", ErrOlderFiles, kindNames(kinds), olderFilesFlag)
}

// checkManifest reads the manifest of a whole backup, refuses one that doesn't say enough to go by before anything
// changes, and says which files are passed over
func (cr *ConnectRestore) checkManifest(ctx context.Context, m *mapper) error {
	if err := cr.readManifest(ctx, m); err != nil {
		return err
	}
	if m.manifest == nil && !cr.IncludeOlderFiles {
		if cr.CreateMissing {
			return fmt.Errorf("%w: the backup has no manifest, as an older version of connect-backup made it, so --create-missing could "+
				"make again objects that were deleted: back up again, or see what --dry-run would make with "+
				"--include-older-files, which restores every file", ErrOlderFiles)
		}
		m.say("The backup has no manifest (an older version of connect-backup made it): the newest file of each object is restored, " +
			"objects deleted since included. The next backup writes one.")
	}

	var kinds, unlisted, unread []ConnectElement
	for _, step := range backupSteps {
		if step.element == "" || slices.Contains(kinds, step.element) {
			continue
		}
		kinds = append(kinds, step.element)
		if m.manifest == nil {
			continue
		}
		if t := m.manifest.Types[step.element]; t != nil && t.Listed {
			if err := cr.checkCommonFile(ctx, m, step.element); err != nil {
				return err
			}
			continue
		}
		there, err := cr.hasFiles(ctx, m, step.element)
		if err != nil {
			return err
		}
		if there {
			unlisted = append(unlisted, step.element)
		} else if !cr.leftOut(m, step.element) {
			unread = append(unread, step.element)
		}
	}
	if len(unlisted) > 0 {
		return unlistedError(unlisted)
	}
	if len(unread) > 0 {
		m.say("The last backup didn't read the whole of %s, and has no files of them, so none are restored", kindNames(unread))
	}
	var finished time.Time // when the manifest was written, by the clock its files have
	if m.manifest != nil {
		var err error
		if finished, err = cr.manifestWritten(ctx, m); err != nil {
			return err
		}
		n := 0
		for _, t := range m.manifest.Types {
			for _, o := range t.Objects {
				if o.File != "" {
					n++
				}
			}
		}
		m.logf("manifest: the last backup finished at %s and wrote %d files", m.manifest.Finished, n)
	}

	what, which := "of objects renamed or deleted since", "not the last backup's (the object was renamed or deleted since)"
	if m.manifest == nil {
		what, which = "each of an object with a newer one", "an older file of an object with a newer one"
	}
	total, named, later := 0, 0, 0
	for _, kind := range kinds {
		if _, ok := backupRefFields[kind]; !ok {
			continue
		}
		if _, err := m.sourceIndex(ctx, kind); err != nil {
			return err
		}
		older := m.older[kind]
		total += len(older)
		private := slices.Contains([]ConnectElement{Users, PhoneNumbers, EmailAddresses}, kind)
		for _, f := range older {
			why := which
			if !finished.IsZero() && f.modified.After(finished) {
				later++
				why = "written after the last whole backup finished"
			} else if kind == Prompts && base(f.name) == "prompts.json" || kind == QuickConnects && base(f.name) == "quick-connects.json" {
				why = "not the last backup's (an older version's list, or renamed or deleted since)"
			}
			if !private {
				m.logf("%s/%s: passed over, %s", kind, base(f.name), why)
				named++
			}
		}
		if private && len(older) > 0 {
			// Their files are named for usernames, numbers and addresses
			m.logf("%s/: %d files passed over", kind, len(older))
		}
		if ids := m.unwritten[kind]; len(ids) > 0 {
			m.say("The last backup saw %d of %s it couldn't back up, and no older file has them, so they aren't restored: %s",
				len(ids), kind, strings.Join(ids, ", "))
		}
	}
	if later > 0 {
		m.say("Warning: %d files are newer than the last whole backup, which finished at %s, and aren't restored: a backup was stopped, "+
			"one flow was backed up alone, an older version backed up here, or the files were copied. Back up again to restore what's "+
			"in them (%s)", later, m.manifest.Finished, olderFilesFlag)
	}
	if total -= later; total > 0 && !cr.DryRun {
		hint := ""
		if named > 0 {
			hint = " (--dry-run names them, but for users', phone numbers' and email addresses')"
		}
		if m.manifest != nil {
			hint += ". The last backup finished at " + m.manifest.Finished
		}
		m.say("Passed over %d older files, %s%s", total, what, hint)
	}
	return nil
}

// leftOut reports whether a whole-backup restore leaves element out, as the instance isn't the backup's own
func (cr *ConnectRestore) leftOut(m *mapper, element ConnectElement) bool {
	return sameInstanceOnly[element] && (m.source.id == "" || !m.sameInstance())
}

// checkCommonFile refuses a backup whose manifest lists the file in common/ of element, which it hasn't
func (cr *ConnectRestore) checkCommonFile(ctx context.Context, m *mapper, element ConnectElement) error {
	if _, ok := backupRefFields[element]; ok || !m.hasCommon(element) || cr.leftOut(m, element) {
		return nil // chooseFiles checks the files of a type with a folder
	}
	there, err := cr.hasFiles(ctx, m, element)
	if err != nil || there {
		return err
	}
	return fmt.Errorf("%w: %s/%s.json, which the last backup wrote, is missing: back up again, or restore a whole copy of the "+
		"folder (%s)", ErrOlderFiles, common, element, olderFilesFlag)
}

// manifestWritten is when the manifest's file was written: by the same clock as the other files', which Finished, the
// backing-up machine's, may not be. It's zero if the store doesn't say.
func (cr *ConnectRestore) manifestWritten(ctx context.Context, m *mapper) (time.Time, error) {
	files, err := cr.listBackup(ctx, joinSource(m.root, common))
	if err != nil {
		return time.Time{}, fmt.Errorf("could not list the backup's %s: %w", common, err)
	}
	for _, f := range files {
		if base(f.name) == base(manifestFile) {
			return f.modified, nil
		}
	}
	return time.Time{}, nil
}

// hasFiles reports whether the backup has any file of element for a whole-backup restore to read
func (cr *ConnectRestore) hasFiles(ctx context.Context, m *mapper, element ConnectElement) (bool, error) {
	if _, ok := backupRefFields[element]; ok {
		files, err := m.files(ctx, joinSource(m.root, string(element)))
		if err != nil {
			return false, fmt.Errorf("could not list the backup's %s: %w", element, err)
		}
		return len(files) > 0, nil
	}
	if cr.leftOut(m, element) {
		return false, nil
	}
	_, err := cr.readSource(ctx, joinSource(m.root, common, string(element)+jsonExtn))
	if isNotFound(err) {
		return false, nil
	}
	return err == nil, err
}

// hasCommon reports whether the last backup has the type element, kept in a single file in common/: a file from before
// the instance lost what it's for is passed over
func (m *mapper) hasCommon(element ConnectElement) bool {
	if m.manifest == nil {
		return true
	}
	t := m.manifest.Types[element]
	return t != nil && len(t.Objects) > 0
}

// changedTime is when a backed-up object says it was last changed, zero when it doesn't. members are the object's.
func changedTime(members map[string]json.RawMessage) time.Time {
	for _, k := range []string{"LastModifiedTime", "LastUpdatedTime", "ModifiedTimestamp"} {
		var t time.Time
		var seconds json.Number
		if json.Unmarshal(members[k], &seconds) == nil && decodeBackup([]byte(seconds), &t) == nil {
			return t
		}
	}
	return time.Time{}
}

// listBackup lists the backup files (.json) in a backup folder, sorted: none when it isn't there
func (cr *ConnectRestore) listBackup(ctx context.Context, folder string) ([]folderFile, error) {
	var files []folderFile
	if bucket, key, ok := s3Object(folder); ok {
		prefix, _ := cleanS3Key(key + "/")
		p := s3.NewListObjectsV2Paginator(cr.s3API(), &s3.ListObjectsV2Input{
			Bucket: aws.String(bucket), Prefix: aws.String(prefix), Delimiter: aws.String("/"),
		})
		for p.HasMorePages() {
			page, err := p.NextPage(ctx)
			if err != nil {
				return nil, err
			}
			for _, o := range page.Contents {
				if k := aws.ToString(o.Key); strings.HasSuffix(k, jsonExtn) {
					files = append(files, folderFile{"s3://" + bucket + "/" + k, aws.ToTime(o.LastModified)})
				}
			}
		}
	} else {
		entries, err := os.ReadDir(folder)
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), jsonExtn) {
				continue
			}
			info, err := e.Info()
			if err != nil {
				return nil, err
			}
			files = append(files, folderFile{filepath.Join(folder, e.Name()), info.ModTime()})
		}
	}
	slices.SortFunc(files, func(a, b folderFile) int { return strings.Compare(a.name, b.name) })
	return files, nil
}
