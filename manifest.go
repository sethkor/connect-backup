package connect_backup

// The backup's manifest: what the last backup into a folder saw (https://github.com/sethkor/connect-backup/issues/269).
// A backup never deletes a file, so a folder backed up into again keeps the files of objects renamed or deleted since.
// The manifest says which files are the last backup's, for a restore to go by (manifest_restore.go).

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/aws/smithy-go"

	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// manifestFile is the manifest's file in a backup
const manifestFile = common + "/manifest.json"

// manifestVersion is the newest FormatVersion this version writes and reads. Raise it only for a change that an older
// version reading the manifest would get wrong.
const manifestVersion = 1

// manifest is common/manifest.json: for each type, the objects the last backup saw
type manifest struct {
	FormatVersion int
	Finished      string // when, in UTC (RFC 3339)
	Types         map[ConnectElement]*manifestType
}

// manifestType is one type's objects. Listed is set once Connect's list of them was read to the end: without it,
// Objects may lack some.
type manifestType struct {
	Listed  bool
	Objects []manifestObject
}

// manifestObject is one object the backup saw, by the ID it's matched by (backupRefFields), and the name of the file it
// was written to, in its type's folder. An object that couldn't be read or written has no File: an older backup's file
// may still hold it. One of a type kept in a single file in common/ has only a File.
type manifestObject struct {
	Id   string `json:",omitempty"`
	File string `json:",omitempty"`
	// Audio is the name of a prompt's audio file, beside File: an earlier one, with another extension, may be there too
	Audio string `json:",omitempty"`
}

// manifestRecorder gathers an instance's manifest while it's backed up, one item after another. A nil one records
// nothing: a backup to stdout, or of one flow.
type manifestRecorder struct {
	types map[ConnectElement]*manifestType
	// current is the object of each type being backed up, for gone
	current map[ConnectElement]string
}

func newManifestRecorder() *manifestRecorder {
	return &manifestRecorder{types: map[ConnectElement]*manifestType{}, current: map[ConnectElement]string{}}
}

func (r *manifestRecorder) of(kind ConnectElement) *manifestType {
	if r.types[kind] == nil {
		r.types[kind] = &manifestType{Objects: []manifestObject{}}
	}
	return r.types[kind]
}

// saw records that Connect listed an object, which is backed up next
func (r *manifestRecorder) saw(kind ConnectElement, id string) {
	if r == nil || id == "" {
		return
	}
	r.current[kind] = id
	t := r.of(kind)
	if !slices.ContainsFunc(t.Objects, func(o manifestObject) bool { return o.Id == id }) {
		t.Objects = append(t.Objects, manifestObject{Id: id})
	}
}

// gone takes out the object of kind being backed up: it was deleted since it was listed, or has nothing to back up
func (r *manifestRecorder) gone(kind ConnectElement) {
	if r == nil || r.types[kind] == nil {
		return
	}
	id := r.current[kind]
	r.types[kind].Objects = slices.DeleteFunc(r.types[kind].Objects, func(o manifestObject) bool { return o.Id == id })
}

// listed records that Connect's list of kind was read to the end
func (r *manifestRecorder) listed(kind ConnectElement) {
	if r != nil {
		r.of(kind).Listed = true
	}
}

// wrote records a file written: folder and name as buildPrefix gives them, data what's in it. Files that restore
// neither matches nor reads by the folder (a routing profile's queues, raw flows) aren't recorded.
func (r *manifestRecorder) wrote(prefix, separator string, data []byte) {
	if r == nil {
		return
	}
	folder, file, ok := strings.Cut(prefix, separator)
	if !ok {
		return
	}
	if folder == common {
		t := r.of(ConnectElement(strings.TrimSuffix(file, jsonExtn)))
		t.Listed, t.Objects = true, []manifestObject{{File: file}}
		return
	}
	kind := ConnectElement(folder)
	if _, ok := backupRefFields[kind]; !ok {
		return
	}
	ref, err := backedUpRef(kind, data)
	if err != nil {
		return // seen but with no file: a restore looks for its ID
	}
	t := r.of(kind)
	for i, o := range t.Objects {
		if o.File == file {
			t.Objects[i].File = "" // written over
		}
	}
	i := slices.IndexFunc(t.Objects, func(o manifestObject) bool { return o.Id == ref.id })
	if i < 0 {
		t.Objects = append(t.Objects, manifestObject{Id: ref.id})
		i = len(t.Objects) - 1
	}
	t.Objects[i].File = file
}

// audio records the audio file of the prompt being backed up, written or there already
func (r *manifestRecorder) audio(file string) {
	if r == nil {
		return
	}
	t := r.of(Prompts)
	for i, o := range t.Objects {
		if o.Id == r.current[Prompts] {
			t.Objects[i].Audio = file
		}
	}
}

// kept records that a file was left as it was (errKept). In common/ it's the last backup's file of the same thing; in a
// type's folder it may be another object's, so the object stays with no file.
func (r *manifestRecorder) kept(prefix, separator string) {
	if r != nil && strings.HasPrefix(prefix, common+separator) {
		r.wrote(prefix, separator, nil)
	}
}

// manifest is what's recorded, finished now
func (r *manifestRecorder) manifest() manifest {
	for _, t := range r.types {
		slices.SortFunc(t.Objects, func(a, b manifestObject) int { return strings.Compare(a.Id, b.Id) })
	}
	return manifest{FormatVersion: manifestVersion, Finished: now().UTC().Format(time.RFC3339), Types: r.types}
}

// now is the time, which tests replace
var now = time.Now

// notFound reports whether Connect says an object isn't there, rather than only not published (expected)
func notFound(err error) bool {
	var apiErr smithy.APIError
	return errors.As(err, &apiErr) && apiErr.ErrorCode() == (&types.ResourceNotFoundException{}).ErrorCode()
}

// saw records in the manifest an object Connect listed. Call it as the object's backup starts: a describe that then
// finds nothing takes it out again (describeFailed).
func (cb ConnectBackup) saw(kind ConnectElement, id *string) {
	if id != nil {
		cb.seen.saw(kind, *id)
	}
}

// listed records in the manifest that kind's list was read to the end, or, when err isn't nil, reports that it wasn't:
// what says what failed
func (cb ConnectBackup) listed(kind ConnectElement, err error, what string) error {
	if err != nil {
		return cb.done(kind, wrapf(err, "%s", what))
	}
	cb.seen.listed(kind)
	return nil
}

// record readies the manifest, for a writer whose files a later restore reads
func (cb *ConnectBackup) record() {
	if w, ok := cb.TheWriter.(interface{ setManifest(*manifestRecorder) }); ok {
		cb.seen = newManifestRecorder()
		w.setManifest(cb.seen)
	}
}

// writeManifest writes the manifest, last. A backup that was stopped writes none: the last whole one still says what's
// in the folder.
func (cb ConnectBackup) writeManifest(stopped bool) error {
	if cb.seen == nil || stopped {
		return nil
	}
	m := cb.seen.manifest()
	w := cb.TheWriter.(interface{ setManifest(*manifestRecorder) })
	w.setManifest(nil)
	if err := cb.TheWriter.write(m); err != nil {
		return cb.done(Manifest, wrapf(err, "write the manifest"))
	}
	return nil // not one of the instance's items, so it isn't counted
}

// safeManifestName reports whether file names a file in the folder it's listed for, and nowhere else
func safeManifestName(file string) bool {
	return file == filepath.Base(file) && !strings.ContainsAny(file, `/\`) && file != "." && file != ".." &&
		strings.HasSuffix(file, jsonExtn)
}
