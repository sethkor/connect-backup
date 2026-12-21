package connect_backup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// writeSource writes body to a file in a new folder and returns its path
func writeSource(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "source.json")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestRestoreUserHierarchyRefuses checks a hierarchy restore refuses a file it can't restore from, and --create for the
// structure, before any Connect call (https://github.com/sethkor/connect-backup/issues/110)
func TestRestoreUserHierarchyRefuses(t *testing.T) {
	const group = `{"Id":"` + testGroupID + `","Name":"example-group","LevelId":"1"}`
	const structure = `{"LevelOne":{"Id":"` + testLevelID + `","Name":"example-level"}}`
	tests := []struct {
		name, body string
		element    ConnectElement
		newName    string
		want       string
	}{
		{"a group file as the structure", group, UserHierarchyStructure, "", "no hierarchy levels"},
		{"a structure with no levels", `{}`, UserHierarchyStructure, "", "no hierarchy levels"},
		{"a structure with a gap", `{"LevelOne":{"Name":"a"},"LevelThree":{"Name":"c"}}`, UserHierarchyStructure, "",
			"has level 3 but not level 2"},
		{"a level with no name", `{"LevelOne":{"Id":"x"}}`, UserHierarchyStructure, "", "level 1 has no Name"},
		{"--create for the structure", structure, UserHierarchyStructure, "example-copy", "--create doesn't apply"},
		{"the structure file as a group", structure, UserHierarchyGroups, "", "no Id, Name and LevelId"},
		{"a flow file as a group", `{"Id":"` + testFlowID + `","Name":"example-flow","Content":"{}"}`,
			UserHierarchyGroups, "", "no Id, Name and LevelId"},
		{"a group with no path, with --create", group, UserHierarchyGroups, "example-copy",
			"doesn't hold the group"},
		{"a group whose parent is missing from the path, with --create",
			`{"Id":"g","Name":"n","LevelId":"2","HierarchyPath":{"LevelTwo":{"Id":"g"}}}`, UserHierarchyGroups, "example-copy",
			"no parent group at level 1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := &fakeConnect{}
			cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: writeSource(t, tt.body),
				Element: tt.element, NewName: tt.newName, ConnectSvc: fake}
			err := cr.Restore(context.Background())
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Restore() = %v, want an error containing %q", err, tt.want)
			}
			if len(fake.calls) != 0 {
				t.Errorf("calls = %v, want none", fake.calls)
			}
		})
	}
}

// TestRestoreUserHierarchyGroupTopLevel checks --create makes a top-level group with no parent
func TestRestoreUserHierarchyGroupTopLevel(t *testing.T) {
	fake := &fakeConnect{}
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Element: UserHierarchyGroups,
		NewName: "example-copy", ConnectSvc: fake, Source: writeSource(t, `{"Id":"`+testGroupID+
			`","Name":"example-group","LevelId":"1","HierarchyPath":{"LevelOne":{"Id":"`+testGroupID+`"}}}`)}
	if err := cr.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(fake.calls) != 1 {
		t.Fatalf("calls = %v, want one CreateUserHierarchyGroup", fake.calls)
	}
	in, ok := fake.calls[0].(*connect.CreateUserHierarchyGroupInput)
	if !ok || in.ParentGroupId != nil || aws.ToString(in.Name) != "example-copy" {
		t.Errorf("call %#v, want CreateUserHierarchyGroup of example-copy with no parent", fake.calls[0])
	}
}

// TestRestoreUserHierarchyErrors checks a failed Connect call is returned, wrapped
func TestRestoreUserHierarchyErrors(t *testing.T) {
	group := `{"Id":"` + testGroupID + `","Name":"example-group","LevelId":"1","HierarchyPath":{"LevelOne":{"Id":"` + testGroupID + `"}}}`
	tests := []struct {
		method, body string
		element      ConnectElement
		newName      string
	}{
		{"UpdateUserHierarchyStructure", `{"LevelOne":{"Name":"a"}}`, UserHierarchyStructure, ""},
		{"UpdateUserHierarchyGroupName", group, UserHierarchyGroups, ""},
		{"CreateUserHierarchyGroup", group, UserHierarchyGroups, "example-copy"},
	}
	for _, tt := range tests {
		cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: writeSource(t, tt.body),
			Element: tt.element, NewName: tt.newName, ConnectSvc: failing(tt.method, errBoom)}
		if err := cr.Restore(context.Background()); !errors.Is(err, errBoom) {
			t.Errorf("%s failing: Restore() = %v, want it to wrap %v", tt.method, err, errBoom)
		}
	}
}

// TestRestoreUserHierarchyStructureLevels checks every backed-up level is sent, by name, in order
func TestRestoreUserHierarchyStructureLevels(t *testing.T) {
	fake := &fakeConnect{}
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Element: UserHierarchyStructure,
		ConnectSvc: fake, Source: writeSource(t, `{"LevelOne":{"Id":"1","Name":"a"},"LevelTwo":{"Name":"b"},`+
			`"LevelThree":{"Name":"c"},"LevelFour":{"Name":"d"},"LevelFive":{"Name":"e"}}`)}
	if err := cr.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(fake.calls) != 1 {
		t.Fatalf("calls = %v, want one UpdateUserHierarchyStructure", fake.calls)
	}
	in, ok := fake.calls[0].(*connect.UpdateUserHierarchyStructureInput)
	if !ok {
		t.Fatalf("calls = %v", fake.calls)
	}
	h := in.HierarchyStructure
	var got []string
	for _, l := range []*types.HierarchyLevelUpdate{h.LevelOne, h.LevelTwo, h.LevelThree, h.LevelFour, h.LevelFive} {
		got = append(got, aws.ToString(l.Name))
	}
	if strings.Join(got, ",") != "a,b,c,d,e" {
		t.Errorf("levels %q, want a to e", got)
	}
}
