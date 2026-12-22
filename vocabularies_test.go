package connect_backup

import (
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
