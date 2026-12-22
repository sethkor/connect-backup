package connect_backup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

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

// TestBackupHierarchyGroupsOfOneName backs up two groups of one name under different parents: each gets a file, the one
// with the lower ID the name's own, whatever the order they're listed in, and restore reads both, by their paths. A
// second file of a group, left from when its name was shared, is passed over.
func TestBackupHierarchyGroupsOfOneName(t *testing.T) {
	groups := []objectRef{{id: "d", own: "Team"}, {id: "a", own: "Sales"}, {id: "b", own: "Team"}, {id: "c", own: "Support"}}
	base := t.TempDir()
	w := &FileWriter{BasePath: base}
	if err := w.init(testInstanceID); err != nil {
		t.Fatal(err)
	}
	cb := ConnectBackup{TheWriter: w, ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
		Svc: &fakeTarget{objects: map[ConnectElement][]objectRef{UserHierarchyGroups: groups},
			parents: map[string]string{"b": "a", "d": "c"}}}
	if err := cb.backupUserHierarchyGroups(context.Background()); err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(base, testInstanceID, string(UserHierarchyGroups))
	want := []string{"Sales.json", "Support.json", "Team.json", "Team~d.json"}
	if got := listFiles(t, folder); !slices.Equal(got, want) {
		t.Fatalf("files %q, want %q", got, want)
	}

	old, err := os.ReadFile(filepath.Join(folder, "Team.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "Team~b.json"), old, 0o600); err != nil {
		t.Fatal(err)
	}
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: filepath.Join(base, testInstanceID), all: true,
		ConnectSvc: &fakeTarget{}}
	x, err := cr.mapper(nil).sourceIndex(context.Background(), UserHierarchyGroups)
	if err != nil {
		t.Fatal(err)
	}
	if len(x.list) != len(groups) {
		t.Errorf("%d groups read, want %d", len(x.list), len(groups))
	}
	for id, path := range map[string]string{"b": "Sales / Team", "d": "Support / Team"} {
		if got := shownName(x.byID[id].name); got != path {
			t.Errorf("group %s read as %q, want %q", id, got, path)
		}
	}
	if f := filepath.Base(x.byID["b"].source); f != "Team.json" {
		t.Errorf("group b read from %s, want the file named for its name alone", f)
	}
}

// TestHierarchyGroupFiles names the files of groups that share a name, or whose name is what another's file would be
func TestHierarchyGroupFiles(t *testing.T) {
	group := func(id, name string) types.HierarchyGroup {
		return types.HierarchyGroup{Id: aws.String(id), Name: aws.String(name)}
	}
	listed := map[string]string{"a": "Team", "b": "Team", "c": "Team~b", "d": "Other"}
	for _, tt := range []struct {
		name   string
		groups []types.HierarchyGroup
		want   []string
	}{
		{"all", []types.HierarchyGroup{group("b", "Team"), group("a", "Team"), group("c", "Team~b"), group("d", "Other")},
			[]string{"Team~b~b", "Team", "Team~b", "Other"}},
		// a, which has Team.json, couldn't be described: b doesn't take its file
		{"not all described", []types.HierarchyGroup{group("b", "Team")}, []string{"Team~b~b"}},
	} {
		var got []string
		for _, f := range hierarchyGroupFiles(tt.groups, listed) {
			prefix, err := buildPrefix("/", f)
			if err != nil {
				t.Fatal(err)
			}
			got = append(got, strings.TrimSuffix(strings.TrimPrefix(prefix, string(UserHierarchyGroups)+"/"), jsonExtn))
		}
		if !slices.Equal(got, tt.want) {
			t.Errorf("%s: files %q, want %q", tt.name, got, tt.want)
		}
	}
}

// TestSourceIndexStaleGroupFiles reads a folder holding files an earlier backup left: a group's own, from before its
// parent was renamed, and a deleted group's whose path a new group has
func TestSourceIndexStaleGroupFiles(t *testing.T) {
	root := t.TempDir()
	folder := filepath.Join(root, string(UserHierarchyGroups))
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(file, parent, id string, modified int) {
		t.Helper()
		body := fmt.Sprintf(`{"HierarchyPath":{"LevelOne":{"Id":"p","Name":%q},"LevelTwo":{"Id":%q,"Name":"Team"}},"Id":%q,`+
			`"LastModifiedTime":%d,"LevelId":"2","Name":"Team"}`, parent, id, id, modified)
		if err := os.WriteFile(filepath.Join(folder, file+jsonExtn), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("Team", "Renamed", "a", 1000)
	write("Team~a", "Sales", "a", 1000)
	write("Team~b", "Support", "b", 3000) // made after c was deleted, read before it
	write("Team~c", "Support", "c", 2000)
	write("Team~d", "Care", "d", 2000) // deleted, and e made after it
	write("Team~e", "Care", "e", 3000)
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: root, all: true, ConnectSvc: &fakeTarget{}}
	x, err := cr.mapper(nil).sourceIndex(context.Background(), UserHierarchyGroups)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range x.list {
		got = append(got, r.id+" "+shownName(r.name))
	}
	if want := []string{"a Renamed / Team", "b Support / Team", "e Care / Team"}; !slices.Equal(got, want) {
		t.Errorf("groups %q, want %q", got, want)
	}
	for _, r := range x.list {
		if len(x.byName[r.name]) != 1 || x.byName[r.name][0].id != r.id {
			t.Errorf("%q names %v, want %s alone", shownName(r.name), x.byName[r.name], r.id)
		}
	}
	// What names a deleted group is matched to the group of its path
	if r := x.byID["d"]; shownName(r.name) != "Care / Team" {
		t.Errorf("deleted group d read as %q, want its path", shownName(r.name))
	}
}
