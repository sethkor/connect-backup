package connect_backup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
)

// setNow fixes the time a manifest says its backup finished
func setNow(t *testing.T, at time.Time) {
	now = func() time.Time { return at }
	t.Cleanup(func() { now = time.Now })
}

// backupInto backs up fake into root's folder, giving that of the instance and the backup's error
func backupInto(t *testing.T, root string, fake *fakeConnect) (string, error) {
	t.Helper()
	cb := ConnectBackup{Svc: fake, TheWriter: &FileWriter{BasePath: root},
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)}}
	return filepath.Join(root, testInstanceID), cb.Backup(context.Background())
}

func readTestManifest(t *testing.T, root string) manifest {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(manifestFile)))
	if err != nil {
		t.Fatal(err)
	}
	var m manifest
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// editManifest changes the manifest of the backup folder root
func editManifest(t *testing.T, root string, edit func(*manifest)) {
	t.Helper()
	m := readTestManifest(t, root)
	edit(&m)
	data, err := encodeBackup(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(manifestFile)), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// staleFile puts beside element's file a second one of the object, under the name renamed, changed at the time given
func staleFile(t *testing.T, root string, element ConnectElement, name, renamed string, at time.Time, edits ...string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, string(element), name+jsonExtn))
	if err != nil {
		t.Fatal(err)
	}
	changed := strings.NewReplacer(append([]string{`"Name":"` + name + `"`, `"Name":"` + renamed + `"`}, edits...)...).Replace(string(data))
	if changed == string(data) {
		t.Fatalf("%s/%s wasn't changed", element, name)
	}
	file := filepath.Join(root, string(element), renamed+jsonExtn)
	if err := os.WriteFile(file, []byte(changed), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(file, at, at); err != nil {
		t.Fatal(err)
	}
	return file
}

// TestManifestFailures checks what the manifest says of a type whose list failed, an object whose describe did, and one
// deleted since it was listed
func TestManifestFailures(t *testing.T) {
	root, err := backupInto(t, t.TempDir(), &fakeConnect{errs: map[string]error{
		"ListUsers": errors.New("boom"), "DescribeQueue": errors.New("boom"), "DescribePrompt": &types.ResourceNotFoundException{},
	}})
	if err == nil {
		t.Fatal("Backup() gave no error")
	}
	m := readTestManifest(t, root)
	if u := m.Types[Users]; u != nil && u.Listed {
		t.Errorf("users: listed, though the list failed")
	}
	if q := m.Types[Queues]; q == nil || !q.Listed || len(q.Objects) != 1 || q.Objects[0] != (manifestObject{Id: testQueueID}) {
		t.Errorf("queues: %+v, want the queue by ID, with no file", q)
	}
	if p := m.Types[Prompts]; p == nil || !p.Listed || len(p.Objects) != 0 {
		t.Errorf("prompts: %+v, want none: the prompt was deleted", p)
	}
}

// TestManifestStopped checks a backup that's stopped leaves the last one's manifest
func TestManifestStopped(t *testing.T) {
	dir := t.TempDir()
	setNow(t, time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	root, err := backupInto(t, dir, &fakeConnect{})
	if err != nil {
		t.Fatal(err)
	}
	setNow(t, time.Date(2026, 2, 2, 3, 4, 5, 0, time.UTC))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cb := ConnectBackup{Svc: &fakeConnect{}, TheWriter: &FileWriter{BasePath: dir}, tally: newTally()}
	_ = cb.backupOneInstance(ctx, aws.String(testInstanceID))
	if got := readTestManifest(t, root).Finished; got != "2026-01-02T03:04:05Z" {
		t.Errorf("the manifest is the stopped backup's, finished %s", got)
	}
}

// TestRestoreBackupPassesOverStale checks a restore of a whole backup leaves alone the file an object had before it was
// renamed, and a deleted object's, whatever their names and times: without the manifest the one whose name sorts last won
// (https://github.com/sethkor/connect-backup/issues/264)
func TestRestoreBackupPassesOverStale(t *testing.T) {
	root := goldenEdited(t, nil)
	later := time.Now().Add(time.Hour)
	staleFile(t, root, Queues, "example-queue", "z-old-queue", later)
	const deletedID = "00000000-0000-0000-0000-0000000000ee"
	staleFile(t, root, Queues, "example-queue", "z-deleted-queue", later, testQueueID, deletedID)

	restore := func(edit func(*ConnectRestore)) (*fakeTarget, error) {
		target := targetFrom(t, notRestorable...)
		target.objects[HoursOfOperation] = targetChildHours()
		cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: root,
			ConnectSvc: target, CreateMissing: true}
		if edit != nil {
			edit(&cr)
		}
		return target, cr.RestoreBackup(context.Background())
	}
	queues := func(target *fakeTarget) (names []string) {
		for _, w := range target.writes {
			if q, ok := w.(*connect.CreateQueueInput); ok {
				names = append(names, aws.ToString(q.Name))
			}
		}
		return names
	}

	target, err := restore(nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := queues(target); !slices.Equal(got, []string{"example-queue"}) {
		t.Errorf("made queues %q, want example-queue alone", got)
	}

	// With the flag, every file counts: the newest of the renamed queue's, and the deleted queue's
	target, err = restore(func(cr *ConnectRestore) { cr.IncludeOlderFiles = true })
	if err != nil {
		t.Fatal(err)
	}
	got := queues(target)
	slices.Sort(got)
	if !slices.Equal(got, []string{"z-deleted-queue", "z-old-queue"}) {
		t.Errorf("with IncludeOlderFiles, made queues %q, want z-deleted-queue and z-old-queue", got)
	}

	// The dry run names each file passed over
	var out bytes.Buffer
	if _, err = restore(func(cr *ConnectRestore) { cr.DryRun, cr.Out = true, &out }); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"manifest: the last backup finished at 2026-01-02T03:04:05Z",
		"queues/z-old-queue.json: passed over", "queues/z-deleted-queue.json: passed over"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the dry run doesn't say %q", want)
		}
	}
}

// TestRestoreBackupUnwritten checks an object the last backup saw but couldn't write is restored from its newest older
// file, and one no file has is only named
func TestRestoreBackupUnwritten(t *testing.T) {
	const missingID = "00000000-0000-0000-0000-0000000000ef"
	root := goldenEdited(t, nil)
	staleFile(t, root, Queues, "example-queue", "a-older-queue", time.Now().Add(-time.Hour))
	editManifest(t, root, func(m *manifest) {
		m.Types[Queues].Objects = []manifestObject{{Id: testQueueID}, {Id: missingID}}
	})
	target := targetFrom(t, append(slices.Clone(restorable), notRestorable...)...)
	var out bytes.Buffer
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: root,
		ConnectSvc: target, DryRun: true, Out: &out}
	if err := cr.RestoreBackup(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"queues/a-older-queue.json: passed over", missingID} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the dry run doesn't say %q", want)
		}
	}
	if strings.Contains(out.String(), "queues/example-queue.json: passed over") {
		t.Error("the queue's newest file was passed over")
	}
	cr.all = true // Source is the backup's folder
	m := cr.mapper(nil)
	x, err := m.sourceIndex(context.Background(), Queues)
	if err != nil {
		t.Fatal(err)
	}
	if len(x.list) != 1 || base(x.list[0].source) != "example-queue.json" {
		t.Errorf("queues to restore %+v, want the one, from its newest file", x.list)
	}
}

// TestRestoreBackupManifestRefusals checks a backup the manifest can't vouch for is refused before anything changes, and
// restored with IncludeOlderFiles
func TestRestoreBackupManifestRefusals(t *testing.T) {
	for _, tt := range []struct {
		name, want string
		older      bool // ErrOlderFiles
		create     bool
		edit       func(t *testing.T, root string)
	}{
		{name: "type not listed", want: "queues", older: true, edit: func(t *testing.T, root string) {
			editManifest(t, root, func(m *manifest) { m.Types[Queues].Listed = false })
		}},
		{name: "type not in it", want: string(DefaultVocabularies), older: true, edit: func(t *testing.T, root string) {
			editManifest(t, root, func(m *manifest) { delete(m.Types, DefaultVocabularies) })
		}},
		{name: "listed file in common missing", want: "authentication-profiles.json", older: true, edit: func(t *testing.T, root string) {
			if err := os.Remove(filepath.Join(root, common, "authentication-profiles.json")); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "another object in the file", want: "changed since", older: true, edit: func(t *testing.T, root string) {
			editManifest(t, root, func(m *manifest) { m.Types[Queues].Objects[0].Id = testUserID })
		}},
		{name: "newer format", want: "newer version", edit: func(t *testing.T, root string) {
			editManifest(t, root, func(m *manifest) { m.FormatVersion++ })
		}},
		{name: "file outside its folder", want: "outside its folder", edit: func(t *testing.T, root string) {
			editManifest(t, root, func(m *manifest) { m.Types[Queues].Objects[0].File = "../flows/example-flow.json" })
		}},
		{name: "none, with CreateMissing", want: "no manifest", older: true, create: true, edit: func(t *testing.T, root string) {
			if err := os.Remove(filepath.Join(root, filepath.FromSlash(manifestFile))); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := goldenEdited(t, nil)
			tt.edit(t, root)
			target := targetFrom(t, append(slices.Clone(restorable), notRestorable...)...)
			cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: root,
				ConnectSvc: target, CreateMissing: tt.create}
			err := cr.RestoreBackup(context.Background())
			if err == nil || !strings.Contains(err.Error(), tt.want) || errors.Is(err, ErrOlderFiles) != tt.older {
				t.Errorf("RestoreBackup() = %v, want an error with %q, ErrOlderFiles %v", err, tt.want, tt.older)
			}
			if len(target.writes) != 0 {
				t.Errorf("changed the instance: %q", target.writeNames())
			}
			cr.IncludeOlderFiles = true
			if err := cr.RestoreBackup(context.Background()); err != nil {
				t.Errorf("with IncludeOlderFiles: %v", err)
			}
		})
	}

	t.Run("listed file missing", func(t *testing.T) {
		root := goldenEdited(t, nil)
		if err := os.Remove(filepath.Join(root, string(Queues), "example-queue.json")); err != nil {
			t.Fatal(err)
		}
		cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: root,
			ConnectSvc: targetFrom(t, append(slices.Clone(restorable), notRestorable...)...)}
		if err := cr.RestoreBackup(context.Background()); !errors.Is(err, ErrOlderFiles) {
			t.Errorf("RestoreBackup() = %v, want ErrOlderFiles", err)
		}
	})

	t.Run("none, without CreateMissing", func(t *testing.T) {
		root := goldenEdited(t, nil)
		if err := os.Remove(filepath.Join(root, filepath.FromSlash(manifestFile))); err != nil {
			t.Fatal(err)
		}
		cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: root,
			ConnectSvc: targetFrom(t, append(slices.Clone(restorable), notRestorable...)...)}
		logged := captureLog(t)
		if err := cr.RestoreBackup(context.Background()); err != nil || !strings.Contains(logged.String(), "The backup has no manifest") {
			t.Errorf("RestoreBackup() = %v, want a restore with a warning", err)
		}
	})
}

// TestRestoreOneMatchesByManifest checks a restore of one file matches what it names by the current objects' names, not a
// stale file's, and still finds an object only an older file has
func TestRestoreOneMatchesByManifest(t *testing.T) {
	root := goldenEdited(t, nil)
	staleFile(t, root, Queues, "example-queue", "z-old-queue", time.Now().Add(time.Hour))
	const deletedID = "00000000-0000-0000-0000-0000000000ee"
	staleFile(t, root, Queues, "example-queue", "a-deleted-queue", time.Now(), testQueueID, deletedID)
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), Element: RoutingProfiles,
		Source: filepath.Join(root, string(RoutingProfiles), "example-routing-profile.json"), ConnectSvc: targetFrom(t)}
	m := cr.mapper(nil)
	x, err := m.sourceIndex(context.Background(), Queues)
	if err != nil {
		t.Fatal(err)
	}
	if got := x.byID[testQueueID].name; got != "example-queue" {
		t.Errorf("the queue's name is %q, want example-queue", got)
	}
	if got := x.byID[deletedID].name; got != "a-deleted-queue" {
		t.Errorf("the deleted queue's name is %q, want a-deleted-queue", got)
	}
	if len(x.list) != 1 {
		t.Errorf("%d queues to restore, want 1", len(x.list))
	}
}

// TestRestoreOneWithoutItsManifest checks a restore of one file, which only matches by the manifest, goes on when a file it
// lists is gone or has another object in it, and when it can't be read
func TestRestoreOneWithoutItsManifest(t *testing.T) {
	for name, edit := range map[string]func(t *testing.T, root string){
		"a listed file gone": func(t *testing.T, root string) {
			editManifest(t, root, func(m *manifest) {
				m.Types[Queues].Objects = append(m.Types[Queues].Objects, manifestObject{Id: testUserID, File: "gone.json"})
			})
		},
		"another object in it": func(t *testing.T, root string) {
			editManifest(t, root, func(m *manifest) { m.Types[Queues].Objects[0].Id = testUserID })
		},
		"newer": func(t *testing.T, root string) { editManifest(t, root, func(m *manifest) { m.FormatVersion++ }) },
		"not JSON": func(t *testing.T, root string) {
			if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(manifestFile)), []byte("{"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			root := goldenEdited(t, nil)
			edit(t, root)
			cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), Element: RoutingProfiles, ConnectSvc: targetFrom(t),
				Source: filepath.Join(root, string(RoutingProfiles), "example-routing-profile.json")}
			x, err := cr.mapper(nil).sourceIndex(context.Background(), Queues)
			if err != nil {
				t.Fatal(err)
			}
			if got := x.byID[testQueueID].name; got != "example-queue" {
				t.Errorf("the queue's name is %q, want example-queue", got)
			}
		})
	}
}

// TestRestoreBackupMissingUserFile checks the refusal for a user's file that's gone names the user by ID, not username
func TestRestoreBackupMissingUserFile(t *testing.T) {
	root := goldenEdited(t, nil)
	if err := os.Remove(filepath.Join(root, string(Users), "example.user.json")); err != nil {
		t.Fatal(err)
	}
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: root,
		ConnectSvc: targetFrom(t, append(slices.Clone(restorable), notRestorable...)...)}
	err := cr.RestoreBackup(context.Background())
	if !errors.Is(err, ErrOlderFiles) || !strings.Contains(err.Error(), testUserID) || strings.Contains(err.Error(), "example.user") {
		t.Errorf("RestoreBackup() = %v, want ErrOlderFiles naming the user by ID alone", err)
	}
}

// TestManifestS3 checks a backup to S3 writes the manifest a backup to a folder does, and a backup of one flow leaves it
func TestManifestS3(t *testing.T) {
	setNow(t, time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	s3Fake := newFakeS3()
	cb := ConnectBackup{Svc: &fakeConnect{}, ConnectInstance: types.Instance{Id: aws.String(testInstanceID)}, RawFlow: true,
		TheWriter: &S3Writer{Destination: url.URL{Scheme: "s3", Host: testBucket, Path: "/prefix"}, S3Client: s3Fake}}
	if err := cb.Backup(context.Background()); err != nil {
		t.Fatal(err)
	}
	key := testBucket + "\x00prefix/" + testInstanceID + "/" + manifestFile
	var got manifest
	if err := json.Unmarshal(s3Fake.objects[key], &got); err != nil {
		t.Fatal(err)
	}
	if want := readTestManifest(t, goldenBackup); !reflect.DeepEqual(got, want) {
		t.Errorf("manifest %+v, want the golden backup's %+v", got, want)
	}

	before := s3Fake.objects[key]
	setNow(t, time.Date(2026, 2, 2, 3, 4, 5, 0, time.UTC))
	if err := cb.BackupFlowByName(context.Background(), "example-flow"); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(s3Fake.objects[key], before) {
		t.Error("a backup of one flow changed the manifest")
	}
}

// TestManifestNamesOneFile checks that of two objects whose names are one file on the disk, only the last written keeps it
func TestManifestNamesOneFile(t *testing.T) {
	for _, one := range []bool{true, false} {
		r := newManifestRecorder()
		r.sameFile = func(a, b string) bool { return one }
		r.saw(Queues, "a")
		r.saw(Queues, "b")
		r.wrote("queues/Sales.json", "/", []byte(`{"Queue":{"QueueId":"a","Name":"Sales"}}`))
		r.wrote("queues/sales.json", "/", []byte(`{"Queue":{"QueueId":"b","Name":"sales"}}`))
		want := []manifestObject{{Id: "a", File: "Sales.json"}, {Id: "b", File: "sales.json"}}
		if one {
			want[0].File = ""
		}
		if got := r.manifest().Types[Queues].Objects; !slices.Equal(got, want) {
			t.Errorf("one file %v: %+v, want %+v", one, got, want)
		}
	}
}

// TestManifestRefusedList checks a type Connect refuses to list, with an answer it could give for another reason too, isn't
// recorded as listed, so an earlier backup's files of it aren't passed over
func TestManifestRefusedList(t *testing.T) {
	root, _ := backupInto(t, t.TempDir(), &fakeConnect{errs: map[string]error{"ListMetrics": &types.InvalidRequestException{}}})
	if m := readTestManifest(t, root).Types[Metrics]; m != nil && m.Listed {
		t.Error("custom metrics: listed, though Connect refused the list")
	}
}

// TestRestoreBackupLaterFiles checks files written since the last whole backup are said to be newer, not of deleted
// objects, and when that backup finished is given
func TestRestoreBackupLaterFiles(t *testing.T) {
	root := goldenEdited(t, nil)
	staleFile(t, root, Queues, "example-queue", "z-older-queue", time.Now().Add(-time.Hour))
	restore := func() string {
		logged := captureLog(t)
		cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: root,
			ConnectSvc: targetFrom(t, append(slices.Clone(restorable), notRestorable...)...)}
		if err := cr.RestoreBackup(context.Background()); err != nil {
			t.Fatal(err)
		}
		return logged.String()
	}
	got := restore()
	if !strings.Contains(got, "Passed over 1 older files") || !strings.Contains(got, "2026-01-02T03:04:05Z") ||
		strings.Contains(got, "newer than the last whole backup") {
		t.Errorf("with an older file, log:\n%s", got)
	}
	staleFile(t, root, Queues, "example-queue", "z-newer-queue", time.Now().Add(time.Hour))
	if got = restore(); !strings.Contains(got, "1 files are newer than the last whole backup") ||
		!strings.Contains(got, "Passed over 1 older files") {
		t.Errorf("with a newer file too, log:\n%s", got)
	}
}

// TestRestoreBackupUnreadType checks a type the last backup couldn't list, and has no files of, is named
func TestRestoreBackupUnreadType(t *testing.T) {
	root := goldenEdited(t, nil)
	if err := os.RemoveAll(filepath.Join(root, string(Rules))); err != nil {
		t.Fatal(err)
	}
	editManifest(t, root, func(m *manifest) { delete(m.Types, Rules) })
	logged := captureLog(t)
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: root,
		ConnectSvc: targetFrom(t, append(slices.Clone(restorable), notRestorable...)...)}
	if err := cr.RestoreBackup(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logged.String(), "didn't read the whole of rules, and has no files") {
		t.Errorf("the log doesn't name the rules:\n%s", logged)
	}
}

// TestManifestDeletingVocabulary checks a vocabulary being deleted isn't recorded, whether the list or the describe says
// so, and one in another state is, for a restore to find in an older file
func TestManifestDeletingVocabulary(t *testing.T) {
	for state, want := range map[types.VocabularyState]int{types.VocabularyStateDeleteInProgress: 0, types.VocabularyStateCreationInProgress: 1} {
		for _, listed := range []bool{true, false} {
			cb := ConnectBackup{Svc: &fakeConnect{editVocabulary: func(o *connect.DescribeVocabularyOutput) { o.Vocabulary.State = state }},
				ConnectInstance: types.Instance{Id: aws.String(testInstanceID)}, TheWriter: &FileWriter{BasePath: t.TempDir()}, tally: newTally(),
				seen: newManifestRecorder()}
			summary := types.VocabularySummary{Id: aws.String(testVocabularyID), Name: aws.String("example-vocabulary"),
				State: types.VocabularyStateActive}
			if listed {
				summary.State = state
			}
			if err := cb.backupVocabulary(context.Background(), summary); err != nil {
				t.Fatal(err)
			}
			if got := cb.seen.manifest().Types[Vocabularies].Objects; len(got) != want {
				t.Errorf("%s, in the list %v: recorded %+v, want %d", state, listed, got, want)
			}
		}
	}
}

// TestManifestKeptFile checks an item whose older file is kept, one of its lists having failed, is recorded with no file,
// and restored from that one
func TestManifestKeptFile(t *testing.T) {
	dir := t.TempDir()
	if _, err := backupInto(t, dir, &fakeConnect{}); err != nil {
		t.Fatal(err)
	}
	root, err := backupInto(t, dir, &fakeConnect{errs: map[string]error{"ListQueueQuickConnects": errors.New("boom")}})
	if err == nil {
		t.Fatal("Backup() gave no error")
	}
	if got := readTestManifest(t, root).Types[Queues].Objects; len(got) != 1 || got[0] != (manifestObject{Id: testQueueID}) {
		t.Errorf("queues: %+v, want the queue by ID, with no file", got)
	}
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: root, ConnectSvc: &fakeConnect{}, all: true}
	x, err := cr.mapper(nil).sourceIndex(context.Background(), Queues)
	if err != nil {
		t.Fatal(err)
	}
	if len(x.list) != 1 || base(x.list[0].source) != "example-queue.json" {
		t.Errorf("queues to restore %+v, want the one kept", x.list)
	}
}

// missingForbiddenS3 answers for a missing object as S3 does to a caller that may not list the bucket, though the list goes
type missingForbiddenS3 struct{ *fakeS3 }

func (f missingForbiddenS3) GetObject(ctx context.Context, in *s3.GetObjectInput, o ...func(*s3.Options)) (*s3.GetObjectOutput, error) {
	out, err := f.fakeS3.GetObject(ctx, in, o...)
	if err != nil {
		return nil, &smithy.GenericAPIError{Code: "AccessDenied", Message: "fake: denied"}
	}
	return out, nil
}

// TestLoadManifestForbidden checks a denied read of a manifest the bucket doesn't list is of a backup without one
func TestLoadManifestForbidden(t *testing.T) {
	s3Fake := newFakeS3()
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: "s3://" + testBucket + "/" + testInstanceID, all: true,
		ConnectSvc: &fakeConnect{}, S3Svc: missingForbiddenS3{s3Fake}}
	m := cr.mapper(nil)
	if err := cr.loadManifest(context.Background(), m); err != nil || m.manifest != nil || !m.manifestRead {
		t.Errorf("loadManifest() = %v, manifest %v, want none", err, m.manifest)
	}
}
