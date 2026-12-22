package connect_backup

import (
	"context"
	"errors"
	"fmt"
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

// goldenPredefinedAttribute is the golden backup's file for the predefined attribute named name
func goldenPredefinedAttribute(name string) string {
	return filepath.Join(goldenBackup, string(PredefinedAttributes), name+jsonExtn)
}

// TestRestorePredefinedAttributeIntoAnotherInstance restores an attribute over the one of its name in another
// instance, and refuses, naming --create, when there's none there
func TestRestorePredefinedAttributeIntoAnotherInstance(t *testing.T) {
	target := targetFrom(t, PredefinedAttributes)
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: goldenPredefinedAttribute("example-language"),
		Element: PredefinedAttributes, ConnectSvc: target}
	if err := cr.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if names := target.writeNames(); !slices.Equal(names, []string{"UpdatePredefinedAttribute"}) {
		t.Fatalf("calls %q, want the attribute updated", names)
	}
	in := target.writes[0].(*connect.UpdatePredefinedAttributeInput)
	values, ok := in.Values.(*types.PredefinedAttributeValuesMemberStringList)
	if aws.ToString(in.Name) != "example-language" || !ok || !slices.Equal(values.Value, []string{"English", "French"}) ||
		in.AttributeConfiguration == nil || !in.AttributeConfiguration.EnableValueValidationOnAssociation {
		t.Errorf("update %s, want the backed-up values and configuration", describeCalls([]any{in}))
	}

	empty := targetFrom(t)
	cr = ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: goldenPredefinedAttribute("example-language"),
		Element: PredefinedAttributes, ConnectSvc: empty}
	if err := cr.Restore(context.Background()); !errors.Is(err, ErrUnmapped) || !strings.Contains(err.Error(), "--create") {
		t.Errorf("Restore() = %v, want ErrUnmapped naming --create", err)
	}
	if len(empty.writes) != 0 {
		t.Errorf("changed the instance: %q", empty.writeNames())
	}
}

// TestRestorePredefinedAttributeSkipsReadOnly leaves a read-only attribute, and one of Connect's own ("connect:…",
// whose values Connect refuses from customers), alone, in place and with --create
func TestRestorePredefinedAttributeSkipsReadOnly(t *testing.T) {
	dir := t.TempDir()
	readOnly := filepath.Join(dir, "read-only.json")
	if err := os.WriteFile(readOnly, []byte(`{"AttributeConfiguration":{"EnableValueValidationOnAssociation":false,`+
		`"IsReadOnly":true},"Name":"read-only","Values":{"StringList":["a"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	connects := filepath.Join(dir, "connect%3ALanguage.json")
	if err := os.WriteFile(connects, []byte(`{"Name":"connect:Language","Values":{"StringList":["connect:English"]}}`),
		0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ file, newName string }{{readOnly, ""}, {readOnly, "example-copy"}, {connects, ""},
		{connects, "example-copy"}} {
		file, newName := c.file, c.newName
		dst := &fakeConnect{}
		cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: file,
			Element: PredefinedAttributes, NewName: newName, ConnectSvc: dst}
		if err := cr.Restore(context.Background()); err != nil {
			t.Errorf("%q: %v", newName, err)
		}
		if len(dst.calls) != 0 {
			t.Errorf("%q: calls %s, want none", newName, describeCalls(dst.calls))
		}
	}
}

// TestRestorePredefinedAttributeUpdateFails reports a failed update, naming the attribute
func TestRestorePredefinedAttributeUpdateFails(t *testing.T) {
	dst := &fakeConnect{errs: map[string]error{"UpdatePredefinedAttribute": errBoom}}
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: goldenPredefinedAttribute("example-skill"),
		Element: PredefinedAttributes, ConnectSvc: dst}
	err := cr.Restore(context.Background())
	if !errors.Is(err, errBoom) || !strings.Contains(err.Error(), "example-skill") {
		t.Errorf("Restore() = %v, want the update's failure, naming the attribute", err)
	}
}

// restoreUserFile restores the golden user, with its proficiencies replaced by proficiencies (nil: none in the file,
// as an older version wrote it), into dst
func restoreUserFile(t *testing.T, dst *fakeConnect, proficiencies []types.UserProficiency, newName string) error {
	t.Helper()
	return restoreUserBackup(t, dst, func(b *userBackup) { b.Proficiencies = proficiencies }, newName)
}

// restoreUserBackup restores the golden user, changed by change, into dst
func restoreUserBackup(t *testing.T, dst *fakeConnect, change func(*userBackup), newName string) error {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(goldenBackup, string(Users), "example.user"+jsonExtn))
	if err != nil {
		t.Fatal(err)
	}
	var b userBackup
	if err := decodeBackup(data, &b); err != nil {
		t.Fatal(err)
	}
	change(&b)
	data, err = encodeBackup(b)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "example.user"+jsonExtn)
	if err := os.WriteFile(file, data, 0o600); err != nil {
		t.Fatal(err)
	}
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: file, Element: Users,
		NewName: newName, ConnectSvc: dst}
	return cr.Restore(context.Background())
}

// TestRestoreUserProficiencies associates the backed-up proficiencies the user hasn't and updates the level of those it
// has; a file without Proficiencies leaves them alone, and a failed list stops before any proficiency changes
func TestRestoreUserProficiencies(t *testing.T) {
	has := testUserProficiencyPages()[0][0]
	missing := types.UserProficiency{AttributeName: aws.String("example-skill"), AttributeValue: aws.String("sales"),
		Level: aws.Float32(1)}
	backed := []types.UserProficiency{has, missing}

	dst := &fakeConnect{userProficiencyPages: [][]types.UserProficiency{{has}}}
	if err := restoreUserFile(t, dst, backed, ""); err != nil {
		t.Fatal(err)
	}
	var associated, updated []types.UserProficiency
	for _, c := range dst.calls {
		switch in := c.(type) {
		case *connect.AssociateUserProficienciesInput:
			associated = append(associated, in.UserProficiencies...)
		case *connect.UpdateUserProficienciesInput:
			updated = append(updated, in.UserProficiencies...)
		}
	}
	if !reflect.DeepEqual(associated, []types.UserProficiency{missing}) ||
		!reflect.DeepEqual(updated, []types.UserProficiency{has}) {
		t.Errorf("associated %s, updated %s; want the missing one associated and the other updated",
			dump(reflect.ValueOf(associated)), dump(reflect.ValueOf(updated)))
	}

	for _, profs := range [][]types.UserProficiency{nil, {}} {
		dst = &fakeConnect{}
		if err := restoreUserFile(t, dst, profs, ""); err != nil {
			t.Fatal(err)
		}
		for _, c := range dst.calls {
			switch c.(type) {
			case *connect.AssociateUserProficienciesInput, *connect.UpdateUserProficienciesInput:
				t.Errorf("proficiencies %v: %s, want none changed", profs, describeCalls([]any{c}))
			}
		}
	}

	// Listed before anything changes: a failed list leaves the user as it was
	dst = &fakeConnect{errs: map[string]error{"ListUserProficiencies": errBoom}}
	if err := restoreUserFile(t, dst, backed, ""); !errors.Is(err, errBoom) {
		t.Errorf("Restore() = %v, want the list's failure", err)
	}
	if len(dst.calls) != 0 {
		t.Errorf("changed the user after a failed proficiency list: %s", describeCalls(dst.calls))
	}
}

// TestRestoreUserTagsFail returns the in-place restore's tag failure, naming the user
func TestRestoreUserTagsFail(t *testing.T) {
	dst := &fakeConnect{errs: map[string]error{"TagResource": errBoom}}
	err := restoreUserBackup(t, dst, func(b *userBackup) {
		b.Arn = aws.String("arn:aws:connect:us-east-1:000000000000:instance/" + testInstanceID + "/agent/" +
			aws.ToString(b.Id))
		b.Tags = map[string]string{"team": "example"}
	}, "")
	if !errors.Is(err, errBoom) || !strings.Contains(err.Error(), "user ") {
		t.Errorf("Restore() = %v, want TagResource's error naming the user", err)
	}
}

// TestRestoreUserProficienciesChunked sends more proficiencies than one call takes in several calls
func TestRestoreUserProficienciesChunked(t *testing.T) {
	var many []types.UserProficiency
	for i := 0; i < maxUserProficiencies+1; i++ {
		many = append(many, types.UserProficiency{AttributeName: aws.String("example-skill"),
			AttributeValue: aws.String(fmt.Sprintf("value-%d", i)), Level: aws.Float32(1)})
	}
	dst := &fakeConnect{userProficiencyPages: [][]types.UserProficiency{{}}}
	if err := restoreUserFile(t, dst, many, ""); err != nil {
		t.Fatal(err)
	}
	var sizes []int
	for _, c := range dst.calls {
		if in, ok := c.(*connect.AssociateUserProficienciesInput); ok {
			sizes = append(sizes, len(in.UserProficiencies))
		}
	}
	if !slices.Equal(sizes, []int{maxUserProficiencies, 1}) {
		t.Errorf("associated in calls of %v, want [%d 1]", sizes, maxUserProficiencies)
	}
}

// TestRestoreUserProficienciesCreate gives a new user every backed-up proficiency, with no list (it has none), and a
// failure says the user was made
func TestRestoreUserProficienciesCreate(t *testing.T) {
	dst := &fakeConnect{errs: map[string]error{"AssociateUserProficiencies": errBoom}}
	err := restoreUserFile(t, dst, joinPages(testUserProficiencyPages()), "example-copy")
	if !errors.Is(err, errBoom) || !strings.Contains(err.Error(), testNewUserID) {
		t.Errorf("Restore() = %v, want the failure, naming the user made", err)
	}
}
