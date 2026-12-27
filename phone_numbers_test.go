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
// the flow isn't in the instance's list (deleted since), or the list fails, which the backup reports without counting
// it against the number, which is written (https://github.com/sethkor/connect-backup/issues/149)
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
				tally:           newTally(),
			}
			if err := cb.TheWriter.init(testInstanceID); err != nil {
				t.Fatal(err)
			}
			err := cb.backupPhoneNumbers(context.Background())
			if failed := tt.src.errs != nil; failed != errors.Is(err, errBoom) {
				t.Errorf("backupPhoneNumbers() = %v, want the flow list's failure only when it fails", err)
			}
			if cb.tally.written[PhoneNumbers] != 1 || cb.tally.failed[PhoneNumbers] != 0 {
				t.Errorf("phone numbers: %d written, %d failed, want 1 and 0", cb.tally.written[PhoneNumbers],
					cb.tally.failed[PhoneNumbers])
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

// goldenPhoneNumber is the golden backup's phone number file
var goldenPhoneNumber = filepath.Join(goldenBackup, string(PhoneNumbers), testPhoneNumber+jsonExtn)

// TestRestorePhoneNumberRefusesCreate checks restore --create of a phone number is refused before any call: a number
// is claimed, not made (https://github.com/sethkor/connect-backup/issues/116)
func TestRestorePhoneNumberRefusesCreate(t *testing.T) {
	dst := &fakeConnect{}
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: goldenPhoneNumber, Element: PhoneNumbers,
		NewName: "+10000000001", ConnectSvc: dst}
	if err := cr.Restore(context.Background()); !errors.Is(err, errPhoneNumberCreate) {
		t.Errorf("Restore() = %v, want errPhoneNumberCreate", err)
	}
	if len(dst.calls) != 0 {
		t.Errorf("calls %s, want none", describeCalls(dst.calls))
	}
}

// writePhoneNumberSource writes a phone number file holding b and returns its path
func writePhoneNumberSource(t *testing.T, b phoneNumberBackup) string {
	t.Helper()
	data, err := encodeBackup(b)
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(t.TempDir(), testInstanceID, string(PhoneNumbers), testPhoneNumber+jsonExtn)
	if err := os.MkdirAll(filepath.Dir(source), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return source
}

// TestRestorePhoneNumberLeavesWhatTheBackupHasNot checks a backup routed to no flow, with no description and no tags
// changes nothing, and one with no number is refused before any call
func TestRestorePhoneNumberLeavesWhatTheBackupHasNot(t *testing.T) {
	described, _ := (&fakeConnect{}).DescribePhoneNumber(context.Background(), &connect.DescribePhoneNumberInput{})
	bare := *described.ClaimedPhoneNumberSummary
	bare.PhoneNumberDescription, bare.Tags = nil, nil
	dst := &fakeConnect{}
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: writePhoneNumberSource(t,
		phoneNumberBackup{PhoneNumber: &bare}), Element: PhoneNumbers, ConnectSvc: dst}
	if err := cr.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(dst.calls) != 0 {
		t.Errorf("calls %s, want none", describeCalls(dst.calls))
	}

	cr = ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: writePhoneNumberSource(t,
		phoneNumberBackup{FlowAssociation: &phoneNumberFlow{FlowId: aws.String(testFlowID)}}), Element: PhoneNumbers,
		ConnectSvc: dst}
	if err := cr.Restore(context.Background()); err == nil {
		t.Error("restoring a file with no number gave no error")
	}
	if len(dst.calls) != 0 {
		t.Errorf("calls %s, want none", describeCalls(dst.calls))
	}
}

// TestRestorePhoneNumberNotClaimed checks a number the instance the backup came from no longer holds (released, or
// moved to another instance) is refused before any call, and the error names it by ID, not the number
func TestRestorePhoneNumberNotClaimed(t *testing.T) {
	dst := &fakeConnect{noPhoneNumbers: true}
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: goldenPhoneNumber, Element: PhoneNumbers,
		ConnectSvc: dst}
	err := cr.Restore(context.Background())
	if !errors.Is(err, ErrUnmapped) || !strings.Contains(err.Error(), "claim it") || !strings.Contains(err.Error(), testPhoneID) ||
		strings.Contains(err.Error(), testPhoneNumber) {
		t.Errorf("Restore() = %v, want ErrUnmapped naming the number's ID, not the number, and saying to claim it", err)
	}
	if len(dst.calls) != 0 {
		t.Errorf("calls %s, want none", describeCalls(dst.calls))
	}
}

// TestRestorePhoneNumberStopsAtFirstError checks a failed call stops the restore with its error, for each call
func TestRestorePhoneNumberStopsAtFirstError(t *testing.T) {
	for _, tt := range []struct {
		method string
		calls  int
	}{{"UpdatePhoneNumberMetadata", 1}, {"AssociatePhoneNumberContactFlow", 2}, {"TagResource", 3}} {
		dst := &fakeConnect{errs: map[string]error{tt.method: errBoom}}
		cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: goldenPhoneNumber,
			Element: PhoneNumbers, ConnectSvc: dst}
		if err := cr.Restore(context.Background()); !errors.Is(err, errBoom) {
			t.Errorf("%s failing: Restore() = %v, want it to wrap %v", tt.method, err, errBoom)
		}
		if len(dst.calls) != tt.calls {
			t.Errorf("%s failing: calls %s, want %d", tt.method, describeCalls(dst.calls), tt.calls)
		}
	}
}

// TestRestorePhoneNumberIntoAnotherInstance restores the golden number into an instance it's claimed to: the number,
// its flow and its tags' ARN are the target's. An instance that hasn't claimed it refuses it before any change, saying
// to claim it.
func TestRestorePhoneNumberIntoAnotherInstance(t *testing.T) {
	target := targetFrom(t, PhoneNumbers, Flows)
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: goldenPhoneNumber, Element: PhoneNumbers,
		ConnectSvc: target}
	if err := cr.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	number := aws.String(targetID(testPhoneID))
	want := []any{
		&connect.UpdatePhoneNumberMetadataInput{PhoneNumberId: number,
			PhoneNumberDescription: aws.String("example phone number description")},
		&connect.AssociatePhoneNumberContactFlowInput{InstanceId: aws.String(targetInstanceID), PhoneNumberId: number,
			ContactFlowId: aws.String(targetID(testFlowID))},
		&connect.TagResourceInput{ResourceArn: aws.String("arn:aws:connect:eu-west-1:111111111111:phone-number/" + *number),
			Tags: map[string]string{"team": "example"}},
	}
	if !reflect.DeepEqual(target.writes, want) {
		t.Errorf("calls differ\ngot:  %s\nwant: %s", describeCalls(target.writes), describeCalls(want))
	}

	target = targetFrom(t, Flows)
	cr = ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: goldenPhoneNumber, Element: PhoneNumbers,
		ConnectSvc: target}
	err := cr.Restore(context.Background())
	if !errors.Is(err, ErrUnmapped) || !strings.Contains(err.Error(), "claim it") || strings.Contains(err.Error(), testPhoneNumber) {
		t.Errorf("Restore() = %v, want ErrUnmapped saying to claim the number, by ID", err)
	}
	if len(target.writes) != 0 {
		t.Errorf("changed the instance: %q", target.writeNames())
	}
}

// TestFlowID reads a flow association's flow as an ID, whether it's an ID or an ARN
func TestFlowID(t *testing.T) {
	for _, in := range []string{testFlowID, testInstanceArn + "/contact-flow/" + testFlowID} {
		if got := aws.ToString(flowID(aws.String(in))); got != testFlowID {
			t.Errorf("flowID(%q) = %q, want %q", in, got, testFlowID)
		}
	}
	if flowID(nil) != nil {
		t.Error("flowID(nil) isn't nil")
	}
}

// TestRestoreBackupSkipsUnclaimedNumber restores a backup into an instance that hasn't claimed its number: the
// number, which nothing else in the backup names, is skipped and named by ID, and everything else restored
func TestRestoreBackupSkipsUnclaimedNumber(t *testing.T) {
	elements := slices.DeleteFunc(append(slices.Clone(restorable), notRestorable...),
		func(e ConnectElement) bool { return e == PhoneNumbers })
	target := targetFrom(t, elements...)
	source := goldenEdited(t, map[string][2]string{
		"queues/example-queue.json": {`"OutboundCallerIdNumberId":"` + testPhoneID + `",`, ""},
		"flows/example-flow.json":   {`,\"CallerId\":\"` + testPhoneArn + `\"`, ""},
	})
	var out strings.Builder
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: source, ConnectSvc: target,
		DryRun: true, Out: &out}
	if err := cr.RestoreBackup(context.Background()); err != nil {
		t.Fatal(err)
	}
	if want := "phone numbers " + testPhoneID + ": not in instance " + targetInstanceID + ", skipped"; !strings.Contains(out.String(), want) {
		t.Errorf("dry run output has no %q:\n%s", want, out.String())
	}
	if strings.Contains(out.String(), "would call UpdatePhoneNumberMetadata") ||
		strings.Contains(out.String(), "would call AssociatePhoneNumberContactFlow") {
		t.Errorf("a dry run would change the unclaimed number:\n%s", out.String())
	}

	cr = ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: source, ConnectSvc: target}
	if err := cr.RestoreBackup(context.Background()); err != nil {
		t.Fatal(err)
	}
	names := target.writeNames()
	if !slices.Contains(names, "UpdateContactFlowContent") || slices.Contains(names, "AssociatePhoneNumberContactFlow") {
		t.Errorf("writes %q, want everything but the phone number restored", names)
	}
}

// TestRestorePhoneNumberClaimedAgain restores, into the instance the backup came from, a number released and claimed
// again since: it has a new ID, and is found by the number
func TestRestorePhoneNumberClaimedAgain(t *testing.T) {
	target := targetFrom(t, PhoneNumbers)
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: goldenPhoneNumber, Element: PhoneNumbers,
		ConnectSvc: target}
	if err := cr.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if want := []string{"UpdatePhoneNumberMetadata", "AssociatePhoneNumberContactFlow", "TagResource"}; !slices.Equal(target.writeNames(), want) {
		t.Fatalf("calls %q, want %q", target.writeNames(), want)
	}
	if in := target.writes[0].(*connect.UpdatePhoneNumberMetadataInput); aws.ToString(in.PhoneNumberId) != targetID(testPhoneID) {
		t.Errorf("described number %s, want the one claimed again, %s", aws.ToString(in.PhoneNumberId), targetID(testPhoneID))
	}
	if in := target.writes[1].(*connect.AssociatePhoneNumberContactFlowInput); aws.ToString(in.PhoneNumberId) != targetID(testPhoneID) ||
		aws.ToString(in.ContactFlowId) != testFlowID {
		t.Errorf("routed %s, want the number claimed again to the backed-up flow", describeCalls([]any{in}))
	}
}

// TestPhoneNumberFileErrorsHideTheNumber checks an error reading a phone number's file, a local one or in S3, on its
// own or in a whole-backup restore, doesn't show the number its path holds, and still tells a missing file
func TestPhoneNumberFileErrorsHideTheNumber(t *testing.T) {
	digits := strings.TrimPrefix(testPhoneNumber, "+")
	restore := func(source string, element ConnectElement) error {
		cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: source, Element: element,
			ConnectSvc: &fakeConnect{}, S3Svc: newFakeS3()}
		if element == "" {
			cr.ConnectInstanceId, cr.IntoAnotherInstance = aws.String(targetInstanceID), true
			cr.ConnectSvc = targetFrom(t, append(slices.Clone(restorable), notRestorable...)...)
			return cr.RestoreBackup(context.Background())
		}
		return cr.Restore(context.Background())
	}
	backupWith := func(file string) string {
		root := copyGoldenBackup(t)
		if err := os.WriteFile(filepath.Join(root, string(PhoneNumbers), testPhoneNumber+jsonExtn), []byte(file), 0o600); err != nil {
			t.Fatal(err)
		}
		return root
	}
	folder := filepath.Join(t.TempDir(), string(PhoneNumbers))
	for name, tt := range map[string]struct {
		err     error
		missing bool
	}{
		"missing file":          {restore(filepath.Join(folder, testPhoneNumber+jsonExtn), PhoneNumbers), true},
		"missing object":        {restore("s3://"+testBucket+"/phone-numbers/"+testPhoneNumber+jsonExtn, PhoneNumbers), true},
		"not JSON":              {restore(filepath.Join(backupWith("{"), string(PhoneNumbers), testPhoneNumber+jsonExtn), PhoneNumbers), false},
		"copied elsewhere":      {restore(filepath.Join(t.TempDir(), testPhoneNumber+" copy"+jsonExtn), PhoneNumbers), true},
		"no folder":             {restore(testPhoneNumber+jsonExtn, PhoneNumbers), true},
		"no number in it --all": {restore(backupWith("{}"), ""), false},
	} {
		if tt.err == nil {
			t.Errorf("%s: no error", name)
			continue
		}
		if strings.Contains(tt.err.Error(), digits) || !strings.Contains(tt.err.Error(), "(number)") {
			t.Errorf("%s: error %q, want one without the number", name, tt.err)
		}
		if isNotFound(tt.err) != tt.missing {
			t.Errorf("%s: isNotFound(%v) = %v, want %v", name, tt.err, !tt.missing, tt.missing)
		}
	}
}

// TestBackupGroupPhoneNumbers backs up a number claimed to a traffic distribution group, which Connect doesn't list for the
// instance (https://github.com/sethkor/connect-backup/issues/268), and one it lists for both once
func TestBackupGroupPhoneNumbers(t *testing.T) {
	group := testTDGArnPrefix + testTDGID
	own, _ := (&fakeConnect{}).ListPhoneNumbersV2(context.Background(), &connect.ListPhoneNumbersV2Input{})
	src := &fakeConnect{groupNumbers: map[string][]types.ListPhoneNumbersSummary{
		group: {groupNumber(group), own.ListPhoneNumbersSummaryList[0]}}}
	base := t.TempDir()
	cb := ConnectBackup{Svc: src, TheWriter: &FileWriter{BasePath: base}, tally: newTally(),
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)}}
	if err := cb.Backup(context.Background()); err != nil {
		t.Fatal(err)
	}
	want := []string{testPhoneNumber + jsonExtn, testGroupPhoneNumber + jsonExtn}
	slices.Sort(want)
	if got := listFiles(t, filepath.Join(base, testInstanceID, string(PhoneNumbers))); !slices.Equal(got, want) {
		t.Errorf("phone number files %q, want %q", got, want)
	}
	if n := cb.tally.written[PhoneNumbers]; n != 2 {
		t.Errorf("%d numbers counted, want 2, the one in both lists once", n)
	}
	if want := []string{testTDGArnPrefix + testDefaultTDGID, group}; !slices.Equal(src.numberTargets, want) {
		t.Errorf("listed the numbers of %q, want of each group once: %q", src.numberTargets, want)
	}
}

// TestBackupGroupPhoneNumbersFail checks the instance's own numbers are backed up when the groups' can't be listed, with the
// failure reported and the list not taken as whole; and that an instance with no replica that Connect refuses the groups to has none
func TestBackupGroupPhoneNumbersFail(t *testing.T) {
	denied := &types.AccessDeniedException{}
	for name, tt := range map[string]struct {
		src  *fakeConnect
		want error // nil for none
	}{
		"numbers":             {&fakeConnect{groupNumbersErr: errBoom}, errBoom},
		"groups":              {failing("ListTrafficDistributionGroups", errBoom), errBoom},
		"groups denied":       {failing("ListTrafficDistributionGroups", denied), denied},
		"no replica, denied":  {&fakeConnect{traffic: fakeTraffic{notReplicated: true}, errs: map[string]error{"ListTrafficDistributionGroups": denied}}, nil},
		"group deleted since": {&fakeConnect{groupNumbersErr: &types.ResourceNotFoundException{}}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			root, err := backupInto(t, t.TempDir(), tt.src)
			if !errors.Is(err, tt.want) {
				t.Errorf("Backup() = %v, want %v", err, tt.want)
			}
			if tt.want != nil && !strings.Contains(err.Error(), "claimed to traffic distribution groups") {
				t.Errorf("Backup() = %v, want it to say which numbers", err)
			}
			if got := listFiles(t, filepath.Join(root, string(PhoneNumbers))); len(got) != 1 {
				t.Errorf("%d phone number files, want the instance's own", len(got))
			}
			if got := readTestManifest(t, root).Types[PhoneNumbers].Listed; got != (tt.want == nil) {
				t.Errorf("manifest: listed %v, want %v", got, tt.want == nil)
			}
		})
	}
}

// replicatedTarget is a target that has a replica in another Region
type replicatedTarget struct{ *fakeTarget }

func (replicatedTarget) DescribeInstance(ctx context.Context, in *connect.DescribeInstanceInput, _ ...func(*connect.Options)) (*connect.DescribeInstanceOutput, error) {
	return (&fakeConnect{}).DescribeInstance(ctx, in)
}

// TestTargetGroupPhoneNumbers matches a number claimed to one of the target's traffic distribution groups, and when the role
// may not list the groups, goes on with the instance's own, saying so if it could have any
func TestTargetGroupPhoneNumbers(t *testing.T) {
	denied := &types.AccessDeniedException{}
	for name, tt := range map[string]struct {
		groupsErr  error
		replicated bool
		numbers    int
		warned     bool
	}{
		"listed":             {nil, true, 2, false},
		"denied":             {denied, true, 1, true},
		"denied, no replica": {denied, false, 1, false},
	} {
		t.Run(name, func(t *testing.T) {
			target := &fakeTarget{objects: map[ConnectElement][]objectRef{PhoneNumbers: {{id: testPhoneID, own: testPhoneNumber}}},
				groupNumbers: []types.ListPhoneNumbersSummary{groupNumber(testTDGArnPrefix + testTDGID)}, groupsErr: tt.groupsErr}
			cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), ConnectSvc: target}
			if tt.replicated {
				cr.ConnectSvc = replicatedTarget{target}
			}
			logged := captureLog(t)
			x, err := cr.mapper(aws.String(testInstanceArn)).targetIndex(context.Background(), PhoneNumbers)
			if err != nil {
				t.Fatal(err)
			}
			if len(x.byID) != tt.numbers {
				t.Errorf("%d numbers, want %d", len(x.byID), tt.numbers)
			}
			if got := strings.Contains(logged.String(), "traffic distribution groups"); got != tt.warned {
				t.Errorf("logged %q, want a warning %v", logged.String(), tt.warned)
			}
		})
	}
}

// TestRestoreGroupPhoneNumberIntoAnotherInstance restores a number claimed to a traffic distribution group, whose file
// doesn't name an instance as its target, into another instance: it's named by its ARN, and routed to that instance's flow of
// the same name, whether the file gives the flow's ARN or only its ID
func TestRestoreGroupPhoneNumberIntoAnotherInstance(t *testing.T) {
	for name, flowArn := range map[string]*string{"with the flow's ARN": aws.String(testInstanceArn + "/contact-flow/" + testFlowID),
		"without it": nil} {
		t.Run(name, func(t *testing.T) {
			root := goldenEdited(t, nil)
			data, err := encodeBackup(phoneNumberBackup{
				PhoneNumber: &types.ClaimedPhoneNumberSummary{PhoneNumber: aws.String(testGroupPhoneNumber), PhoneNumberId: aws.String(testPhoneID),
					PhoneNumberDescription: aws.String("example"), TargetArn: aws.String(testTDGArnPrefix + testTDGID)},
				FlowAssociation: &phoneNumberFlow{FlowId: aws.String(testFlowID), FlowArn: flowArn}})
			if err != nil {
				t.Fatal(err)
			}
			source := filepath.Join(root, string(PhoneNumbers), testGroupPhoneNumber+jsonExtn)
			if err := os.WriteFile(source, data, 0o600); err != nil {
				t.Fatal(err)
			}
			target := targetFrom(t, Flows)
			number := groupNumber(testTDGArnPrefix + testTDGID)
			target.groupNumbers = []types.ListPhoneNumbersSummary{number}
			cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: source,
				Element: PhoneNumbers, ConnectSvc: target}
			if err := cr.Restore(context.Background()); err != nil {
				t.Fatal(err)
			}
			want := []any{
				&connect.UpdatePhoneNumberMetadataInput{PhoneNumberId: number.PhoneNumberArn, PhoneNumberDescription: aws.String("example")},
				&connect.AssociatePhoneNumberContactFlowInput{InstanceId: aws.String(targetInstanceID), PhoneNumberId: number.PhoneNumberArn,
					ContactFlowId: aws.String(targetID(testFlowID))},
			}
			if !reflect.DeepEqual(target.writes, want) {
				t.Errorf("calls %s, want %s", describeCalls(target.writes), describeCalls(want))
			}
		})
	}
}

// TestTargetGroupPhoneNumbersPartlyDenied checks a failure beside a denied call isn't taken for the denial alone
func TestTargetGroupPhoneNumbersPartlyDenied(t *testing.T) {
	target := &fakeTarget{groupsErr: errors.Join(&types.AccessDeniedException{}, errBoom)}
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), ConnectSvc: target}
	if _, err := cr.mapper(nil).targetIndex(context.Background(), PhoneNumbers); !errors.Is(err, errBoom) {
		t.Errorf("targetIndex() = %v, want %v", err, errBoom)
	}
}
