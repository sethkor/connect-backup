package connect_backup

import (
	"context"
	"errors"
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
)

// TestBackupVocabulariesReadBack reads back each ACTIVE vocabulary's file, content (tabs and newlines) and tags
// included, and the defaults' file, from every page of each list. The vocabularies in any other state are counted as
// skipped and written nowhere (TestBackupGolden has every file).
func TestBackupVocabulariesReadBack(t *testing.T) {
	out, cb, err := backupFake(t, &fakeConnect{})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range testVocabularies() {
		data, err := os.ReadFile(filepath.Join(out, testInstanceID, string(Vocabularies), aws.ToString(want.Name)+jsonExtn))
		if err != nil {
			t.Fatal(err)
		}
		var got types.Vocabulary
		if err := decodeBackup(data, &got); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("vocabulary read back\ngot:  %s\nwant: %s", dump(reflect.ValueOf(got)), dump(reflect.ValueOf(want)))
		}
	}
	if got, want := cb.tally.skipped[Vocabularies], len(testInactiveVocabularies()); got != want {
		t.Errorf("%d vocabularies skipped, want %d: those that aren't ACTIVE", got, want)
	}

	data, err := os.ReadFile(filepath.Join(out, testInstanceID, common, string(DefaultVocabularies)+jsonExtn))
	if err != nil {
		t.Fatal(err)
	}
	var defaults []types.DefaultVocabulary
	if err := decodeBackup(data, &defaults); err != nil {
		t.Fatal(err)
	}
	if want := slices.Concat(testDefaultVocabularyPages()...); !reflect.DeepEqual(defaults, want) {
		t.Errorf("default vocabularies read back\ngot:  %s\nwant: %s", dump(reflect.ValueOf(defaults)),
			dump(reflect.ValueOf(want)))
	}
}

// TestBackupVocabularyDescribe checks what a describe that doesn't give an ACTIVE vocabulary with content does: one
// deleted since it was listed is skipped, and an answer with nothing to restore is a failure. Neither is written.
func TestBackupVocabularyDescribe(t *testing.T) {
	n := len(testVocabularies())
	for name, tt := range map[string]struct {
		fake            *fakeConnect
		wantErr         string
		skipped, failed int
	}{
		"gone": {failing("DescribeVocabulary", &types.ResourceNotFoundException{Message: aws.String("not found")}),
			"", n, 0},
		"being deleted": {&fakeConnect{editVocabulary: func(o *connect.DescribeVocabularyOutput) {
			o.Vocabulary.State = types.VocabularyStateDeleteInProgress
		}}, "", n, 0},
		"no vocabulary": {&fakeConnect{editVocabulary: func(o *connect.DescribeVocabularyOutput) {
			o.Vocabulary = nil
		}}, "Connect returned no vocabulary", 0, n},
		"no content": {&fakeConnect{editVocabulary: func(o *connect.DescribeVocabularyOutput) {
			o.Vocabulary.Content = nil
		}}, "Connect returned no content", 0, n},
	} {
		t.Run(name, func(t *testing.T) {
			out, cb, err := backupFake(t, tt.fake)
			if tt.wantErr == "" && err != nil {
				t.Fatalf("Backup() = %v, want nil", err)
			}
			if tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Fatalf("Backup() = %v, want an error saying %q", err, tt.wantErr)
			}
			if got, want := cb.tally.skipped[Vocabularies], tt.skipped+len(testInactiveVocabularies()); got != want {
				t.Errorf("%d vocabularies skipped, want %d", got, want)
			}
			if got := cb.tally.failed[Vocabularies]; got != tt.failed {
				t.Errorf("%d vocabularies failed, want %d", got, tt.failed)
			}
			if got, want := listFiles(t, out), goldenWithout(t, "vocabularies/"); !slices.Equal(got, want) {
				t.Errorf("files written\ngot:  %q\nwant: %q", got, want)
			}
		})
	}
}

// vocabularyFile and defaultVocabulariesFile are the golden backup's en-AU vocabulary (with a tag) and its defaults
var (
	vocabularyFile          = filepath.Join(goldenBackup, string(Vocabularies), "example-vocabulary.json")
	defaultVocabulariesFile = filepath.Join(goldenBackup, common, string(DefaultVocabularies)+jsonExtn)
)

// noSleep is a wait that takes no time, and counts itself in n
func noSleep(n *int) func(context.Context, time.Duration) error {
	return func(ctx context.Context, _ time.Duration) error {
		*n++
		return ctx.Err()
	}
}

// TestRestoreVocabularyInPlace checks a vocabulary the instance has: the same language and content (line ends aside)
// changes only its tags; anything else is refused, saying what to do, and changes nothing
func TestRestoreVocabularyInPlace(t *testing.T) {
	for name, tt := range map[string]struct {
		edit    func(*types.Vocabulary)
		wantErr string
	}{
		"same": {func(*types.Vocabulary) {}, ""},
		"other line ends": {func(v *types.Vocabulary) {
			v.Content = aws.String(strings.TrimSuffix(strings.ReplaceAll(*v.Content, "\n", "\r\n"), "\r\n"))
		}, ""},
		"other content": {func(v *types.Vocabulary) {
			v.Content = aws.String(*v.Content + "Another\t\t\tAnother\n")
		}, "its content isn't the same), and Connect can't change a vocabulary: delete it there"},
		"other language": {func(v *types.Vocabulary) {
			v.LanguageCode = types.VocabularyLanguageCodeEnGb
		}, "its language is en-GB, the backup's en-AU"},
		"failed": {func(v *types.Vocabulary) {
			v.State, v.FailureReason = types.VocabularyStateCreationFailed, aws.String("example failure reason")
		}, "example failure reason"},
		"being deleted": {func(v *types.Vocabulary) {
			v.State = types.VocabularyStateDeleteInProgress
		}, "restore it again once it's gone"},
	} {
		// --create with the name it has is the same check: a restore run again doesn't make it twice
		for _, newName := range []string{"", "example-vocabulary"} {
			t.Run(name+"/"+newName, func(t *testing.T) {
				fake := &fakeConnect{editVocabulary: func(o *connect.DescribeVocabularyOutput) { tt.edit(o.Vocabulary) }}
				cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Element: Vocabularies,
					Source: vocabularyFile, NewName: newName, ConnectSvc: fake}
				err := cr.Restore(context.Background())
				if tt.wantErr != "" {
					if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
						t.Errorf("Restore() = %v, want an error saying %q", err, tt.wantErr)
					}
					checkCalls(t, name, fake.calls, nil)
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				checkCalls(t, name, fake.calls, []interface{}{&connect.TagResourceInput{
					ResourceArn: aws.String(testInstanceArn + "/vocabulary/" + testVocabularyID),
					Tags:        map[string]string{"team": "example"}}})
			})
		}
	}
}

// describingFake answers the nth DescribeVocabulary (from 1) with describe's answer
type describingFake struct {
	*fakeConnect
	n        int
	describe func(n int) (types.VocabularyState, error)
}

func (f *describingFake) DescribeVocabulary(_ context.Context, in *connect.DescribeVocabularyInput, _ ...func(*connect.Options)) (*connect.DescribeVocabularyOutput, error) {
	f.n++
	state, err := f.describe(f.n)
	if err != nil {
		return nil, err
	}
	v := testVocabulary(aws.ToString(in.VocabularyId), "example-copy", types.VocabularyLanguageCodeEnAu, state)
	if state == types.VocabularyStateCreationFailed {
		v.FailureReason = aws.String("example failure reason")
	}
	return &connect.DescribeVocabularyOutput{Vocabulary: &v}, nil
}

// TestRestoreVocabularyWaits checks a vocabulary --create makes is waited for until it's ACTIVE, and that the wait
// ends, saying why, when Connect can't make it, when it takes too long and when the restore is stopped
func TestRestoreVocabularyWaits(t *testing.T) {
	const making = types.VocabularyStateCreationInProgress
	gone := &types.ResourceNotFoundException{Message: aws.String("not found")}
	looks := int(vocabularyWait / vocabularyPoll)
	for name, tt := range map[string]struct {
		describe func(n int) (types.VocabularyState, error)
		sleeps   int
		wantErr  string
	}{
		"made": {func(n int) (types.VocabularyState, error) {
			if n < 3 {
				return making, nil
			}
			return types.VocabularyStateActive, nil
		}, 2, ""},
		"not there to describe at first": {func(n int) (types.VocabularyState, error) {
			if n < 2 {
				return "", gone
			}
			return types.VocabularyStateActive, nil
		}, 1, ""},
		"failed": {func(n int) (types.VocabularyState, error) {
			if n < 2 {
				return making, nil
			}
			return types.VocabularyStateCreationFailed, nil
		}, 1, "example failure reason"},
		"deleted meanwhile": {func(n int) (types.VocabularyState, error) {
			if n < 2 {
				return making, nil
			}
			return "", gone
		}, 1, "not found"},
		"too long":    {func(int) (types.VocabularyState, error) { return making, nil }, looks, "still being made"},
		"never there": {func(int) (types.VocabularyState, error) { return "", gone }, looks, "not found"},
	} {
		t.Run(name, func(t *testing.T) {
			sleeps := 0
			fake := &describingFake{fakeConnect: &fakeConnect{}, describe: tt.describe}
			cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Element: Vocabularies,
				Source: vocabularyFile, NewName: "example-copy", ConnectSvc: fake, sleep: noSleep(&sleeps)}
			err := cr.Restore(context.Background())
			if tt.wantErr == "" && err != nil {
				t.Fatal(err)
			}
			if tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Errorf("Restore() = %v, want an error saying %q", err, tt.wantErr)
			}
			if sleeps != tt.sleeps {
				t.Errorf("waited %d times, want %d", sleeps, tt.sleeps)
			}
			if len(fake.calls) != 1 {
				t.Errorf("calls %s, want one CreateVocabulary", describeCalls(fake.calls))
			}
		})
	}

	// The real wait ends at once when the restore is stopped
	ctx, cancel := context.WithCancel(context.Background())
	fake := &describingFake{fakeConnect: &fakeConnect{}, describe: func(int) (types.VocabularyState, error) {
		cancel()
		return making, nil
	}}
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Element: Vocabularies, Source: vocabularyFile,
		NewName: "example-copy", ConnectSvc: fake}
	if err := cr.Restore(ctx); !errors.Is(err, context.Canceled) || fake.n != 1 {
		t.Errorf("stopped: Restore() = %v after %d looks, want context.Canceled after 1", err, fake.n)
	}
}

// TestRestoreVocabularyBeingMade restores over a vocabulary Connect is still making, whose content it doesn't give yet:
// the restore waits and then compares it, and a dry run does neither
func TestRestoreVocabularyBeingMade(t *testing.T) {
	tagged := []interface{}{&connect.TagResourceInput{ResourceArn: aws.String(testInstanceArn + "/vocabulary/" + testVocabularyID),
		Tags: map[string]string{"team": "example"}}}
	for name, tt := range map[string]struct {
		content string // once it's ACTIVE
		dryRun  bool
		sleeps  int
		want    []interface{}
		wantErr string
	}{
		"same content":  {testVocabularyContent, false, 1, tagged, ""},
		"other content": {"Phrase\nOther\n", false, 1, nil, "its content isn't the same"},
		"dry run":       {testVocabularyContent, true, 0, nil, ""},
	} {
		t.Run(name, func(t *testing.T) {
			sleeps := 0
			var out strings.Builder
			// ACTIVE once the restore has waited
			fake := &fakeConnect{editVocabulary: func(o *connect.DescribeVocabularyOutput) {
				o.Vocabulary.Content = aws.String(tt.content)
				if sleeps == 0 {
					o.Vocabulary.State, o.Vocabulary.Content = types.VocabularyStateCreationInProgress, nil
				}
			}}
			cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Element: Vocabularies, Source: vocabularyFile,
				ConnectSvc: fake, DryRun: tt.dryRun, Out: &out, sleep: noSleep(&sleeps)}
			err := cr.Restore(context.Background())
			if tt.wantErr == "" && err != nil {
				t.Fatal(err)
			}
			if tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Errorf("Restore() = %v, want an error saying %q", err, tt.wantErr)
			}
			if sleeps != tt.sleeps {
				t.Errorf("waited %d times, want %d", sleeps, tt.sleeps)
			}
			checkCalls(t, name, fake.calls, tt.want)
		})
	}
}

// TestRestoreBackupWaitsForVocabulariesLast checks a whole-backup restore starts making the vocabularies the instance
// lacks without waiting, and waits for them only once the rest is restored
func TestRestoreBackupWaitsForVocabulariesLast(t *testing.T) {
	target := targetFrom(t, slices.DeleteFunc(append(slices.Clone(restorable), notRestorable...),
		func(e ConnectElement) bool { return e == Vocabularies })...)
	var before []string // the changes made when the first wait starts
	target.editVocabulary = func(v *types.Vocabulary) {
		if before == nil {
			v.State = types.VocabularyStateCreationInProgress
		}
	}
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: goldenBackup, CreateMissing: true,
		ConnectSvc: target, sleep: func(context.Context, time.Duration) error {
			before = target.writeNames()
			return nil
		}}
	if err := cr.RestoreBackup(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(strings.Join(before, " "), "CreateVocabulary"); n != 2 ||
		!slices.Contains(before, "UpdateContactFlowContent") || slices.Contains(before, "AssociateDefaultVocabulary") {
		t.Errorf("before the first wait: %q, want both vocabularies made and all but the defaults restored", before)
	}
	if names := target.writeNames(); names[len(names)-1] != "AssociateDefaultVocabulary" {
		t.Errorf("writes %q, want the defaults last", names)
	}
}

// TestRestoreVocabularyMissing refuses to restore in place a vocabulary the instance hasn't, saying how to make it
func TestRestoreVocabularyMissing(t *testing.T) {
	target := &fakeTarget{objects: map[ConnectElement][]objectRef{}}
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Element: Vocabularies, Source: vocabularyFile,
		ConnectSvc: target}
	err := cr.Restore(context.Background())
	if !errors.Is(err, ErrUnmapped) || !strings.Contains(err.Error(), `--create "example-vocabulary"`) {
		t.Errorf("Restore() = %v, want ErrUnmapped saying to use --create", err)
	}
	if len(target.writes) != 0 {
		t.Errorf("changed the instance: %q", target.writeNames())
	}
}

// TestRestoreVocabularyReadsOnlyItsFile checks a vocabulary made again since the backup, under a new ID, is matched by
// its name without reading the backup's other files, which the role may not be allowed to list
func TestRestoreVocabularyReadsOnlyItsFile(t *testing.T) {
	data, err := os.ReadFile(vocabularyFile)
	if err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(t.TempDir(), string(Vocabularies))
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(folder, filepath.Base(vocabularyFile))
	for name, content := range map[string][]byte{source: data, filepath.Join(folder, "unreadable.json"): []byte("not JSON")} {
		if err := os.WriteFile(name, content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Element: Vocabularies, Source: source,
		ConnectSvc: targetFrom(t, Vocabularies)}
	if err := cr.Restore(context.Background()); err != nil {
		t.Errorf("Restore() = %v, want nil", err)
	}
}

// TestRestoreDefaultVocabularies sets, in another instance, only the default that differs, to the vocabulary of the
// same name there, leaves the default of a language the backup hasn't, and changes nothing when a vocabulary is missing
func TestRestoreDefaultVocabularies(t *testing.T) {
	restore := func(target *fakeTarget) error {
		cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Element: DefaultVocabularies,
			Source: defaultVocabulariesFile, ConnectSvc: target}
		return cr.Restore(context.Background())
	}
	target := targetFrom(t, Vocabularies)
	target.defaultVocabularies = []types.DefaultVocabulary{
		{LanguageCode: types.VocabularyLanguageCodeEnAu, VocabularyId: aws.String("other"), VocabularyName: aws.String("other")},
		{LanguageCode: types.VocabularyLanguageCodeFrFr, VocabularyId: aws.String(targetID(testOtherVocabularyID)),
			VocabularyName: aws.String("example-french-vocabulary")},
		{LanguageCode: types.VocabularyLanguageCodeDeDe, VocabularyId: aws.String("german"), VocabularyName: aws.String("german")},
	}
	if err := restore(target); err != nil {
		t.Fatal(err)
	}
	checkCalls(t, "defaults", target.writes, []interface{}{&connect.AssociateDefaultVocabularyInput{
		InstanceId: aws.String(targetInstanceID), LanguageCode: types.VocabularyLanguageCodeEnAu,
		VocabularyId: aws.String(targetID(testVocabularyID))}})

	missing := targetFrom(t, Vocabularies)
	missing.objects[Vocabularies] = slices.DeleteFunc(missing.objects[Vocabularies], func(r objectRef) bool {
		return r.own == "example-vocabulary"
	})
	if err := restore(missing); !errors.Is(err, ErrUnmapped) || !strings.Contains(err.Error(), `"example-vocabulary"`) {
		t.Errorf("Restore() = %v, want ErrUnmapped naming the vocabulary", err)
	}
	checkCalls(t, "a vocabulary missing", missing.writes, nil)
}

// TestRestoreBackupSkipsVocabulary checks a whole-backup restore goes on past a vocabulary it can't restore, sets the
// defaults it can and ends with ErrSkipped naming what it couldn't, and that stopping it isn't a skip
func TestRestoreBackupSkipsVocabulary(t *testing.T) {
	var withoutVocabularies []ConnectElement
	for _, e := range append(slices.Clone(restorable), notRestorable...) {
		if e != Vocabularies {
			withoutVocabularies = append(withoutVocabularies, e)
		}
	}
	differs := targetFrom(t, append(slices.Clone(restorable), notRestorable...)...)
	differs.editVocabulary = func(v *types.Vocabulary) {
		if aws.ToString(v.Name) == "example-vocabulary" {
			v.Content = aws.String("Phrase\nOther\n")
		}
	}
	refused := targetFrom(t, withoutVocabularies...)
	refused.createVocabularyErr = &types.ServiceQuotaExceededException{Message: aws.String("example quota")}
	failed := targetFrom(t, withoutVocabularies...)
	failed.editVocabulary = func(v *types.Vocabulary) {
		if aws.ToString(v.Name) == "example-vocabulary" {
			v.State, v.FailureReason = types.VocabularyStateCreationFailed, aws.String("example failure reason")
		}
	}
	for name, tt := range map[string]struct {
		target   *fakeTarget
		wantErr  string
		defaults int
	}{
		// A default is matched by name, so it's set though its vocabulary's content differs
		"differs":         {differs, "differs from the backup's", 2},
		"Connect refuses": {refused, "example quota", 0},
		"creation fails":  {failed, "example failure reason", 2},
	} {
		t.Run(name, func(t *testing.T) {
			sleeps := 0
			cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: goldenBackup, CreateMissing: true,
				ConnectSvc: tt.target, sleep: noSleep(&sleeps)}
			err := cr.RestoreBackup(context.Background())
			if !errors.Is(err, ErrSkipped) || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("RestoreBackup() = %v, want ErrSkipped saying %q", err, tt.wantErr)
			}
			names := tt.target.writeNames()
			if !slices.Contains(names, "UpdateContactFlowContent") {
				t.Errorf("the rest wasn't restored: %q", names)
			}
			if sleeps != 0 {
				t.Errorf("waited %d times for vocabularies that aren't being made", sleeps)
			}
			if n := strings.Count(strings.Join(names, " "), "AssociateDefaultVocabulary"); n != tt.defaults {
				t.Errorf("%d defaults set, want %d: %q", n, tt.defaults, names)
			}
		})
	}

	stopped := targetFrom(t, withoutVocabularies...)
	stopped.editVocabulary = func(v *types.Vocabulary) { v.State = types.VocabularyStateCreationInProgress }
	ctx, cancel := context.WithCancel(context.Background())
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: goldenBackup, CreateMissing: true,
		ConnectSvc: stopped, sleep: func(ctx context.Context, _ time.Duration) error {
			cancel()
			return ctx.Err()
		}}
	if err := cr.RestoreBackup(ctx); !errors.Is(err, context.Canceled) || errors.Is(err, ErrSkipped) {
		t.Errorf("stopped: RestoreBackup() = %v, want context.Canceled", err)
	}
}
