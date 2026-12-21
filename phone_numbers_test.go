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

// backupPhoneNumber backs up the fake instance src and reads its one phone number's file back
func backupPhoneNumber(t *testing.T, src *fakeConnect) phoneNumberBackup {
	t.Helper()
	base := t.TempDir()
	cb := ConnectBackup{
		Svc:             src,
		TheWriter:       &FileWriter{BasePath: base},
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
	}
	if err := cb.Backup(context.Background()); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(base, testInstanceID, string(PhoneNumbers), testPhoneNumber+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var got phoneNumberBackup
	if err := decodeBackup(data, &got); err != nil {
		t.Fatal(err)
	}
	return got
}

// TestBackupPhoneNumberReadsBack backs up the fake instance's phone number and reads its file back: it holds the number
// as Connect described it and the flow it's routed to, with the flow's ARN and name, found on the second page of flow
// associations by the number's ARN, or by its ID
func TestBackupPhoneNumberReadsBack(t *testing.T) {
	described, _ := (&fakeConnect{}).DescribePhoneNumber(context.Background(), &connect.DescribePhoneNumberInput{})
	want := phoneNumberBackup{
		PhoneNumber: described.ClaimedPhoneNumberSummary,
		FlowAssociation: &phoneNumberFlow{
			FlowId:   aws.String(testFlowID),
			FlowArn:  aws.String(testInstanceArn + "/contact-flow/" + testFlowID),
			FlowName: aws.String("example-flow"),
		},
	}
	byID := [][]types.FlowAssociationSummary{
		{{FlowId: aws.String(testFlowID), ResourceId: aws.String(testOtherPhoneID)}},
		{{FlowId: aws.String(testFlowID), ResourceId: aws.String(testPhoneID)}},
	}
	// A flow ID that's the flow's ARN finds the flow too
	byFlowArn := [][]types.FlowAssociationSummary{
		{{FlowId: want.FlowAssociation.FlowArn, ResourceId: aws.String(testPhoneID)}},
	}
	for name, src := range map[string]*fakeConnect{
		"number by ARN": {},
		"number by ID":  {flowAssociationPages: byID},
		"flow by ARN":   {flowAssociationPages: byFlowArn},
	} {
		t.Run(name, func(t *testing.T) {
			w := want
			if name == "flow by ARN" {
				w.FlowAssociation = &phoneNumberFlow{FlowId: want.FlowAssociation.FlowArn,
					FlowArn: want.FlowAssociation.FlowArn, FlowName: want.FlowAssociation.FlowName}
			}
			if got := backupPhoneNumber(t, src); !reflect.DeepEqual(got, w) {
				t.Errorf("phone number read back\ngot:  %s\nwant: %s", dump(reflect.ValueOf(got)), dump(reflect.ValueOf(w)))
			}
		})
	}
}

// TestBackupPhoneNumberNotRouted checks a number routed to no flow is backed up without a flow, and the flows aren't
// listed for names nobody needs
func TestBackupPhoneNumberNotRouted(t *testing.T) {
	src := &fakeConnect{noFlowAssociations: true, errs: map[string]error{"ListContactFlows": errBoom}}
	base := t.TempDir()
	cb := ConnectBackup{
		Svc:             src,
		TheWriter:       &FileWriter{BasePath: base},
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
	}
	// The flows themselves fail, the phone number doesn't
	if err := cb.Backup(context.Background()); !errors.Is(err, errBoom) {
		t.Fatalf("Backup() = %v, want the flows' failure", err)
	}
	data, err := os.ReadFile(filepath.Join(base, testInstanceID, string(PhoneNumbers), testPhoneNumber+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var got phoneNumberBackup
	if err := decodeBackup(data, &got); err != nil {
		t.Fatal(err)
	}
	if got.PhoneNumber == nil || aws.ToString(got.PhoneNumber.PhoneNumberId) != testPhoneID || got.FlowAssociation != nil {
		t.Errorf("phone number read back %s, want the number and no flow", dump(reflect.ValueOf(got)))
	}
}

// TestBackupNoPhoneNumbers checks an instance with no claimed numbers backs up without error, writes no phone number
// and doesn't list flow associations, with no number to join them to
func TestBackupNoPhoneNumbers(t *testing.T) {
	out := t.TempDir()
	cb := ConnectBackup{
		Svc:             &fakeConnect{noPhoneNumbers: true, errs: map[string]error{"ListFlowAssociations": errBoom}},
		TheWriter:       &FileWriter{BasePath: out},
		RawFlow:         true,
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
		tally:           newTally(),
	}
	if err := cb.Backup(context.Background()); err != nil {
		t.Fatalf("Backup() = %v, want nil", err)
	}
	if n := cb.tally.written[PhoneNumbers] + cb.tally.failed[PhoneNumbers] + cb.tally.skipped[PhoneNumbers]; n != 0 {
		t.Errorf("phone numbers counted %d times, want 0", n)
	}
	got, want := listFiles(t, out), goldenWithout(t, "phone-numbers/")
	if !reflect.DeepEqual(got, want) {
		t.Errorf("files written\ngot:  %q\nwant: %q", got, want)
	}
}

// TestBackupPhoneNumberFlowNotNamed checks a number is still written with its flow's ID when the flow can't be named:
// the flow isn't in the instance's list (deleted since), or the list fails, which the backup reports
func TestBackupPhoneNumberFlowNotNamed(t *testing.T) {
	unknown := aws.String("00000000-0000-0000-0000-0000000000ff")
	for name, tt := range map[string]struct {
		src    *fakeConnect
		flowID *string
	}{
		"flow not listed": {&fakeConnect{flowAssociationPages: [][]types.FlowAssociationSummary{
			{{FlowId: unknown, ResourceId: aws.String(testPhoneID)}},
		}}, unknown},
		"flows not listed": {&fakeConnect{errs: map[string]error{"ListContactFlows": errBoom}}, aws.String(testFlowID)},
	} {
		t.Run(name, func(t *testing.T) {
			base := t.TempDir()
			cb := ConnectBackup{
				Svc:             tt.src,
				TheWriter:       &FileWriter{BasePath: base},
				ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
			}
			if err := cb.TheWriter.init(testInstanceID); err != nil {
				t.Fatal(err)
			}
			err := cb.backupPhoneNumbers(context.Background())
			if failed := tt.src.errs != nil; failed != errors.Is(err, errBoom) {
				t.Errorf("backupPhoneNumbers() = %v, want the flow list's failure only when it fails", err)
			}
			data, err := os.ReadFile(filepath.Join(base, testInstanceID, string(PhoneNumbers), testPhoneNumber+".json"))
			if err != nil {
				t.Fatal(err)
			}
			var got phoneNumberBackup
			if err := decodeBackup(data, &got); err != nil {
				t.Fatal(err)
			}
			want := &phoneNumberFlow{FlowId: tt.flowID}
			if !reflect.DeepEqual(got.FlowAssociation, want) {
				t.Errorf("flow read back %s, want %s", dump(reflect.ValueOf(got.FlowAssociation)), dump(reflect.ValueOf(want)))
			}
		})
	}
}

// TestBackupPhoneNumberNoAnswer checks a describe that answers without a number fails that number, counted as failed
// and written nowhere
func TestBackupPhoneNumberNoAnswer(t *testing.T) {
	out := t.TempDir()
	cb := ConnectBackup{
		Svc:             &fakeConnect{noPhoneNumberInAnswer: true},
		TheWriter:       &FileWriter{BasePath: out},
		RawFlow:         true,
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
		tally:           newTally(),
	}
	if err := cb.Backup(context.Background()); err == nil {
		t.Fatal("Backup() = nil, want the number's failure")
	}
	if cb.tally.failed[PhoneNumbers] != 1 || cb.tally.skipped[PhoneNumbers] != 0 {
		t.Errorf("phone numbers: %d failed, %d skipped, want 1 and 0",
			cb.tally.failed[PhoneNumbers], cb.tally.skipped[PhoneNumbers])
	}
	if got, want := listFiles(t, out), goldenWithout(t, "phone-numbers/"); !reflect.DeepEqual(got, want) {
		t.Errorf("files written\ngot:  %q\nwant: %q", got, want)
	}
}
