package connect_backup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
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
// of it is archived after it's made
func TestRestoreArchivedFlowModule(t *testing.T) {
	id, mod := aws.String(testInstanceID), aws.String(testModuleID)
	content := aws.String(`{"Version":"2019-10-30","Actions":[]}`)
	tests := []struct {
		newName string
		want    []interface{}
	}{
		{"", []interface{}{
			&connect.UpdateContactFlowModuleContentInput{ContactFlowModuleId: mod, InstanceId: id, Content: content},
			&connect.UpdateContactFlowModuleMetadataInput{ContactFlowModuleId: mod, InstanceId: id,
				Name: aws.String("example-module"), Description: aws.String("example"),
				State: types.ContactFlowModuleStateArchived},
		}},
		{"example-copy", []interface{}{
			&connect.CreateContactFlowModuleInput{Content: content, Description: aws.String("example"), InstanceId: id,
				Name: aws.String("example-copy")},
			&connect.UpdateContactFlowModuleMetadataInput{ContactFlowModuleId: aws.String(testNewModuleID),
				InstanceId: id, State: types.ContactFlowModuleStateArchived},
		}},
	}
	for _, tt := range tests {
		fake := &fakeConnect{}
		cr := ConnectRestore{ConnectInstanceId: id, Source: writeSource(t, archivedModule), Element: FlowModules,
			NewName: tt.newName, ConnectSvc: fake}
		if err := cr.Restore(context.Background()); err != nil {
			t.Fatalf("%q: %v", tt.newName, err)
		}
		if !reflect.DeepEqual(fake.calls, tt.want) {
			t.Errorf("%q: calls\n%s\nwant\n%s", tt.newName, describeCalls(fake.calls), describeCalls(tt.want))
		}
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
