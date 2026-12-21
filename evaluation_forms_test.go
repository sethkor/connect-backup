package connect_backup

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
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

// TestEvaluationFormUnionsListed walks an evaluation form's type, and the types its unions' members hold, and checks
// every union in it is listed in unions: one that isn't would be written as its value, which can't be read back
func TestEvaluationFormUnionsListed(t *testing.T) {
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
				t.Errorf("%s: union %s isn't listed in evaluationFormUnions", path, rt)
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
	walk(reflect.TypeOf(types.EvaluationForm{}), "EvaluationForm")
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
