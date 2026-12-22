package connect_backup

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

const (
	testEvaluationFormID      = "00000000-0000-0000-0000-000000000121"
	testDraftEvaluationFormID = "00000000-0000-0000-0000-000000000123"
)

// testEvaluationForm is the fake instance's active evaluation form at version, as DescribeEvaluationForm answers for
// it: a section holding a numeric and a single-select question, which version 1 (the active one) and 2 (a draft)
// share
func testEvaluationForm(version int32) types.EvaluationForm {
	status := types.EvaluationFormVersionStatusDraft
	if version == 1 {
		status = types.EvaluationFormVersionStatusActive
	}
	return types.EvaluationForm{
		EvaluationFormArn:     aws.String(testInstanceArn + "/evaluation-form/" + testEvaluationFormID),
		EvaluationFormId:      aws.String(testEvaluationFormID),
		EvaluationFormVersion: version,
		Title:                 aws.String("example-evaluation-form"),
		Description:           aws.String("example evaluation form description"),
		Status:                status,
		Locked:                version == 1,
		ScoringStrategy: &types.EvaluationFormScoringStrategy{
			Mode:   types.EvaluationFormScoringModeQuestionOnly,
			Status: types.EvaluationFormScoringStatusEnabled,
		},
		Items: []types.EvaluationFormItem{
			&types.EvaluationFormItemMemberSection{Value: types.EvaluationFormSection{
				RefId:  aws.String("section1"),
				Title:  aws.String("example section"),
				Weight: 100,
				Items: []types.EvaluationFormItem{
					&types.EvaluationFormItemMemberQuestion{Value: types.EvaluationFormQuestion{
						RefId:        aws.String("question1"),
						Title:        aws.String("example numeric question"),
						QuestionType: types.EvaluationFormQuestionTypeNumeric,
						Weight:       50,
						QuestionTypeProperties: &types.EvaluationFormQuestionTypePropertiesMemberNumeric{
							Value: types.EvaluationFormNumericQuestionProperties{
								MinValue: 0,
								MaxValue: 10,
								Options: []types.EvaluationFormNumericQuestionOption{
									{MinValue: 0, MaxValue: 10, Score: 10},
								},
							},
						},
					}},
					&types.EvaluationFormItemMemberQuestion{Value: types.EvaluationFormQuestion{
						RefId:        aws.String("question2"),
						Title:        aws.String("example single-select question"),
						QuestionType: types.EvaluationFormQuestionTypeSingleselect,
						Weight:       50,
						QuestionTypeProperties: &types.EvaluationFormQuestionTypePropertiesMemberSingleSelect{
							Value: types.EvaluationFormSingleSelectQuestionProperties{
								DisplayAs: types.EvaluationFormSingleSelectQuestionDisplayModeRadio,
								Options: []types.EvaluationFormSingleSelectQuestionOption{
									{RefId: aws.String("option1"), Text: aws.String("yes"), Score: 10},
									{RefId: aws.String("option2"), Text: aws.String("no"), Score: 0},
								},
							},
						},
					}},
				},
			}},
		},
		Tags: map[string]string{"example-key": "example-value"},
	}
}

// testDraftEvaluationForm is the fake instance's evaluation form that was never activated: one version, a draft, with
// an empty section
func testDraftEvaluationForm() types.EvaluationForm {
	return types.EvaluationForm{
		EvaluationFormArn:     aws.String(testInstanceArn + "/evaluation-form/" + testDraftEvaluationFormID),
		EvaluationFormId:      aws.String(testDraftEvaluationFormID),
		EvaluationFormVersion: 1,
		Title:                 aws.String("example-draft-evaluation-form"),
		Status:                types.EvaluationFormVersionStatusDraft,
		Items: []types.EvaluationFormItem{
			&types.EvaluationFormItemMemberSection{Value: types.EvaluationFormSection{
				RefId: aws.String("section1"),
				Title: aws.String("example section"),
			}},
		},
	}
}

// testEvaluationFormPages are the forms as ListEvaluationForms lists them, one to a page, so the backup must follow
// NextToken to get them all: the first active at version 1 with a draft version 2, the second with no active version
func testEvaluationFormPages() [][]types.EvaluationFormSummary {
	return [][]types.EvaluationFormSummary{
		{{EvaluationFormId: aws.String(testEvaluationFormID), Title: aws.String("example-evaluation-form"),
			ActiveVersion: aws.Int32(1), LatestVersion: 2}},
		{{EvaluationFormId: aws.String(testDraftEvaluationFormID), Title: aws.String("example-draft-evaluation-form"),
			LatestVersion: 1}},
	}
}

func (f *fakeConnect) ListEvaluationForms(_ context.Context, in *connect.ListEvaluationFormsInput, _ ...func(*connect.Options)) (*connect.ListEvaluationFormsOutput, error) {
	if err := f.errs["ListEvaluationForms"]; err != nil {
		return nil, err
	}
	page, next, err := pageOf(testEvaluationFormPages(), in.NextToken)
	if err != nil {
		return nil, err
	}
	return &connect.ListEvaluationFormsOutput{EvaluationFormSummaryList: page, NextToken: next}, nil
}

// DescribeEvaluationForm describes the listed form of the ID asked for, at the version asked for (its latest when
// none is), and records the version asked for in describedFormVersions
func (f *fakeConnect) DescribeEvaluationForm(_ context.Context, in *connect.DescribeEvaluationFormInput, _ ...func(*connect.Options)) (*connect.DescribeEvaluationFormOutput, error) {
	if err := f.errs["DescribeEvaluationForm"]; err != nil {
		return nil, err
	}
	f.describedFormVersions = append(f.describedFormVersions, aws.ToInt32(in.EvaluationFormVersion))
	if f.noEvaluationForm {
		return &connect.DescribeEvaluationFormOutput{}, nil
	}
	var form types.EvaluationForm
	switch aws.ToString(in.EvaluationFormId) {
	case testEvaluationFormID:
		version := int32(2)
		if in.EvaluationFormVersion != nil {
			version = *in.EvaluationFormVersion
		}
		if version < 1 || version > 2 {
			return nil, &types.ResourceNotFoundException{Message: aws.String("fake: no such evaluation form version")}
		}
		form = testEvaluationForm(version)
	case testDraftEvaluationFormID:
		form = testDraftEvaluationForm()
	default:
		return nil, &types.ResourceNotFoundException{Message: aws.String("fake: no such evaluation form")}
	}
	if f.evaluationFormItems != nil {
		form.Items = f.evaluationFormItems
	}
	return &connect.DescribeEvaluationFormOutput{EvaluationForm: &form}, nil
}

// testNewEvaluationFormID is the ID CreateEvaluationForm gives the form it makes
const testNewEvaluationFormID = "00000000-0000-0000-0000-000000000125"

func (f *fakeConnect) CreateEvaluationForm(_ context.Context, in *connect.CreateEvaluationFormInput, _ ...func(*connect.Options)) (*connect.CreateEvaluationFormOutput, error) {
	f.calls = append(f.calls, in)
	if err := f.errs["CreateEvaluationForm"]; err != nil {
		return nil, err
	}
	return &connect.CreateEvaluationFormOutput{EvaluationFormId: aws.String(testNewEvaluationFormID)}, nil
}

// UpdateEvaluationForm answers with the version it changed: the next one when it makes a new version
func (f *fakeConnect) UpdateEvaluationForm(_ context.Context, in *connect.UpdateEvaluationFormInput, _ ...func(*connect.Options)) (*connect.UpdateEvaluationFormOutput, error) {
	f.calls = append(f.calls, in)
	if err := f.errs["UpdateEvaluationForm"]; err != nil {
		return nil, err
	}
	version := in.EvaluationFormVersion
	if aws.ToBool(in.CreateNewVersion) {
		version++
	}
	return &connect.UpdateEvaluationFormOutput{EvaluationFormId: in.EvaluationFormId, EvaluationFormVersion: version}, nil
}

func (f *fakeConnect) ActivateEvaluationForm(_ context.Context, in *connect.ActivateEvaluationFormInput, _ ...func(*connect.Options)) (*connect.ActivateEvaluationFormOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.ActivateEvaluationFormOutput{}, f.errs["ActivateEvaluationForm"]
}
