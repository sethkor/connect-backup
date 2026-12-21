package connect_backup

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// backupFake backs the fake instance up into a new folder with a fresh tally, returning the folder and the backup
func backupFake(t *testing.T, fake *fakeConnect) (string, ConnectBackup, error) {
	t.Helper()
	out := t.TempDir()
	cb := ConnectBackup{
		Svc:             fake,
		TheWriter:       &FileWriter{BasePath: out},
		RawFlow:         true,
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
		tally:           newTally(),
	}
	return out, cb, cb.Backup(context.Background())
}

// TestBackupPredefinedAttributesReadBack reads back each predefined attribute's file: its values, which Connect gives
// as a union, are held as a list of strings and read back as one
func TestBackupPredefinedAttributesReadBack(t *testing.T) {
	out, _, err := backupFake(t, &fakeConnect{})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range testPredefinedAttributes() {
		t.Run(aws.ToString(want.Name), func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join(out, testInstanceID, string(PredefinedAttributes),
				aws.ToString(want.Name)+jsonExtn))
			if err != nil {
				t.Fatal(err)
			}
			var got predefinedAttributeBackup
			if err := decodeBackup(data, &got); err != nil {
				t.Fatal(err)
			}
			if aws.ToString(got.Name) != aws.ToString(want.Name) || got.Values == nil ||
				!slices.Equal(got.Values.StringList, want.Values.(*types.PredefinedAttributeValuesMemberStringList).Value) ||
				!slices.Equal(got.Purposes, want.Purposes) ||
				!reflect.DeepEqual(got.AttributeConfiguration, want.AttributeConfiguration) {
				t.Errorf("predefined attribute read back\ngot:  %s\nwant: %s", dump(reflect.ValueOf(got)),
					dump(reflect.ValueOf(want)))
			}
		})
	}
}

// TestBackupPredefinedAttributeFails checks a describe that answers without an attribute, or with values of a kind
// this version doesn't know, fails each attribute, counted as failed and written nowhere, and the backup goes on
func TestBackupPredefinedAttributeFails(t *testing.T) {
	for name, tt := range map[string]struct {
		fake *fakeConnect
		want string
	}{
		"no attribute": {&fakeConnect{noPredefinedAttribute: true}, "Connect returned no predefined attribute"},
		"unknown values": {&fakeConnect{predefinedAttributeValues: &types.UnknownUnionMember{Tag: "Numbers"}},
			"values of a kind this version can't back up"},
	} {
		t.Run(name, func(t *testing.T) {
			out, cb, err := backupFake(t, tt.fake)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Backup() = %v, want an error saying %q", err, tt.want)
			}
			if n := len(testPredefinedAttributes()); cb.tally.failed[PredefinedAttributes] != n {
				t.Errorf("predefined attributes: %d failed, want %d", cb.tally.failed[PredefinedAttributes], n)
			}
			if got, want := listFiles(t, out), goldenWithout(t, "predefined-attributes/"); !slices.Equal(got, want) {
				t.Errorf("files written\ngot:  %q\nwant: %q", got, want)
			}
		})
	}
}

// TestBackupPredefinedAttributeDeleted checks attributes gone between being listed and described are skipped, not
// failed: the backup succeeds without them
func TestBackupPredefinedAttributeDeleted(t *testing.T) {
	out, cb, err := backupFake(t, failing("DescribePredefinedAttribute",
		&types.ResourceNotFoundException{Message: aws.String("the resource was not found")}))
	if err != nil {
		t.Fatalf("Backup() = %v, want nil: the attributes are skipped", err)
	}
	if n := len(testPredefinedAttributes()); cb.tally.skipped[PredefinedAttributes] != n ||
		cb.tally.failed[PredefinedAttributes] != 0 {
		t.Errorf("predefined attributes: %d skipped, %d failed, want %d and 0",
			cb.tally.skipped[PredefinedAttributes], cb.tally.failed[PredefinedAttributes], n)
	}
	if got, want := listFiles(t, out), goldenWithout(t, "predefined-attributes/"); !slices.Equal(got, want) {
		t.Errorf("files written\ngot:  %q\nwant: %q", got, want)
	}
}

// TestBackupUserProficienciesUnknown checks a user whose proficiencies can't be listed is still written, without
// Proficiencies (so its restore leaves them alone), and counted as failed, the error naming the user by ID only
func TestBackupUserProficienciesUnknown(t *testing.T) {
	out, cb, err := backupFake(t, failing("ListUserProficiencies", errBoom))
	if err == nil || !strings.Contains(err.Error(), testUserID) {
		t.Fatalf("Backup() = %v, want the failure, naming the user's ID", err)
	}
	if strings.Contains(err.Error(), aws.ToString(testUser().Username)) {
		t.Errorf("error %q names the username", err)
	}
	if cb.tally.failed[Users] != 1 || cb.tally.written[Users] != 0 {
		t.Errorf("users: %d failed, %d written, want 1 and 0", cb.tally.failed[Users], cb.tally.written[Users])
	}
	data, err := os.ReadFile(filepath.Join(out, testInstanceID, string(Users), aws.ToString(testUser().Username)+jsonExtn))
	if err != nil {
		t.Fatal(err)
	}
	var got userBackup
	if err := decodeBackup(data, &got); err != nil {
		t.Fatal(err)
	}
	if got.Proficiencies != nil || !reflect.DeepEqual(got.User, testUser()) {
		t.Errorf("user written\ngot:  %s\nwant the user without Proficiencies", data)
	}
}

// TestBackupUserWithoutProficiencies checks a user with none is written with "Proficiencies":[], so a restore can tell
// it from a file that has no proficiencies backed up
func TestBackupUserWithoutProficiencies(t *testing.T) {
	out, _, err := backupFake(t, &fakeConnect{userProficiencyPages: [][]types.UserProficiency{{}}})
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(out, testInstanceID, string(Users), aws.ToString(testUser().Username)+jsonExtn))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"Proficiencies":[]`) {
		t.Errorf("user written without an empty Proficiencies list: %s", data)
	}
	// An older version's file, without Proficiencies, still reads as a user
	var u types.User
	if err := decodeBackup(data, &u); err != nil || aws.ToString(u.Id) != testUserID {
		t.Errorf("read as types.User: %v, %s", err, aws.ToString(u.Id))
	}
}
