package connect_backup

import (
	"bytes"
	"context"
	"errors"
	"log"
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

// TestBackupEvaluationFormsReadBack reads back each evaluation form's file as the form DescribeEvaluationForm gave,
// its items (unions of sections and questions, and the questions' kinds) included, and checks the version described
// was the active one, or the latest for a form never activated
func TestBackupEvaluationFormsReadBack(t *testing.T) {
	fake := &fakeConnect{}
	out, _, err := backupFake(t, fake)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []types.EvaluationForm{testEvaluationForm(1), testDraftEvaluationForm()} {
		t.Run(aws.ToString(want.Title), func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join(out, testInstanceID, string(EvaluationForms),
				aws.ToString(want.EvaluationFormId)+jsonExtn))
			if err != nil {
				t.Fatal(err)
			}
			var got types.EvaluationForm
			if err := decodeBackup(data, &got); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("evaluation form read back\ngot:  %s\nwant: %s", dump(reflect.ValueOf(got)),
					dump(reflect.ValueOf(want)))
			}
		})
	}
	// The first form is active at version 1 with a draft version 2; the second has only its latest, a draft
	if want := []int32{1, 1}; !slices.Equal(fake.describedFormVersions, want) {
		t.Errorf("versions described = %v, want %v", fake.describedFormVersions, want)
	}
}

// TestBackupEvaluationFormFails checks a describe that answers without a form, or with an item of a kind this version
// doesn't know, fails each form, counted as failed and written nowhere, and the backup goes on
func TestBackupEvaluationFormFails(t *testing.T) {
	for name, tt := range map[string]struct {
		fake *fakeConnect
		want string
	}{
		"no form": {&fakeConnect{noEvaluationForm: true}, "Connect returned no evaluation form"},
		"unknown item": {&fakeConnect{evaluationFormItems: []types.EvaluationFormItem{
			&types.UnknownUnionMember{Tag: "Future"}}}, "a kind this version can't back up"},
	} {
		t.Run(name, func(t *testing.T) {
			out, cb, err := backupFake(t, tt.fake)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Backup() = %v, want an error saying %q", err, tt.want)
			}
			if n := len(testEvaluationFormPages()); cb.tally.failed[EvaluationForms] != n {
				t.Errorf("evaluation forms: %d failed, want %d", cb.tally.failed[EvaluationForms], n)
			}
			if got, want := listFiles(t, out), goldenWithout(t, "evaluation-forms/"); !slices.Equal(got, want) {
				t.Errorf("files written\ngot:  %q\nwant: %q", got, want)
			}
		})
	}
}

// TestBackupEvaluationFormDeleted checks forms gone between being listed and described are skipped, not failed: the
// backup succeeds without them
func TestBackupEvaluationFormDeleted(t *testing.T) {
	out, cb, err := backupFake(t, failing("DescribeEvaluationForm",
		&types.ResourceNotFoundException{Message: aws.String("the resource was not found")}))
	if err != nil {
		t.Fatalf("Backup() = %v, want nil: the forms are skipped", err)
	}
	n := len(testEvaluationFormPages())
	if cb.tally.skipped[EvaluationForms] != n || cb.tally.failed[EvaluationForms] != 0 {
		t.Errorf("evaluation forms: %d skipped, %d failed, want %d and 0", cb.tally.skipped[EvaluationForms],
			cb.tally.failed[EvaluationForms], n)
	}
	if got, want := listFiles(t, out), goldenWithout(t, "evaluation-forms/"); !slices.Equal(got, want) {
		t.Errorf("files written\ngot:  %q\nwant: %q", got, want)
	}
}

// TestEvaluationFormUnionsListed checks every union an evaluation form holds is listed in unions
func TestEvaluationFormUnionsListed(t *testing.T) {
	checkUnionsListed(t, types.EvaluationForm{})
}

// checkUnionsListed walks each value's type, and the types its unions' members hold, and checks every union in it is
// listed in unions: one that isn't would be written as its value, which can't be read back
func checkUnionsListed(t *testing.T, values ...any) {
	t.Helper()
	seen := map[reflect.Type]bool{}
	var walk func(reflect.Type, string)
	walk = func(rt reflect.Type, path string) {
		for rt.Kind() == reflect.Pointer || rt.Kind() == reflect.Slice || rt.Kind() == reflect.Map {
			rt = rt.Elem()
		}
		if seen[rt] {
			return
		}
		seen[rt] = true
		switch rt.Kind() {
		case reflect.Interface:
			u, ok := unions[rt]
			if !ok {
				t.Errorf("%s: union %s isn't listed in unions", path, rt)
				return
			}
			for name, member := range u.byName {
				walk(member, path+"|"+name)
			}
		case reflect.Struct:
			for i := 0; i < rt.NumField(); i++ {
				if f := rt.Field(i); f.PkgPath == "" {
					walk(f.Type, path+"."+f.Name)
				}
			}
		}
	}
	for _, v := range values {
		walk(reflect.TypeOf(v), reflect.TypeOf(v).Name())
	}
}

// TestEvaluationFormUnionsRoundTrip writes and reads back an item of every kind each evaluation form union has, as an
// object named for its kind
func TestEvaluationFormUnionsRoundTrip(t *testing.T) {
	enablement := &types.EvaluationFormItemEnablementConfiguration{
		Action: types.EvaluationFormItemEnablementActionEnable,
		Condition: &types.EvaluationFormItemEnablementCondition{
			Operands: []types.EvaluationFormItemEnablementConditionOperand{
				&types.EvaluationFormItemEnablementConditionOperandMemberExpression{
					Value: types.EvaluationFormItemEnablementExpression{
						Source: &types.EvaluationFormItemEnablementSource{RefId: aws.String("question1")},
					},
				},
				&types.EvaluationFormItemEnablementConditionOperandMemberCondition{
					Value: types.EvaluationFormItemEnablementCondition{},
				},
			},
		},
	}
	items := []types.EvaluationFormItem{
		&types.EvaluationFormItemMemberSection{Value: types.EvaluationFormSection{
			RefId: aws.String("section1"),
			Items: []types.EvaluationFormItem{
				&types.EvaluationFormItemMemberQuestion{Value: types.EvaluationFormQuestion{
					RefId: aws.String("question1"),
					QuestionTypeProperties: &types.EvaluationFormQuestionTypePropertiesMemberNumeric{
						Value: types.EvaluationFormNumericQuestionProperties{
							MaxValue: 5,
							Automation: &types.EvaluationFormNumericQuestionAutomationMemberPropertyValue{
								Value: types.NumericQuestionPropertyValueAutomation{
									Label: types.NumericQuestionPropertyAutomationLabelOverallCustomerSentimentScore,
								},
							},
						},
					},
				}},
				&types.EvaluationFormItemMemberQuestion{Value: types.EvaluationFormQuestion{
					RefId: aws.String("question2"),
					QuestionTypeProperties: &types.EvaluationFormQuestionTypePropertiesMemberNumeric{
						Value: types.EvaluationFormNumericQuestionProperties{
							Automation: &types.EvaluationFormNumericQuestionAutomationMemberAnswerSource{
								Value: types.EvaluationFormQuestionAutomationAnswerSource{
									SourceType: types.EvaluationFormQuestionAutomationAnswerSourceTypeContactLensData,
								},
							},
						},
					},
				}},
				&types.EvaluationFormItemMemberQuestion{Value: types.EvaluationFormQuestion{
					RefId: aws.String("question3"),
					QuestionTypeProperties: &types.EvaluationFormQuestionTypePropertiesMemberSingleSelect{
						Value: types.EvaluationFormSingleSelectQuestionProperties{
							Automation: &types.EvaluationFormSingleSelectQuestionAutomation{
								Options: []types.EvaluationFormSingleSelectQuestionAutomationOption{
									&types.EvaluationFormSingleSelectQuestionAutomationOptionMemberRuleCategory{
										Value: types.SingleSelectQuestionRuleCategoryAutomation{
											Category: aws.String("example"), OptionRefId: aws.String("option1"),
										},
									},
									&types.EvaluationFormSingleSelectQuestionAutomationOptionMemberAutomationRule{
										Value: types.SingleSelectQuestionAutomationRule{},
									},
								},
							},
						},
					},
				}},
				&types.EvaluationFormItemMemberQuestion{Value: types.EvaluationFormQuestion{
					RefId:      aws.String("question4"),
					Enablement: enablement,
					QuestionTypeProperties: &types.EvaluationFormQuestionTypePropertiesMemberMultiSelect{
						Value: types.EvaluationFormMultiSelectQuestionProperties{
							Automation: &types.EvaluationFormMultiSelectQuestionAutomation{
								Options: []types.EvaluationFormMultiSelectQuestionAutomationOption{
									&types.EvaluationFormMultiSelectQuestionAutomationOptionMemberRuleCategory{
										Value: types.MultiSelectQuestionRuleCategoryAutomation{
											Category: aws.String("example"), OptionRefIds: []string{"option1"},
										},
									},
								},
							},
						},
					},
				}},
				&types.EvaluationFormItemMemberQuestion{Value: types.EvaluationFormQuestion{
					RefId: aws.String("question5"),
					QuestionTypeProperties: &types.EvaluationFormQuestionTypePropertiesMemberText{
						Value: types.EvaluationFormTextQuestionProperties{},
					},
				}},
			},
		}},
	}
	want := types.EvaluationForm{EvaluationFormId: aws.String(testEvaluationFormID), Items: items}
	data, err := encodeBackup(want)
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{`"Section":`, `"Question":`, `"Numeric":`, `"SingleSelect":`, `"MultiSelect":`,
		`"Text":`, `"PropertyValue":`, `"AnswerSource":`, `"RuleCategory":`, `"AutomationRule":`, `"Expression":`,
		`"Condition":`} {
		if !strings.Contains(string(data), kind) {
			t.Errorf("written form has no %s\n%s", kind, data)
		}
	}
	var got types.EvaluationForm
	if err := decodeBackup(data, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("evaluation form read back\ngot:  %s\nwant: %s", dump(reflect.ValueOf(got)), dump(reflect.ValueOf(want)))
	}

	// A kind the file names that this version doesn't know, or a union object with more than one member, is an error
	for _, bad := range []string{`{"Items":[{"Future":{}}]}`, `{"Items":[{"Section":{},"Question":{}}]}`} {
		if err := decodeBackup([]byte(bad), &types.EvaluationForm{}); err == nil {
			t.Errorf("decodeBackup(%s) gave no error", bad)
		}
	}
}

// TestRestoreEvaluationFormIntoAnotherInstance restores the active form over the target's of its title: a new version
// of the target's (its latest is locked), with the review notification's user mapped, then activated and tagged
func TestRestoreEvaluationFormIntoAnotherInstance(t *testing.T) {
	source := copyBackupWith(t, EvaluationForms, testEvaluationFormID, func(f *types.EvaluationForm) {
		f.ReviewConfiguration = &types.EvaluationReviewConfiguration{EligibilityDays: 7,
			ReviewNotificationRecipients: []types.EvaluationReviewNotificationRecipient{{
				Type:  types.EvaluationReviewNotificationRecipientTypeUserId,
				Value: &types.EvaluationReviewNotificationRecipientValue{UserId: aws.String(testUserID)}}}}
	})
	target := targetFrom(t, EvaluationForms, Users)
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: source, Element: EvaluationForms,
		ConnectSvc: target}
	if err := cr.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if names := target.writeNames(); !slices.Equal(names, []string{"UpdateEvaluationForm", "ActivateEvaluationForm",
		"TagResource"}) {
		t.Fatalf("calls %q, want the form updated, activated and tagged", names)
	}
	noSourceIDs(t, target.writes)
	in := target.writes[0].(*connect.UpdateEvaluationFormInput)
	if aws.ToString(in.EvaluationFormId) != targetID(testEvaluationFormID) || in.EvaluationFormVersion != 1 ||
		!aws.ToBool(in.CreateNewVersion) {
		t.Errorf("updated form %s version %d (new version %v), want a new version of the target's %s version 1",
			aws.ToString(in.EvaluationFormId), in.EvaluationFormVersion, aws.ToBool(in.CreateNewVersion),
			targetID(testEvaluationFormID))
	}
	if !reflect.DeepEqual(in.Items, testEvaluationForm(1).Items) {
		t.Errorf("form's items %s, want the backup's", dump(reflect.ValueOf(in.Items)))
	}
	if got := aws.ToString(in.ReviewConfiguration.ReviewNotificationRecipients[0].Value.UserId); got != targetID(testUserID) {
		t.Errorf("review notification goes to user %s, want the target's %s", got, targetID(testUserID))
	}
	if a := target.writes[1].(*connect.ActivateEvaluationFormInput); a.EvaluationFormVersion != 2 {
		t.Errorf("activated version %d, want the new version, 2", a.EvaluationFormVersion)
	}
}

// TestRestoreEvaluationFormFails checks a failed update activates nothing, a failed activation is returned naming the
// form and version, and a form the target hasn't is refused, saying to use --create
func TestRestoreEvaluationFormFails(t *testing.T) {
	source := copyBackupWith(t, EvaluationForms, testEvaluationFormID, func(f *types.EvaluationForm) {
		f.Description = aws.String("another description") // the instance's own would need no update
	})
	for _, tt := range []struct{ method, want string }{
		{"UpdateEvaluationForm", "could not update evaluation form"},
		{"ActivateEvaluationForm", `could not activate evaluation form "example-evaluation-form" version 2`},
	} {
		dst := failing(tt.method, errBoom)
		cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: source, Element: EvaluationForms,
			ConnectSvc: dst}
		err := cr.Restore(context.Background())
		if !errors.Is(err, errBoom) || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s fails: Restore() = %v, want %q", tt.method, err, tt.want)
		}
		for _, c := range dst.calls {
			if _, ok := c.(*connect.TagResourceInput); ok {
				t.Errorf("%s fails: tagged anyway", tt.method)
			}
			if _, ok := c.(*connect.ActivateEvaluationFormInput); ok && tt.method == "UpdateEvaluationForm" {
				t.Error("activated after the update failed")
			}
		}
	}

	empty := &fakeTarget{objects: map[ConnectElement][]objectRef{}}
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: source, Element: EvaluationForms,
		ConnectSvc: empty}
	if err := cr.Restore(context.Background()); !errors.Is(err, ErrUnmapped) ||
		!strings.Contains(err.Error(), `--create "example-evaluation-form"`) {
		t.Errorf("Restore() = %v, want ErrUnmapped saying to use --create", err)
	}
	if len(empty.writes) != 0 {
		t.Errorf("changed the instance: %q", empty.writeNames())
	}
}

// formVersions is the fake instance with the versions of one evaluation form given, the last of them its latest
type formVersions struct {
	*fakeConnect
	versions []types.EvaluationForm
}

func (f *formVersions) DescribeEvaluationForm(_ context.Context, in *connect.DescribeEvaluationFormInput, _ ...func(*connect.Options)) (*connect.DescribeEvaluationFormOutput, error) {
	if in.EvaluationFormVersion == nil {
		return &connect.DescribeEvaluationFormOutput{EvaluationForm: &f.versions[len(f.versions)-1]}, nil
	}
	for i := range f.versions {
		if f.versions[i].EvaluationFormVersion == *in.EvaluationFormVersion {
			return &connect.DescribeEvaluationFormOutput{EvaluationForm: &f.versions[i]}, nil
		}
	}
	return nil, &types.ResourceNotFoundException{Message: aws.String("fake: no such evaluation form version")}
}

// ListEvaluationForms lists the form in two pages, the first empty, with its active version
func (f *formVersions) ListEvaluationForms(_ context.Context, in *connect.ListEvaluationFormsInput, _ ...func(*connect.Options)) (*connect.ListEvaluationFormsOutput, error) {
	if in.NextToken == nil {
		return &connect.ListEvaluationFormsOutput{NextToken: aws.String("1")}, nil
	}
	s := types.EvaluationFormSummary{EvaluationFormId: f.versions[0].EvaluationFormId, Title: f.versions[0].Title,
		LatestVersion: f.versions[len(f.versions)-1].EvaluationFormVersion}
	for i := range f.versions {
		if f.versions[i].Status == types.EvaluationFormVersionStatusActive {
			s.ActiveVersion = &f.versions[i].EvaluationFormVersion
		}
	}
	return &connect.ListEvaluationFormsOutput{EvaluationFormSummaryList: []types.EvaluationFormSummary{s}}, nil
}

// TestRestoreEvaluationFormVersions restores the backed-up active form (version 1) over forms with different versions:
// one that has it as its active version already is left alone, any newer draft included; otherwise a locked latest
// version gets a new one after it, and an unlocked draft is overwritten, with a warning. A backed-up draft is sent as
// one and not activated.
func TestRestoreEvaluationFormVersions(t *testing.T) {
	const active, draft = types.EvaluationFormVersionStatusActive, types.EvaluationFormVersionStatusDraft
	version := func(n int32, status types.EvaluationFormVersionStatus, locked, changed bool) types.EvaluationForm {
		f := testEvaluationForm(1)
		f.EvaluationFormVersion, f.Status, f.Locked = n, status, locked
		if changed {
			f.Description = aws.String("changed since")
		}
		return f
	}
	for _, tt := range []struct {
		name     string
		versions []types.EvaluationForm
		draft    bool   // the backed-up version was a draft
		updated  int32  // the version updated, 0 for none
		newOne   bool   // as a new version
		warning  string // in the log
	}{
		{name: "active as backed up", versions: []types.EvaluationForm{version(1, active, true, false)}},
		{name: "active again as a later version", versions: []types.EvaluationForm{version(1, draft, true, false),
			version(2, draft, true, true), version(3, active, true, false)}},
		{name: "active under a newer draft", versions: []types.EvaluationForm{version(1, active, true, false),
			version(2, draft, false, true)}},
		{name: "active again as a later version, under a newer draft", versions: []types.EvaluationForm{
			version(1, draft, true, false), version(3, active, true, false), version(4, draft, false, true)}},
		{name: "changed since", versions: []types.EvaluationForm{version(1, draft, true, false),
			version(2, active, true, true)}, updated: 2, newOne: true},
		{name: "deactivated", versions: []types.EvaluationForm{version(1, draft, true, false)}, updated: 1, newOne: true},
		{name: "changed since, with a newer draft", versions: []types.EvaluationForm{version(1, draft, true, false),
			version(2, active, true, true), version(3, draft, false, true)}, updated: 3,
			warning: `evaluation form "example-evaluation-form": its draft, version 3, isn't in the backup`},
		{name: "no version of the backup's number", versions: []types.EvaluationForm{version(2, draft, false, true)},
			updated: 2, warning: "its draft, version 2"},
		{name: "a draft over a draft", draft: true, versions: []types.EvaluationForm{version(1, draft, false, true)},
			updated: 1},
		{name: "a draft over a newer one", draft: true, versions: []types.EvaluationForm{version(1, draft, true, false),
			version(3, draft, false, true)}, updated: 3, warning: "its draft, version 3, isn't in the backup"},
		{name: "a draft as backed up", draft: true, versions: []types.EvaluationForm{version(1, draft, false, false)}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var logs bytes.Buffer
			log.SetOutput(&logs)
			t.Cleanup(func() { log.SetOutput(os.Stderr) })
			source := copyBackupWith(t, EvaluationForms, testEvaluationFormID, func(f *types.EvaluationForm) {
				f.Tags = nil
				if tt.draft {
					f.Status = draft
				}
			})
			dst := &formVersions{fakeConnect: &fakeConnect{}, versions: tt.versions}
			cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: source, Element: EvaluationForms,
				ConnectSvc: dst}
			if err := cr.Restore(context.Background()); err != nil {
				t.Fatal(err)
			}
			if tt.warning == "" && strings.Contains(logs.String(), "Warning") ||
				!strings.Contains(logs.String(), tt.warning) {
				t.Errorf("log %q, want the warning %q", logs.String(), tt.warning)
			}
			if tt.updated == 0 {
				if len(dst.calls) != 0 {
					t.Errorf("calls %s, want none", describeCalls(dst.calls))
				}
				return
			}
			want := 2
			if tt.draft {
				want = 1 // not activated
			}
			if len(dst.calls) != want {
				t.Fatalf("calls %s, want %d", describeCalls(dst.calls), want)
			}
			in := dst.calls[0].(*connect.UpdateEvaluationFormInput)
			if in.EvaluationFormVersion != tt.updated || aws.ToBool(in.CreateNewVersion) != tt.newOne || in.AsDraft != tt.draft {
				t.Errorf("updated version %d, new version %v, as a draft %v; want %d, %v and %v", in.EvaluationFormVersion,
					aws.ToBool(in.CreateNewVersion), in.AsDraft, tt.updated, tt.newOne, tt.draft)
			}
		})
	}
}

// TestCheckMissingSameTitle checks a backup with two evaluation forms of one title isn't refused in the instance it
// came from, where each is matched by its ID, and is in another, where neither can be told from the other
func TestCheckMissingSameTitle(t *testing.T) {
	source := copyBackupWith(t, EvaluationForms, testDraftEvaluationFormID, func(f *types.EvaluationForm) {
		f.Title = aws.String("example-evaluation-form")
	})
	check := func(instance string, target *fakeTarget) error {
		cr := ConnectRestore{ConnectInstanceId: aws.String(instance), Source: filepath.Dir(filepath.Dir(source)),
			ConnectSvc: target, all: true}
		return cr.checkMissing(context.Background(), cr.mapper(aws.String(testInstanceArn)))
	}

	other := targetFrom(t, append(slices.Clone(restorable), notRestorable...)...)
	if err := check(targetInstanceID, other); !errors.Is(err, ErrUnmapped) ||
		!strings.Contains(err.Error(), `the backup has 2 of evaluation forms "example-evaluation-form"`) {
		t.Errorf("into another instance: %v, want ErrUnmapped naming the title", err)
	}

	same := targetFrom(t, append(slices.Clone(restorable), notRestorable...)...)
	for element, objects := range same.objects {
		for i := range objects {
			if element == PredefinedAttributes {
				continue // named, with no ID
			}
			objects[i].id = "00000000" + objects[i].id[8:]
			if element == EvaluationForms {
				objects[i].own = "example-evaluation-form"
			}
		}
	}
	if err := check(testInstanceID, same); err != nil {
		t.Errorf("into the same instance: %v, want nil", err)
	}
}

// TestRestoreEvaluationFormActiveElsewhere checks a form of another instance whose active version is the backed-up one
// is left alone, whatever its number, with its newer draft
func TestRestoreEvaluationFormActiveElsewhere(t *testing.T) {
	active, draft := testEvaluationForm(1), testEvaluationForm(2)
	active.EvaluationFormVersion, draft.EvaluationFormVersion = 7, 8
	draft.Description = aws.String("the target's draft")
	id := aws.String(targetID(testEvaluationFormID))
	active.EvaluationFormId, draft.EvaluationFormId = id, id
	dst := &formVersions{fakeConnect: &fakeConnect{}, versions: []types.EvaluationForm{active, draft}}
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, ConnectSvc: dst, Element: EvaluationForms,
		Source: copyBackupWith(t, EvaluationForms, testEvaluationFormID, func(f *types.EvaluationForm) { f.Tags = nil })}
	if err := cr.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(dst.calls) != 0 {
		t.Errorf("calls %s, want none", describeCalls(dst.calls))
	}
}

// TestRestoreEvaluationFormDraftElsewhere checks another instance's own draft isn't overwritten without a warning when
// its version number happens to be the backed-up draft's
func TestRestoreEvaluationFormDraftElsewhere(t *testing.T) {
	var logs bytes.Buffer
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	draft := testEvaluationForm(1)
	draft.Status, draft.Locked = types.EvaluationFormVersionStatusDraft, false
	draft.Description = aws.String("the target's draft")
	draft.EvaluationFormId = aws.String(targetID(testEvaluationFormID))
	dst := &formVersions{fakeConnect: &fakeConnect{}, versions: []types.EvaluationForm{draft}}
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, ConnectSvc: dst,
		Element: EvaluationForms,
		Source: copyBackupWith(t, EvaluationForms, testEvaluationFormID, func(f *types.EvaluationForm) {
			f.Tags, f.Status = nil, types.EvaluationFormVersionStatusDraft
		})}
	if err := cr.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(dst.calls) != 1 || !strings.Contains(logs.String(), "its draft, version 1, isn't in the backup") {
		t.Errorf("calls %s, log %q, want one update and the warning", describeCalls(dst.calls), logs.String())
	}
}

// TestRestoreBackupFormsOfOneTitle restores two backed-up forms of one title with --create-missing: neither is ever
// restored over, or taken for, the other. One the target lacks is made.
func TestRestoreBackupFormsOfOneTitle(t *testing.T) {
	const title = "example-evaluation-form"
	const first, second = testEvaluationFormID, testDraftEvaluationFormID // active, and a draft
	source := copyBackupWith(t, EvaluationForms, second, func(f *types.EvaluationForm) { f.Title = aws.String(title) })
	for _, tt := range []struct {
		name     string
		instance string
		has      []string // the IDs of the target's forms of the title
		updated  string   // the one restored over, "" for none
		created  []bool   // each form made, as a draft or not
	}{
		{"same instance, the second deleted", testInstanceID, []string{first}, first, []bool{true}},
		{"same instance, the first deleted", testInstanceID, []string{second}, second, []bool{false}},
		{"same instance, the second made again by hand", testInstanceID, []string{first, targetID(second)}, "", nil},
		{"another instance with one", targetInstanceID, []string{targetID(first)}, targetID(first), []bool{true}},
		{"another instance with none", targetInstanceID, nil, "", []bool{false, true}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			target := targetFrom(t)
			for _, id := range tt.has {
				target.objects[EvaluationForms] = append(target.objects[EvaluationForms], objectRef{id: id, name: title, own: title})
			}
			cr := ConnectRestore{ConnectInstanceId: aws.String(tt.instance), Source: filepath.Dir(filepath.Dir(source)),
				ConnectSvc: target, CreateMissing: true, all: true}
			m := cr.mapper(aws.String(testInstanceArn))
			if err := cr.backupStep(context.Background(), m, backupStep{element: EvaluationForms, create: true,
				restore: true}); err != nil {
				t.Fatal(err)
			}
			var updated []string
			var created []bool
			for _, w := range target.writes {
				switch in := w.(type) {
				case *connect.UpdateEvaluationFormInput:
					updated = append(updated, aws.ToString(in.EvaluationFormId))
				case *connect.CreateEvaluationFormInput:
					created = append(created, in.AsDraft)
				}
			}
			want := []string{tt.updated}
			if tt.updated == "" {
				want = tt.has // each over its own
			}
			if !slices.Equal(updated, want) || !slices.Equal(created, tt.created) {
				t.Errorf("updated %q, created (as drafts) %v; want %q and %v", updated, created, want, tt.created)
			}
		})
	}
}

// TestCheckMissingOneOfTitle checks, without --create-missing, a form that's gone from the instance the backup came
// from is refused as missing, not matched to the other form of its title
func TestCheckMissingOneOfTitle(t *testing.T) {
	const title = "example-evaluation-form"
	source := copyBackupWith(t, EvaluationForms, testDraftEvaluationFormID, func(f *types.EvaluationForm) {
		f.Title = aws.String(title)
	})
	target := targetFrom(t, append(slices.Clone(restorable), notRestorable...)...)
	target.objects[EvaluationForms] = []objectRef{{id: testEvaluationFormID, name: title, own: title}}
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: filepath.Dir(filepath.Dir(source)),
		ConnectSvc: target, all: true}
	err := cr.checkMissing(context.Background(), cr.mapper(aws.String(testInstanceArn)))
	if !errors.Is(err, ErrUnmapped) || !strings.Contains(err.Error(), `has no evaluation forms "`+title+`": make them with --create-missing`) {
		t.Errorf("checkMissing() = %v, want the form named as missing", err)
	}
}

// noVocabularyAccess is a target whose role may not list vocabularies
type noVocabularyAccess struct{ *fakeTarget }

func (noVocabularyAccess) SearchVocabularies(context.Context, *connect.SearchVocabulariesInput, ...func(*connect.Options)) (*connect.SearchVocabulariesOutput, error) {
	return nil, errBoom
}

// TestCheckMissingListsOnlyBackedUpTypes checks the instance isn't asked for a type the backup holds nothing of, which
// the role may have no permission to list, and is for one it does
func TestCheckMissingListsOnlyBackedUpTypes(t *testing.T) {
	root := t.TempDir()
	if err := os.CopyFS(root, os.DirFS(goldenBackup)); err != nil {
		t.Fatal(err)
	}
	check := func() error {
		cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: root, all: true,
			ConnectSvc: noVocabularyAccess{targetFrom(t, append(slices.Clone(restorable), notRestorable...)...)}}
		return cr.checkMissing(context.Background(), cr.mapper(aws.String(testInstanceArn)))
	}
	if err := check(); !errors.Is(err, errBoom) {
		t.Errorf("a backup with vocabularies: %v, want the list's failure", err)
	}
	if err := os.RemoveAll(filepath.Join(root, string(Vocabularies))); err != nil {
		t.Fatal(err)
	}
	editManifest(t, root, func(m *manifest) { m.Types[Vocabularies].Objects = nil })
	if err := check(); err != nil {
		t.Errorf("a backup with none: %v, want nil", err)
	}
}

// TestRestoreEvaluationFormListFails checks a form with a draft is left as it is when the forms can't be listed, as
// whether the draft would be overwritten needlessly isn't known
func TestRestoreEvaluationFormListFails(t *testing.T) {
	dst := failing("ListEvaluationForms", errBoom)
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), ConnectSvc: dst, Element: EvaluationForms,
		Source: filepath.Join(goldenBackup, string(EvaluationForms), testEvaluationFormID+jsonExtn)}
	if err := cr.Restore(context.Background()); !errors.Is(err, errBoom) || len(dst.calls) != 0 {
		t.Errorf("Restore() = %v with calls %s, want the list's failure and no call", err, describeCalls(dst.calls))
	}
}
