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

// TestBackupRulesReadBack reads back each rule's file as the rule DescribeRule gave: its trigger, function, actions
// (and the flow and user they name) and tags
func TestBackupRulesReadBack(t *testing.T) {
	out, _, err := backupFake(t, &fakeConnect{})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range testRules() {
		t.Run(aws.ToString(want.Name), func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join(out, testInstanceID, string(Rules), aws.ToString(want.Name)+jsonExtn))
			if err != nil {
				t.Fatal(err)
			}
			var got types.Rule
			if err := decodeBackup(data, &got); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("rule read back\ngot:  %s\nwant: %s", dump(reflect.ValueOf(got)), dump(reflect.ValueOf(want)))
			}
		})
	}
}

// TestBackupRuleNoAnswer checks a describe that answers without a rule fails each rule, counted as failed and written
// nowhere, and the backup goes on
func TestBackupRuleNoAnswer(t *testing.T) {
	out, cb, err := backupFake(t, &fakeConnect{noRule: true})
	if want := "Connect returned no rule"; err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("Backup() = %v, want an error saying %q", err, want)
	}
	if n := len(testRules()); cb.tally.failed[Rules] != n {
		t.Errorf("rules: %d failed, want %d", cb.tally.failed[Rules], n)
	}
	if got, want := listFiles(t, out), goldenWithout(t, "rules/"); !slices.Equal(got, want) {
		t.Errorf("files written\ngot:  %q\nwant: %q", got, want)
	}
}

// TestBackupRuleDeleted checks rules gone between being listed and described are skipped, not failed: the backup
// succeeds without them
func TestBackupRuleDeleted(t *testing.T) {
	out, cb, err := backupFake(t, failing("DescribeRule",
		&types.ResourceNotFoundException{Message: aws.String("the resource was not found")}))
	if err != nil {
		t.Fatalf("Backup() = %v, want nil: the rules are skipped", err)
	}
	if n := len(testRules()); cb.tally.skipped[Rules] != n || cb.tally.failed[Rules] != 0 {
		t.Errorf("rules: %d skipped, %d failed, want %d and 0", cb.tally.skipped[Rules], cb.tally.failed[Rules], n)
	}
	if got, want := listFiles(t, out), goldenWithout(t, "rules/"); !slices.Equal(got, want) {
		t.Errorf("files written\ngot:  %q\nwant: %q", got, want)
	}
}

// copyBackupWith copies the golden backup into a new folder, rewrites the file of element named name with edit
// applied to it, as a T, and returns the file's path
func copyBackupWith[T any](t *testing.T, element ConnectElement, name string, edit func(*T)) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(goldenBackup)); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, string(element), name+jsonExtn)
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var v T
	if err := decodeBackup(data, &v); err != nil {
		t.Fatal(err)
	}
	edit(&v)
	if data, err = encodeBackup(v); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

// noSourceIDs fails when a write names the source instance or any of its objects
func noSourceIDs(t *testing.T, writes []any) {
	t.Helper()
	for _, w := range writes {
		b, err := json.Marshal(w)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), sourceIDPrefix) {
			t.Errorf("%T names the source instance or one of its objects: %s", w, b)
		}
	}
}

// TestRestoreRuleIntoAnotherInstance restores a rule over the target's of its name: its conditions' queue, by ID and
// by ARN, and task template, by ID, its task's flow, its notification's users and its automated evaluation's form become the target's
func TestRestoreRuleIntoAnotherInstance(t *testing.T) {
	queueARN := testInstanceArn + "/queue/" + testQueueID
	// The ID in another service's ARN isn't one of Connect's
	const otherServiceARN = "arn:aws:wisdom:us-east-1:000000000000:assistant/11111111-1111-1111-1111-1111111111fe"
	source := copyBackupWith(t, Rules, "example-rule", func(r *types.Rule) {
		r.Function = aws.String(`{"Operands":["` + testQueueID + `","` + queueARN + `","queue:` + testQueueID + `","` +
			testTaskTemplateID + `","` + otherServiceARN + `"]}`)
		r.Actions[1].SendNotificationAction.Exclusion = &types.NotificationRecipientType{UserIds: []string{testUserID}}
		r.Actions = append(r.Actions, types.RuleAction{ActionType: types.ActionTypeSubmitAutoEvaluation,
			SubmitAutoEvaluationAction: &types.SubmitAutoEvaluationActionDefinition{
				EvaluationFormId: aws.String(testEvaluationFormID)}})
	})
	target := targetFrom(t, Rules, Flows, Users, Queues, EvaluationForms, TaskTemplates)
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: source, Element: Rules,
		ConnectSvc: target}
	if err := cr.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if names := target.writeNames(); !slices.Equal(names, []string{"UpdateRule", "TagResource"}) {
		t.Fatalf("calls %q, want the rule updated and tagged", names)
	}
	noSourceIDs(t, target.writes)
	in := target.writes[0].(*connect.UpdateRuleInput)
	if aws.ToString(in.RuleId) != targetID(testRuleID) {
		t.Errorf("updated rule %s, want the target's %s", aws.ToString(in.RuleId), targetID(testRuleID))
	}
	want := `{"Operands":["` + targetID(testQueueID) + `","` + targetInstanceArn + "/queue/" + targetID(testQueueID) +
		`","queue:` + targetID(testQueueID) + `","` + targetID(testTaskTemplateID) + `","` + otherServiceARN + `"]}`
	if got := aws.ToString(in.Function); got != want {
		t.Errorf("rule's conditions\ngot:  %s\nwant: %s", got, want)
	}
	if got := ruleRefs(in.Actions); !slices.Equal(got, []string{targetID(testFlowID), targetID(testUserID)}) {
		t.Errorf("rule's flow and user %q, want the target's", got)
	}
	if got := in.Actions[1].SendNotificationAction.Exclusion.UserIds; !slices.Equal(got, []string{targetID(testUserID)}) {
		t.Errorf("rule's excluded users %q, want the target's", got)
	}
	if got := aws.ToString(in.Actions[2].SubmitAutoEvaluationAction.EvaluationFormId); got != targetID(testEvaluationFormID) {
		t.Errorf("rule's evaluation form %s, want the target's %s", got, targetID(testEvaluationFormID))
	}
}

// TestRestoreRuleUnmappable checks a rule naming what restore can't map into another instance is refused before
// anything changes, saying what: an ID in its conditions the backup has no object for, a
// Cases action, a third-party event source with --create, or a rule the target hasn't
func TestRestoreRuleUnmappable(t *testing.T) {
	const unknown = "00000000-0000-0000-0000-0000000000ff"
	for name, tt := range map[string]struct {
		edit    func(*types.Rule)
		create  string
		missing bool
		want    string
	}{
		"unknown ID": {edit: func(r *types.Rule) { r.Function = aws.String(`{"Operands":["` + unknown + `"]}`) },
			want: unknown},
		"Cases action": {edit: func(r *types.Rule) {
			r.Actions = append(r.Actions, types.RuleAction{ActionType: types.ActionTypeCreateCase,
				CreateCaseAction: &types.CreateCaseActionDefinition{TemplateId: aws.String("example-template")}})
		}, want: "Cases templates or fields"},
		"integration event source": {edit: func(r *types.Rule) {
			r.TriggerEventSource.IntegrationAssociationId = aws.String("example-association")
		}, create: "example-copy", want: "integration association"},
		"not in the target": {edit: func(*types.Rule) {}, missing: true, want: `--create "example-rule"`},
	} {
		t.Run(name, func(t *testing.T) {
			source := copyBackupWith(t, Rules, "example-rule", tt.edit)
			elements := []ConnectElement{Rules, Flows, Users}
			if tt.missing {
				elements = elements[1:]
			}
			target := targetFrom(t, elements...)
			cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: source, Element: Rules,
				NewName: tt.create, ConnectSvc: target}
			err := cr.Restore(context.Background())
			if !errors.Is(err, ErrUnmapped) || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Restore() = %v, want ErrUnmapped naming %q", err, tt.want)
			}
			if len(target.writes) != 0 {
				t.Errorf("changed the instance: %q", target.writeNames())
			}
		})
	}
}

// TestRestoreRuleSameInstanceKeepsIDs checks a restore into the instance the backup came from sends the rule's
// conditions as they are, an ID the backup has no object for included
func TestRestoreRuleSameInstanceKeepsIDs(t *testing.T) {
	function := `{"Operands":["00000000-0000-0000-0000-0000000000ff"]}`
	source := copyBackupWith(t, Rules, "example-rule", func(r *types.Rule) { r.Function = aws.String(function) })
	dst := &fakeConnect{}
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: source, Element: Rules, ConnectSvc: dst}
	if err := cr.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	in, ok := dst.calls[0].(*connect.UpdateRuleInput)
	if !ok || aws.ToString(in.Function) != function || aws.ToString(in.RuleId) != testRuleID {
		t.Errorf("calls %s, want the rule updated with its conditions as they are", describeCalls(dst.calls))
	}
}
