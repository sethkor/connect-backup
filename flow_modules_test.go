package connect_backup

import (
	"context"
	"encoding/json"
	"errors"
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

// writeSource writes data to a file in a temporary folder and returns its path
func writeSource(t *testing.T, data string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "source.json")
	if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// archivedModule is a backed-up flow module that was archived
const archivedModule = `{"Arn":"` + testInstanceArn + `/flow-module/` + testModuleID + `","Content":` +
	`"{\"Version\":\"2019-10-30\",\"Actions\":[]}","Description":"example","Id":"` + testModuleID + `",` +
	`"Name":"example-module","State":"ARCHIVED"}`

// TestRestoreFlowModuleRefusesOtherFiles checks a file that isn't a flow module's is refused before any call
func TestRestoreFlowModuleRefusesOtherFiles(t *testing.T) {
	tests := map[string]string{
		"a flow": `{"Arn":"` + testInstanceArn + `/contact-flow/` + testFlowID + `","Content":"{}","Id":"` + testFlowID +
			`","Name":"example-flow","Type":"CONTACT_FLOW"}`,
		"a queue":        `{"Queue":{"QueueId":"` + testQueueID + `","Name":"example-queue"},"QuickConnects":[]}`,
		"empty":          `{}`,
		"no content":     `{"Id":"` + testModuleID + `","Name":"example-module"}`,
		"a broken ARN":   `{"Arn":"not-an-arn","Content":"{}","Id":"` + testModuleID + `","Name":"example-module"}`,
		"no name":        `{"Content":"{}","Id":"` + testModuleID + `"}`,
		"no ID":          `{"Content":"{}","Name":"example-module"}`,
		"another's ARN":  `{"Arn":"` + testInstanceArn + `/queue/` + testQueueID + `","Content":"{}","Id":"x","Name":"y"}`,
		"empty Content":  `{"Content":"","Id":"` + testModuleID + `","Name":"example-module"}`,
		"a module array": `[{"Content":"{}","Id":"` + testModuleID + `","Name":"example-module"}]`,
	}
	for name, data := range tests {
		for _, newName := range []string{"", "example-copy"} {
			t.Run(name+"/"+newName, func(t *testing.T) {
				fake := &fakeConnect{}
				cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: writeSource(t, data),
					Element: FlowModules, NewName: newName, ConnectSvc: fake}
				err := cr.Restore(context.Background())
				if err == nil {
					t.Fatal("Restore() = nil, want an error")
				}
				if len(fake.calls) != 0 {
					t.Errorf("calls = %v, want none", fake.calls)
				}
			})
		}
	}
	// The ones that decode are refused as not a module
	fake := &fakeConnect{}
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: writeSource(t, tests["a flow"]),
		Element: FlowModules, ConnectSvc: fake}
	if err := cr.Restore(context.Background()); !errors.Is(err, errNotFlowModule) {
		t.Errorf("restoring a flow's file: Restore() = %v, want errNotFlowModule", err)
	}
}

// TestRestoreArchivedFlowModule checks an archived module is archived once the rest of it is put back, and a new copy
// of it once it's made. One that's archived in the instance is made active first, as Connect refuses any other change.
func TestRestoreArchivedFlowModule(t *testing.T) {
	id, mod := aws.String(testInstanceID), aws.String(testModuleID)
	content := aws.String(`{"Version":"2019-10-30","Actions":[]}`)
	metadata := func(state types.ContactFlowModuleState) *connect.UpdateContactFlowModuleMetadataInput {
		return &connect.UpdateContactFlowModuleMetadataInput{ContactFlowModuleId: mod, InstanceId: id,
			Name: aws.String("example-module"), Description: aws.String("example"), State: state}
	}
	only := func(state types.ContactFlowModuleState) *connect.UpdateContactFlowModuleMetadataInput {
		return &connect.UpdateContactFlowModuleMetadataInput{ContactFlowModuleId: mod, InstanceId: id, State: state}
	}
	contentIn := &connect.UpdateContactFlowModuleContentInput{ContactFlowModuleId: mod, InstanceId: id, Content: content}
	activate, archive := only(types.ContactFlowModuleStateActive), only(types.ContactFlowModuleStateArchived)
	activeModule := strings.Replace(archivedModule, "ARCHIVED", "ACTIVE", 1)
	lowerCase := strings.Replace(archivedModule, "ARCHIVED", "archived", 1) // as Connect describes one
	tests := []struct {
		source, newName string
		archived        bool // in the instance
		want            []interface{}
	}{
		{archivedModule, "", false, []interface{}{metadata(""), contentIn, archive}},
		{lowerCase, "", false, []interface{}{metadata(""), contentIn, archive}},
		{archivedModule, "", true, []interface{}{activate, metadata(""), contentIn, archive}},
		{activeModule, "", true, []interface{}{activate, metadata(types.ContactFlowModuleStateActive), contentIn}},
		{archivedModule, "example-copy", false, []interface{}{
			&connect.CreateContactFlowModuleInput{Content: content, Description: aws.String("example"), InstanceId: id,
				Name: aws.String("example-copy")},
			&connect.UpdateContactFlowModuleMetadataInput{ContactFlowModuleId: aws.String(testNewModuleID),
				InstanceId: id, State: types.ContactFlowModuleStateArchived},
		}},
	}
	for _, tt := range tests {
		fake := &fakeConnect{moduleArchived: tt.archived}
		cr := ConnectRestore{ConnectInstanceId: id, Source: writeSource(t, tt.source), Element: FlowModules,
			NewName: tt.newName, ConnectSvc: fake}
		if err := cr.Restore(context.Background()); err != nil {
			t.Errorf("%q, archived %v: %v", tt.newName, tt.archived, err)
		}
		if !reflect.DeepEqual(fake.calls, tt.want) {
			t.Errorf("%q, archived %v: calls\n%s\nwant\n%s", tt.newName, tt.archived, describeCalls(fake.calls), describeCalls(tt.want))
		}
	}
}

// refusesName refuses a module's new name, once the module is active
type refusesName struct{ *fakeConnect }

func (f refusesName) UpdateContactFlowModuleMetadata(ctx context.Context, in *connect.UpdateContactFlowModuleMetadataInput, opts ...func(*connect.Options)) (*connect.UpdateContactFlowModuleMetadataOutput, error) {
	if in.Name != nil && !f.moduleArchived {
		return nil, errBoom
	}
	return f.fakeConnect.UpdateContactFlowModuleMetadata(ctx, in, opts...)
}

// TestRestoreFlowModuleArchivedAgain checks a module made active to be changed isn't left so when the change fails
func TestRestoreFlowModuleArchivedAgain(t *testing.T) {
	fake := &fakeConnect{moduleArchived: true}
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: writeSource(t, archivedModule),
		Element: FlowModules, ConnectSvc: refusesName{fake}}
	if err := cr.Restore(context.Background()); !errors.Is(err, errBoom) {
		t.Errorf("Restore() = %v, want %v", err, errBoom)
	}
	if !fake.moduleArchived {
		t.Error("the module is left active")
	}
}

// TestBackupArchived checks an archived flow and module are backed up, with their versions, and are found in the instance
// restored into: Connect's lists leave them out unless they're asked for
func TestBackupArchived(t *testing.T) {
	fake := &fakeConnect{flowArchived: true, moduleArchived: true}
	out := t.TempDir()
	cb := ConnectBackup{Svc: fake, TheWriter: &FileWriter{BasePath: out}, ConnectInstance: types.Instance{Id: aws.String(testInstanceID)}}
	if err := cb.Backup(context.Background()); err != nil {
		t.Fatal(err)
	}
	files := strings.Join(listFiles(t, out), "\n")
	for _, folder := range []ConnectElement{Flows, FlowVersions, FlowModules, FlowModuleVersions} {
		if !strings.Contains(files, "/"+string(folder)+"/") {
			t.Errorf("no file in %s/", folder)
		}
	}
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), ConnectSvc: fake}
	for element, id := range map[ConnectElement]string{Flows: testFlowID, FlowModules: testModuleID} {
		x, err := cr.mapper(nil).targetIndex(context.Background(), element)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := x.byID[id]; !ok {
			t.Errorf("the target's %s: %+v, want the archived one in them", element, x.list)
		}
	}
	if err := cb.BackupFlowByName(context.Background(), "example-flow"); err != nil {
		t.Errorf("BackupFlowByName() = %v", err)
	}
}

// TestArchivedFlowsDenied checks a role that may not search for archived flows fails the backup, which has every active
// flow and says they're all of them, and doesn't stop a backup of one by name or a restore
func TestArchivedFlowsDenied(t *testing.T) {
	denied := &types.AccessDeniedException{Message: aws.String("not allowed")}
	fake := failing("SearchContactFlows", denied)
	out := t.TempDir()
	cb := ConnectBackup{Svc: fake, TheWriter: &FileWriter{BasePath: out}, ConnectInstance: types.Instance{Id: aws.String(testInstanceID)}}
	err := cb.Backup(context.Background())
	if !errors.Is(err, denied) || strings.Count(err.Error(), "connect:SearchContactFlows") != 1 {
		t.Errorf("Backup() = %v, want it to name connect:SearchContactFlows once", err)
	}
	data, err := os.ReadFile(filepath.Join(out, testInstanceID, filepath.FromSlash(manifestFile)))
	if err != nil {
		t.Fatal(err)
	}
	var m manifest
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []ConnectElement{Flows, FlowVersions} {
		if got := m.Types[kind]; got == nil || !got.Listed || len(got.Objects) != 1 {
			t.Errorf("manifest: %s %+v, want the active one, and the list whole", kind, got)
		}
	}
	if err := cb.BackupFlowByName(context.Background(), "example-flow"); err != nil {
		t.Errorf("BackupFlowByName() = %v", err)
	}
	if err := cb.BackupFlowByName(context.Background(), "no-such-flow"); !errors.Is(err, denied) {
		t.Errorf("BackupFlowByName() of one that isn't active = %v, want %v", err, denied)
	}
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), ConnectSvc: fake}
	logged := captureLog(t)
	if x, err := cr.mapper(nil).targetIndex(context.Background(), Flows); err != nil || len(x.list) != 1 || !strings.Contains(logged.String(), "connect:SearchContactFlows") {
		t.Errorf("targetIndex() = %+v, %v, log %q", x, err, logged)
	}
}

// TestRestoreArchivedFlow checks a flow archived in the instance is made active, restored and archived again, also when the
// restore fails, and a new copy of an archived one is archived
func TestRestoreArchivedFlow(t *testing.T) {
	flow := testFlow()
	flow.State = types.ContactFlowStateArchived
	data, err := json.Marshal(flow)
	if err != nil {
		t.Fatal(err)
	}
	names := func(calls []interface{}) (out []string) {
		for _, c := range calls {
			name := strings.TrimSuffix(reflect.TypeOf(c).Elem().Name(), "Input")
			if m, ok := c.(*connect.UpdateContactFlowMetadataInput); ok {
				name += " " + string(m.ContactFlowState)
			}
			out = append(out, name)
		}
		return out
	}
	for _, tt := range []struct {
		newName  string
		archived bool // in the instance
		want     []string
	}{
		{"", true, []string{"UpdateContactFlowMetadata ACTIVE", "UpdateContactFlowContent", "UpdateContactFlowMetadata ARCHIVED"}},
		{"", false, []string{"UpdateContactFlowContent"}},
		{"example-copy", false, []string{"CreateContactFlow", "UpdateContactFlowMetadata ARCHIVED"}},
	} {
		fake := &fakeConnect{flowArchived: tt.archived}
		cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: writeSource(t, string(data)), Element: Flows,
			NewName: tt.newName, ConnectSvc: fake}
		if err := cr.Restore(context.Background()); err != nil {
			t.Errorf("%q, archived %v: %v", tt.newName, tt.archived, err)
		}
		if got := names(fake.calls); !slices.Equal(got, tt.want) {
			t.Errorf("%q, archived %v: calls %q, want %q", tt.newName, tt.archived, got, tt.want)
		}
	}
	fake := &fakeConnect{flowArchived: true}
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: writeSource(t, string(data)), Element: Flows,
		ConnectSvc: refusesContent{fake}}
	if err := cr.Restore(context.Background()); !errors.Is(err, errBoom) || !fake.flowArchived {
		t.Errorf("Restore() = %v, archived %v, want %v and the flow archived again", err, fake.flowArchived, errBoom)
	}
}

// refusesContent refuses a flow's new content, once the flow is active
type refusesContent struct{ *fakeConnect }

func (f refusesContent) UpdateContactFlowContent(ctx context.Context, in *connect.UpdateContactFlowContentInput, opts ...func(*connect.Options)) (*connect.UpdateContactFlowContentOutput, error) {
	if !f.flowArchived {
		return nil, errBoom
	}
	return f.fakeConnect.UpdateContactFlowContent(ctx, in, opts...)
}

// TestRestoreFlowModuleStopsAtFailure checks a failed call is returned and no call follows it
func TestRestoreFlowModuleStopsAtFailure(t *testing.T) {
	active := `{"Content":"{}","Id":"` + testModuleID + `","Name":"example-module","State":"ACTIVE"}`
	tests := []struct {
		source, newName, failing string
		callsBefore              int
	}{
		{archivedModule, "", "UpdateContactFlowModuleContent", 1},
		{archivedModule, "", "UpdateContactFlowModuleMetadata", 0},
		{archivedModule, "example-copy", "CreateContactFlowModule", 0},
		{archivedModule, "example-copy", "UpdateContactFlowModuleMetadata", 1},
		{active, "", "UpdateContactFlowModuleMetadata", 0},
		{active, "", "UpdateContactFlowModuleContent", 1},
	}
	for _, tt := range tests {
		fake := failing(tt.failing, errBoom)
		cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: writeSource(t, tt.source),
			Element: FlowModules, NewName: tt.newName, ConnectSvc: fake}
		if err := cr.Restore(context.Background()); !errors.Is(err, errBoom) {
			t.Errorf("%s failing (%q): Restore() = %v, want it", tt.failing, tt.newName, err)
		}
		if len(fake.calls) != tt.callsBefore {
			t.Errorf("%s failing (%q): calls %s, want %d", tt.failing, tt.newName, describeCalls(fake.calls),
				tt.callsBefore)
		}
	}
}
