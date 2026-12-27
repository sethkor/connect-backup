package connect_backup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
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

// TestRestoreArchivedFlowModule checks an archived module's content is put back before it's archived, and a new copy
// of it is archived after it's made. One that's archived in the instance is made active for its name, description and
// state to be changed, as Connect refuses them until it is, and archived again if the backup's is.
func TestRestoreArchivedFlowModule(t *testing.T) {
	id, mod := aws.String(testInstanceID), aws.String(testModuleID)
	content := aws.String(`{"Version":"2019-10-30","Actions":[]}`)
	metadata := func(state types.ContactFlowModuleState) *connect.UpdateContactFlowModuleMetadataInput {
		return &connect.UpdateContactFlowModuleMetadataInput{ContactFlowModuleId: mod, InstanceId: id,
			Name: aws.String("example-module"), Description: aws.String("example"), State: state}
	}
	contentIn := &connect.UpdateContactFlowModuleContentInput{ContactFlowModuleId: mod, InstanceId: id, Content: content}
	activate := &connect.UpdateContactFlowModuleMetadataInput{ContactFlowModuleId: mod, InstanceId: id,
		State: types.ContactFlowModuleStateActive}
	activeModule := strings.Replace(archivedModule, "ARCHIVED", "ACTIVE", 1)
	tests := []struct {
		source, newName string
		archived        bool // in the instance
		want            []interface{}
	}{
		{archivedModule, "", false, []interface{}{contentIn, metadata(types.ContactFlowModuleStateArchived)}},
		{archivedModule, "", true, []interface{}{contentIn, activate, metadata(types.ContactFlowModuleStateArchived)}},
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

// TestBackupArchivedFlowModule checks an archived module is backed up, with its versions, and is found in the instance
// restored into: Connect's list leaves it out unless it's asked for archived ones
func TestBackupArchivedFlowModule(t *testing.T) {
	fake := &fakeConnect{moduleArchived: true}
	out := t.TempDir()
	cb := ConnectBackup{Svc: fake, TheWriter: &FileWriter{BasePath: out}, ConnectInstance: types.Instance{Id: aws.String(testInstanceID)}}
	if err := cb.Backup(context.Background()); err != nil {
		t.Fatal(err)
	}
	files := strings.Join(listFiles(t, out), "\n")
	for _, folder := range []ConnectElement{FlowModules, FlowModuleVersions} {
		if !strings.Contains(files, "/"+string(folder)+"/") {
			t.Errorf("no file in %s/", folder)
		}
	}
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), ConnectSvc: fake}
	x, err := cr.mapper(nil).targetIndex(context.Background(), FlowModules)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := x.byID[testModuleID]; !ok {
		t.Errorf("the target's modules: %+v, want the archived one in them", x.list)
	}
}

// TestRestoreFlowModuleStopsAtFailure checks a failed call is returned and no call follows it
func TestRestoreFlowModuleStopsAtFailure(t *testing.T) {
	active := `{"Content":"{}","Id":"` + testModuleID + `","Name":"example-module","State":"ACTIVE"}`
	tests := []struct {
		source, newName, failing string
		callsBefore              int
	}{
		{archivedModule, "", "UpdateContactFlowModuleContent", 0},
		{archivedModule, "", "UpdateContactFlowModuleMetadata", 1},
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
