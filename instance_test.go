package connect_backup

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// TestBackupLexV2Fails checks a failed ListBots (Lex V2) is reported and doesn't stop the V1 bots being written
// (https://github.com/sethkor/connect-backup/issues/59)
func TestBackupLexV2Fails(t *testing.T) {
	out := t.TempDir()
	fw := &FileWriter{BasePath: out}
	if err := fw.init(testInstanceID); err != nil {
		t.Fatal(err)
	}
	denied := errors.New("AccessDeniedException: not authorized to perform connect:ListBots")
	cb := ConnectBackup{
		Svc:             &fakeConnect{listBotsErr: denied},
		TheWriter:       fw,
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
	}
	if err := cb.backupLex(context.Background()); !errors.Is(err, denied) {
		t.Errorf("backupLex() = %v, want it to wrap %v", err, denied)
	}
	common := filepath.Join(out, testInstanceID, "common")
	if _, err := os.Stat(filepath.Join(common, "lex-bots.json")); err != nil {
		t.Errorf("V1 bots not written: %v", err)
	}
	if _, err := os.Stat(filepath.Join(common, "lex-v2-bots.json")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("lex-v2-bots.json: %v, want it absent", err)
	}
}

// TestBackupLexWriteError checks a failed write is returned, not dropped (it was, and nothing reported it)
func TestBackupLexWriteError(t *testing.T) {
	cb := ConnectBackup{
		Svc:             &fakeConnect{},
		TheWriter:       &failingWriter{},
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
	}
	if err := cb.backupLex(context.Background()); !errors.Is(err, errWriteFailed) {
		t.Errorf("backupLex() = %v, want it to wrap %v", err, errWriteFailed)
	}
}

// Fixture ARNs and names for the instance-wide restore tests
const (
	testFunctionA     = "arn:aws:lambda:us-east-1:000000000000:function:example-a"
	testFunctionB     = "arn:aws:lambda:us-east-1:000000000000:function:example-b"
	testFunctionC     = "arn:aws:lambda:us-east-1:000000000000:function:example-c"
	testOtherAliasArn = "arn:aws:lex:us-east-1:000000000000:bot-alias/EXAMPLEOTHER/EXAMPLEALIAS"
)

// writeCommon writes data as common/<name> in a backup folder of its own, beside a common/instance.json for instance
// (none when instance is ""), and returns its path
func writeCommon(t *testing.T, name, data, instance string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), testInstanceID, "common")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if instance != "" {
		if err := os.WriteFile(filepath.Join(dir, "instance.json"), []byte(`{"Id":"`+instance+`"}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	source := filepath.Join(dir, name)
	if err := os.WriteFile(source, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return source
}

// restoreCommonInto restores data, a common/ file of element's backed up from the test instance, in place into dst
func restoreCommonInto(t *testing.T, element ConnectElement, data string, dst *fakeConnect, newName string) error {
	t.Helper()
	return restoreCommon(t, element, data, dst, newName, false)
}

// restoreCommonRemovingExtras is restoreCommonInto with --remove-extras
func restoreCommonRemovingExtras(t *testing.T, element ConnectElement, data string, dst *fakeConnect) error {
	t.Helper()
	return restoreCommon(t, element, data, dst, "", true)
}

func restoreCommon(t *testing.T, element ConnectElement, data string, dst *fakeConnect, newName string,
	removeExtras bool) error {
	t.Helper()
	source := writeCommon(t, string(element)+jsonExtn, data, testInstanceID)
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: source, Element: element,
		NewName: newName, ConnectSvc: dst, RemoveExtras: removeExtras}
	return cr.Restore(context.Background())
}

// TestRestoreLambdasMatchesBackup restores functions A and B over an instance with B and C: A is associated, B left
// alone, and C kept, or with --remove-extras disassociated
func TestRestoreLambdasMatchesBackup(t *testing.T) {
	in := aws.String(testInstanceID)
	associateA := &connect.AssociateLambdaFunctionInput{InstanceId: in, FunctionArn: aws.String(testFunctionA)}
	for _, removeExtras := range []bool{false, true} {
		dst := &fakeConnect{commonFake: &fakeCommon{lambdas: []string{testFunctionB, testFunctionC}}}
		data := `["` + testFunctionA + `","` + testFunctionB + `"]`
		if err := restoreCommon(t, Lambdas, data, dst, "", removeExtras); err != nil {
			t.Fatal(err)
		}
		want := []interface{}{associateA}
		if removeExtras {
			want = append(want, &connect.DisassociateLambdaFunctionInput{InstanceId: in, FunctionArn: aws.String(testFunctionC)})
		}
		if !reflect.DeepEqual(dst.calls, want) {
			t.Errorf("restore calls, removeExtras %v\ngot:  %s\nwant: %s", removeExtras, describeCalls(dst.calls),
				describeCalls(want))
		}
	}
}

// TestRestoreLexBotsMatchBackup restores Lex V1 and V2 bots over an instance holding others, with --remove-extras:
// the backup's are associated and the others disassociated, a V1 bot matched by name and Region
func TestRestoreLexBotsMatchBackup(t *testing.T) {
	in := aws.String(testInstanceID)
	dst := &fakeConnect{commonFake: &fakeCommon{lexBots: []types.LexBot{
		{Name: aws.String("ExampleBot"), LexRegion: aws.String("us-west-2")},
	}}}
	if err := restoreCommonRemovingExtras(t, LexBots, `[{"LexRegion":"us-east-1","Name":"ExampleBot"}]`, dst); err != nil {
		t.Fatal(err)
	}
	want := []interface{}{
		&connect.AssociateLexBotInput{InstanceId: in, LexBot: &types.LexBot{Name: aws.String("ExampleBot"),
			LexRegion: aws.String("us-east-1")}},
		&connect.DisassociateLexBotInput{InstanceId: in, BotName: aws.String("ExampleBot"),
			LexRegion: aws.String("us-west-2")},
	}
	if !reflect.DeepEqual(dst.calls, want) {
		t.Errorf("V1 restore calls\ngot:  %s\nwant: %s", describeCalls(dst.calls), describeCalls(want))
	}

	dst = &fakeConnect{commonFake: &fakeCommon{lexV2Bots: []types.LexV2Bot{{AliasArn: aws.String(testOtherAliasArn)}}}}
	if err := restoreCommonRemovingExtras(t, LexV2Bots, `[{"AliasArn":"`+testLexV2AliasArn+`"}]`, dst); err != nil {
		t.Fatal(err)
	}
	want = []interface{}{
		&connect.AssociateBotInput{InstanceId: in, LexV2Bot: &types.LexV2Bot{AliasArn: aws.String(testLexV2AliasArn)}},
		&connect.DisassociateBotInput{InstanceId: in, LexV2Bot: &types.LexV2Bot{AliasArn: aws.String(testOtherAliasArn)}},
	}
	if !reflect.DeepEqual(dst.calls, want) {
		t.Errorf("V2 restore calls\ngot:  %s\nwant: %s", describeCalls(dst.calls), describeCalls(want))
	}
}

// TestRestoreAssociationsAlreadyDone checks Connect saying an association is already there, or already gone, counts
// as done
func TestRestoreAssociationsAlreadyDone(t *testing.T) {
	dst := &fakeConnect{
		commonFake: &fakeCommon{lambdas: []string{testFunctionC}},
		errs: map[string]error{
			"AssociateLambdaFunction":    &types.DuplicateResourceException{Message: aws.String("already associated")},
			"DisassociateLambdaFunction": &types.ResourceNotFoundException{Message: aws.String("not associated")},
		},
	}
	if err := restoreCommonRemovingExtras(t, Lambdas, `["`+testFunctionA+`"]`, dst); err != nil {
		t.Errorf("Restore() = %v, want nil", err)
	}
	if len(dst.calls) != 2 {
		t.Errorf("restore calls %s, want an associate and a disassociate", describeCalls(dst.calls))
	}
}

// conflictLambdas answers an associate with a conflict, listing the function from then on when added is set
type conflictLambdas struct {
	*fakeConnect
	added bool
}

func (f conflictLambdas) AssociateLambdaFunction(_ context.Context, in *connect.AssociateLambdaFunctionInput, _ ...func(*connect.Options)) (*connect.AssociateLambdaFunctionOutput, error) {
	if f.added {
		f.commonFake.lambdas = append(f.commonFake.lambdas, aws.ToString(in.FunctionArn))
	}
	return nil, &types.ResourceConflictException{Message: aws.String("fake: conflict")}
}

// TestRestoreAssociationsConflict checks a conflict counts as done only when the instance then lists the association
func TestRestoreAssociationsConflict(t *testing.T) {
	for _, added := range []bool{true, false} {
		dst := conflictLambdas{&fakeConnect{commonFake: &fakeCommon{lambdas: []string{testFunctionC}}}, added}
		cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Element: Lambdas, ConnectSvc: dst,
			Source: writeCommon(t, string(Lambdas)+jsonExtn, `["`+testFunctionA+`"]`, testInstanceID)}
		err := cr.Restore(context.Background())
		if added && err != nil || !added && (err == nil || !strings.Contains(err.Error(), "fake: conflict")) {
			t.Errorf("listed after the conflict %v: Restore() = %v", added, err)
		}
	}
}

// TestRestoreAssociationsGoOnPastFailure checks a refused associate is returned, naming the function, and the
// disassociate after it still goes ahead
func TestRestoreAssociationsGoOnPastFailure(t *testing.T) {
	denied := &types.AccessDeniedException{Message: aws.String("not authorized")}
	dst := &fakeConnect{
		commonFake: &fakeCommon{lambdas: []string{testFunctionC}},
		errs:       map[string]error{"AssociateLambdaFunction": denied},
	}
	err := restoreCommonRemovingExtras(t, Lambdas, `["`+testFunctionA+`"]`, dst)
	if !errors.Is(err, denied) || !strings.Contains(err.Error(), testFunctionA) {
		t.Errorf("Restore() = %v, want it to wrap %v and name %s", err, denied, testFunctionA)
	}
	if len(dst.calls) != 2 {
		t.Errorf("restore calls %s, want the failed associate and the disassociate", describeCalls(dst.calls))
	}
}

// TestRestoreAttributesOnlyChanged restores attributes over an instance where one matches, one differs and one isn't
// listed: only the last two are updated. Both refused (as the calling attributes are for a role denied them), each is
// still tried and both are returned.
func TestRestoreAttributesOnlyChanged(t *testing.T) {
	data := `[{"AttributeType":"CONTACTFLOW_LOGS","Value":"true"},{"AttributeType":"INBOUND_CALLS","Value":"true"},` +
		`{"AttributeType":"AUTO_RESOLVE_BEST_VOICES","Value":"false"}]`
	current := []types.Attribute{
		{AttributeType: types.InstanceAttributeTypeContactflowLogs, Value: aws.String("true")},
		{AttributeType: types.InstanceAttributeTypeInboundCalls, Value: aws.String("false")},
	}
	in := aws.String(testInstanceID)
	want := []interface{}{
		&connect.UpdateInstanceAttributeInput{InstanceId: in, AttributeType: types.InstanceAttributeTypeInboundCalls,
			Value: aws.String("true")},
		&connect.UpdateInstanceAttributeInput{InstanceId: in,
			AttributeType: types.InstanceAttributeTypeAutoResolveBestVoices, Value: aws.String("false")},
	}

	dst := &fakeConnect{commonFake: &fakeCommon{attributes: current}}
	if err := restoreCommonInto(t, Attributes, data, dst, ""); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(dst.calls, want) {
		t.Errorf("restore calls\ngot:  %s\nwant: %s", describeCalls(dst.calls), describeCalls(want))
	}

	denied := &types.AccessDeniedException{Message: aws.String("not authorized")}
	dst = &fakeConnect{commonFake: &fakeCommon{attributes: current},
		errs: map[string]error{"UpdateInstanceAttribute": denied}}
	err := restoreCommonInto(t, Attributes, data, dst, "")
	if !errors.Is(err, denied) || !strings.Contains(err.Error(), "INBOUND_CALLS") ||
		!strings.Contains(err.Error(), "AUTO_RESOLVE_BEST_VOICES") {
		t.Errorf("Restore() = %v, want it to wrap %v and name both attributes", err, denied)
	}
	if !reflect.DeepEqual(dst.calls, want) {
		t.Errorf("refused restore calls\ngot:  %s\nwant: %s", describeCalls(dst.calls), describeCalls(want))
	}
}

// TestRestoreCommonRefuses checks a common/ file that isn't the backup's list, or an item missing what restore sends,
// or --create, is refused before any call
func TestRestoreCommonRefuses(t *testing.T) {
	tests := []struct {
		element       ConnectElement
		data, newName string
	}{
		{Lambdas, `null`, ""},
		{Lambdas, `{"LambdaFunctions":[]}`, ""},
		{Lambdas, `[""]`, ""},
		{Lambdas, `[]`, "example-copy"},
		{LexBots, `{"LexRegion":"us-east-1","Name":"ExampleBot"}`, ""},
		{LexBots, `[{"Name":"ExampleBot"}]`, ""},
		{LexV2Bots, `[{"LexV2Bot":{"AliasArn":"` + testLexV2AliasArn + `"}}]`, ""},
		{Attributes, `[{"AttributeType":"CONTACTFLOW_LOGS"}]`, ""},
		{Attributes, `[{"Value":"true"}]`, ""},
		{Attributes, `null`, ""},
	}
	for _, tt := range tests {
		t.Run(string(tt.element)+" "+tt.data+" "+tt.newName, func(t *testing.T) {
			dst := &fakeConnect{}
			if err := restoreCommonInto(t, tt.element, tt.data, dst, tt.newName); err == nil {
				t.Error("Restore() = nil, want an error")
			}
			if len(dst.calls) != 0 {
				t.Errorf("calls %s, want none", describeCalls(dst.calls))
			}
		})
	}
}

// TestRestoreCommonRefusesOtherTypesFile checks a source not named as the type's own common/ file is refused before
// any call, an empty list included: restoring common/lex-bots.json's [] as lex-v2-bots with --remove-extras would
// disassociate every V2 bot
func TestRestoreCommonRefusesOtherTypesFile(t *testing.T) {
	for _, name := range []string{"lex-bots.json", "lambdas.json.bak", "example.json"} {
		source := writeCommon(t, name, "[]", testInstanceID)
		for _, element := range []ConnectElement{Lambdas, LexV2Bots, Attributes} {
			dst := &fakeConnect{}
			cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: source, Element: element,
				ConnectSvc: dst}
			if err := cr.Restore(context.Background()); err == nil {
				t.Errorf("restoring %s as %s: Restore() = nil, want an error", name, element)
			}
			if len(dst.calls) != 0 {
				t.Errorf("restoring %s as %s: calls %s, want none", name, element, describeCalls(dst.calls))
			}
		}
	}
}

// TestRestoreCommonRefusesOtherInstance checks a common/ file is refused before any call when the common/instance.json
// beside it names another instance, names none, or is missing: nothing in these files is matched by ID, so another
// instance's backup would replace this one's functions, bots and attributes
func TestRestoreCommonRefusesOtherInstance(t *testing.T) {
	for name, instance := range map[string]string{
		"another instance": "00000000-0000-0000-0000-0000000000ff",
		"no instance.json": "",
	} {
		for _, element := range []ConnectElement{Lambdas, LexBots, LexV2Bots, Attributes} {
			t.Run(name+"/"+string(element), func(t *testing.T) {
				dst := &fakeConnect{}
				cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID),
					Source: writeCommon(t, string(element)+jsonExtn, "[]", instance), Element: element, ConnectSvc: dst}
				if err := cr.Restore(context.Background()); err == nil {
					t.Error("Restore() = nil, want an error")
				}
				if len(dst.calls) != 0 {
					t.Errorf("calls %s, want none", describeCalls(dst.calls))
				}
			})
		}
	}
	// An instance.json with no Id
	dst := &fakeConnect{}
	source := writeCommon(t, "lambdas.json", "[]", testInstanceID)
	if err := os.WriteFile(filepath.Join(filepath.Dir(source), "instance.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: source, Element: Lambdas, ConnectSvc: dst}
	if err := cr.Restore(context.Background()); err == nil || len(dst.calls) != 0 {
		t.Errorf("instance.json without an Id: Restore() = %v, calls %s, want an error and none", err,
			describeCalls(dst.calls))
	}
}

// roundTripCommon is the round trip's source instance's Lambda functions, Lex bots and attributes: none of them is a
// fresh fakeConnect's, so restoring them there associates or sets every one and keeps the fresh instance's own (the
// round trip restores without --remove-extras)
func roundTripCommon() *fakeCommon {
	return &fakeCommon{
		lambdas:   []string{testFunctionA, testFunctionB},
		lexBots:   []types.LexBot{{Name: aws.String("ExampleSourceBot"), LexRegion: aws.String("us-east-1")}},
		lexV2Bots: []types.LexV2Bot{{AliasArn: aws.String(testOtherAliasArn)}},
		attributes: []types.Attribute{
			{AttributeType: types.InstanceAttributeTypeContactflowLogs, Value: aws.String("false")},
			{AttributeType: types.InstanceAttributeTypeAutoResolveBestVoices, Value: aws.String("true")},
		},
	}
}

// wantRestoreCommon are wantRestore's instance-wide types: each restores in place only
var wantRestoreCommon = map[ConnectElement]func(t *testing.T, src *fakeConnect, newName string) []interface{}{
	// The fresh instance has the same defaults: nothing changes (TestRestoreDefaultVocabularies has the rest)
	DefaultVocabularies: func(*testing.T, *fakeConnect, string) []interface{} { return nil },
	Lambdas: func(t *testing.T, src *fakeConnect, _ string) []interface{} {
		ctx, in := context.Background(), aws.String(testInstanceID)
		out, err := src.ListLambdaFunctions(ctx, &connect.ListLambdaFunctionsInput{})
		if err != nil {
			t.Fatal(err)
		}
		var calls []interface{}
		for _, f := range out.LambdaFunctions {
			calls = append(calls, &connect.AssociateLambdaFunctionInput{InstanceId: in, FunctionArn: aws.String(f)})
		}
		return calls
	},
	LexBots: func(t *testing.T, src *fakeConnect, _ string) []interface{} {
		ctx, in := context.Background(), aws.String(testInstanceID)
		out, err := src.ListLexBots(ctx, &connect.ListLexBotsInput{})
		if err != nil {
			t.Fatal(err)
		}
		var calls []interface{}
		for _, b := range out.LexBots {
			calls = append(calls, &connect.AssociateLexBotInput{InstanceId: in,
				LexBot: &types.LexBot{Name: b.Name, LexRegion: b.LexRegion}})
		}
		return calls
	},
	LexV2Bots: func(t *testing.T, src *fakeConnect, _ string) []interface{} {
		ctx, in := context.Background(), aws.String(testInstanceID)
		out, err := src.ListBots(ctx, &connect.ListBotsInput{LexVersion: types.LexVersionV2})
		if err != nil {
			t.Fatal(err)
		}
		var calls []interface{}
		for _, b := range out.LexBots {
			calls = append(calls, &connect.AssociateBotInput{InstanceId: in,
				LexV2Bot: &types.LexV2Bot{AliasArn: b.LexV2Bot.AliasArn}})
		}
		return calls
	},
	Attributes: func(t *testing.T, src *fakeConnect, _ string) []interface{} {
		in := aws.String(testInstanceID)
		out, err := src.ListInstanceAttributes(context.Background(), &connect.ListInstanceAttributesInput{})
		if err != nil {
			t.Fatal(err)
		}
		var calls []interface{}
		for _, a := range out.Attributes {
			calls = append(calls, &connect.UpdateInstanceAttributeInput{InstanceId: in, AttributeType: a.AttributeType,
				Value: a.Value})
		}
		return calls
	},
}
