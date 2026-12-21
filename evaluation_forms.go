package connect_backup

import (
	"context"
	"errors"
	"fmt"
	"log"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// evaluationFormUnions are the unions an evaluation form holds (its items, which are sections or questions, and their
// question types, automation and enablement conditions), which the backup format writes as Connect's API does: an
// object with one member, named for its kind (backupjson.go)
var evaluationFormUnions = []unionType{
	unionOf((*types.EvaluationFormItem)(nil),
		&types.EvaluationFormItemMemberQuestion{}, &types.EvaluationFormItemMemberSection{}),
	unionOf((*types.EvaluationFormItemEnablementConditionOperand)(nil),
		&types.EvaluationFormItemEnablementConditionOperandMemberCondition{},
		&types.EvaluationFormItemEnablementConditionOperandMemberExpression{}),
	unionOf((*types.EvaluationFormQuestionTypeProperties)(nil),
		&types.EvaluationFormQuestionTypePropertiesMemberMultiSelect{},
		&types.EvaluationFormQuestionTypePropertiesMemberNumeric{},
		&types.EvaluationFormQuestionTypePropertiesMemberSingleSelect{},
		&types.EvaluationFormQuestionTypePropertiesMemberText{}),
	unionOf((*types.EvaluationFormMultiSelectQuestionAutomationOption)(nil),
		&types.EvaluationFormMultiSelectQuestionAutomationOptionMemberRuleCategory{}),
	unionOf((*types.EvaluationFormNumericQuestionAutomation)(nil),
		&types.EvaluationFormNumericQuestionAutomationMemberAnswerSource{},
		&types.EvaluationFormNumericQuestionAutomationMemberPropertyValue{}),
	unionOf((*types.EvaluationFormSingleSelectQuestionAutomationOption)(nil),
		&types.EvaluationFormSingleSelectQuestionAutomationOptionMemberAutomationRule{},
		&types.EvaluationFormSingleSelectQuestionAutomationOptionMemberRuleCategory{}),
}

// backupEvaluationForms describes every evaluation form and writes each to its own file, named for the form's ID (a
// form's title needn't be unique). The version written is the active one, as ListEvaluationForms names it; a form
// never activated has none, so its latest version (a draft) is written. A draft newer than the active version isn't
// backed up.
func (cb ConnectBackup) backupEvaluationForms(ctx context.Context) error {
	log.Println("Backing up Evaluation Forms")
	var errs []error
	err := eachPage(ctx, connect.NewListEvaluationFormsPaginator(cb.Svc, &connect.ListEvaluationFormsInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(output *connect.ListEvaluationFormsOutput) {
		for _, v := range output.EvaluationFormSummaryList {
			errs = append(errs, cb.backupEvaluationForm(ctx, v))
		}
	})
	if err != nil {
		errs = append(errs, cb.done(EvaluationForms, wrapf(err, "list evaluation forms")))
	}
	return errors.Join(errs...)
}

// backupEvaluationForm describes one listed evaluation form, at its active version (or its latest, if none is active),
// and writes it
func (cb ConnectBackup) backupEvaluationForm(ctx context.Context, v types.EvaluationFormSummary) error {
	title := aws.ToString(v.Title)
	version := v.ActiveVersion
	if version == nil && v.LatestVersion > 0 {
		version = aws.Int32(v.LatestVersion)
	}
	result, err := cb.Svc.DescribeEvaluationForm(ctx, &connect.DescribeEvaluationFormInput{
		InstanceId:            cb.ConnectInstance.Id,
		EvaluationFormId:      v.EvaluationFormId,
		EvaluationFormVersion: version,
	})
	if err != nil {
		return cb.describeFailed(EvaluationForms, err, "describe evaluation form %q", title)
	}
	f := result.EvaluationForm
	if f == nil || f.EvaluationFormId == nil {
		return cb.done(EvaluationForms, fmt.Errorf("describe evaluation form %q: Connect returned no evaluation form",
			title))
	}
	return cb.done(EvaluationForms, wrapf(cb.TheWriter.write(*f), "write evaluation form %q", title))
}
