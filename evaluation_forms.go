package connect_backup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"slices"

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

// restoreEvaluationForm restores an evaluation form file: its title, description, items and settings as a new version
// of the form (Connect locks a version once it's activated), activated when the backed-up version was the active one,
// then its tags. With --create, a new form is made under the new title. In another instance the form restored over is
// the one of its title there (remap.go), and the users its review notifications go to are mapped by name. A form
// whose backed-up version was a draft leaves the target's active version, if it has one, active. A form that already
// has the backed-up version's content, active as it was, gets no new version, and one whose unlocked draft the restore
// overwrites is named in a warning: the backup of an active version doesn't hold the draft.
func (cr *ConnectRestore) restoreEvaluationForm(ctx context.Context) error {
	var f types.EvaluationForm
	if err := cr.readJSON(ctx, cr.Source, &f); err != nil {
		return err
	}
	if f.EvaluationFormId == nil || f.Title == nil {
		return errors.New("no EvaluationFormId and Title in evaluation form source " + cr.Source)
	}
	title := *f.Title
	m := cr.mapper(f.EvaluationFormArn)
	svc := cr.connectAPI()
	review, err := m.mapReviewConfiguration(ctx, f.ReviewConfiguration)
	if err != nil {
		return fmt.Errorf("evaluation form %q: %w", title, err)
	}
	active := f.Status == types.EvaluationFormVersionStatusActive
	// The SDK leaves an option's score of 0 out of the request (evaluation_form_scores.go)
	var scores []func(*connect.Options)
	if scoresOptions(f.ScoringStrategy) {
		scores = append(scores, sendZeroScores)
	}

	if cr.NewName != "" {
		created, err := svc.CreateEvaluationForm(ctx, &connect.CreateEvaluationFormInput{
			InstanceId: cr.ConnectInstanceId, Title: aws.String(cr.NewName), Description: f.Description,
			Items: f.Items, ScoringStrategy: f.ScoringStrategy, AutoEvaluationConfiguration: f.AutoEvaluationConfiguration,
			LanguageConfiguration: f.LanguageConfiguration, ReviewConfiguration: review,
			TargetConfiguration: f.TargetConfiguration, AIVersion: f.AIVersion, Tags: restoredTags(f.Tags),
			AsDraft: !active,
		}, scores...)
		if err != nil {
			return fmt.Errorf("could not create evaluation form: %w", err)
		}
		m.made(EvaluationForms, objectRef{id: *f.EvaluationFormId, name: cr.NewName, own: cr.NewName},
			created.EvaluationFormId)
		if active {
			return cr.activateEvaluationForm(ctx, svc, created.EvaluationFormId, 1, cr.NewName)
		}
		return nil
	}

	id, err := m.objectID(ctx, EvaluationForms, f.EvaluationFormId, title)
	if err != nil {
		return err
	}
	if m.madeNow[EvaluationForms][aws.ToString(id)] {
		// Made by this restore's create pass (restore --all --create-missing), with everything: restoring it again
		// would make a second version
		return nil
	}
	// The target's latest version: the one a new version is made from, or that is changed while it's a draft
	latest, err := svc.DescribeEvaluationForm(ctx, &connect.DescribeEvaluationFormInput{
		InstanceId: cr.ConnectInstanceId, EvaluationFormId: id,
	})
	if err != nil {
		return fmt.Errorf("could not describe evaluation form %q: %w", title, err)
	}
	if latest.EvaluationForm == nil {
		return fmt.Errorf("could not describe evaluation form %q: Connect returned no evaluation form", title)
	}
	want := f
	want.ReviewConfiguration = review
	same, err := sameEvaluationForm(want, *latest.EvaluationForm)
	if err != nil {
		return fmt.Errorf("evaluation form %q: %w", title, err)
	}
	if !same && active && latest.EvaluationForm.Status != types.EvaluationFormVersionStatusActive {
		// The active version may be an older one, under a draft
		if same, err = cr.sameActiveVersion(ctx, svc, id, want); err != nil {
			return fmt.Errorf("evaluation form %q: %w", title, err)
		}
	}
	if !same {
		if err := cr.updateEvaluationForm(ctx, svc, m, id, want, *latest.EvaluationForm, scores); err != nil {
			return err
		}
	}
	if err := cr.restoreTags(ctx, svc, f.EvaluationFormArn, id, f.Tags); err != nil {
		return fmt.Errorf("evaluation form %q: %w", title, err)
	}
	return nil
}

// sameEvaluationForm reports whether current, a version of the form in the instance, has all a restore would send from
// the backed-up version want, and its status
func sameEvaluationForm(want, current types.EvaluationForm) (bool, error) {
	if want.Status != current.Status {
		return false, nil
	}
	var written [2][]byte
	for i, f := range []types.EvaluationForm{want, current} {
		var err error
		if written[i], err = encodeBackup(types.EvaluationForm{
			Title: f.Title, Description: f.Description, Items: f.Items, ScoringStrategy: f.ScoringStrategy,
			AutoEvaluationConfiguration: f.AutoEvaluationConfiguration, LanguageConfiguration: f.LanguageConfiguration,
			ReviewConfiguration: f.ReviewConfiguration, TargetConfiguration: f.TargetConfiguration, AIVersion: f.AIVersion,
		}); err != nil {
			return false, err
		}
	}
	return bytes.Equal(written[0], written[1]), nil
}

// sameActiveVersion reports whether the form id's active version, which only the forms' list names, is the backed-up
// version want
func (cr *ConnectRestore) sameActiveVersion(ctx context.Context, svc ConnectAPI, id *string, want types.EvaluationForm) (bool, error) {
	var version *int32
	if err := eachPage(ctx, connect.NewListEvaluationFormsPaginator(svc, &connect.ListEvaluationFormsInput{
		InstanceId: cr.ConnectInstanceId,
	}), func(o *connect.ListEvaluationFormsOutput) {
		for _, v := range o.EvaluationFormSummaryList {
			if aws.ToString(v.EvaluationFormId) == aws.ToString(id) {
				version = v.ActiveVersion
			}
		}
	}); err != nil {
		return false, fmt.Errorf("could not list evaluation forms, to find its active version: %w", err)
	}
	if version == nil {
		return false, nil
	}
	out, err := svc.DescribeEvaluationForm(ctx, &connect.DescribeEvaluationFormInput{
		InstanceId: cr.ConnectInstanceId, EvaluationFormId: id, EvaluationFormVersion: version,
	})
	if err != nil {
		return false, fmt.Errorf("could not describe its active version, %d: %w", *version, err)
	}
	if out.EvaluationForm == nil {
		return false, fmt.Errorf("could not describe its active version, %d: Connect returned no evaluation form", *version)
	}
	return sameEvaluationForm(want, *out.EvaluationForm)
}

// updateEvaluationForm puts the backed-up version f on the form id, whose latest version is latest: as a new version
// when that's locked, else over it, then activates it when f was the active version. Whether Connect would make a new
// version from an unlocked one isn't documented, so an unlocked draft is overwritten, with a warning unless it's the
// backed-up draft's own version, in the instance it came from (another's version numbers have nothing to do with it).
func (cr *ConnectRestore) updateEvaluationForm(ctx context.Context, svc ConnectAPI, m *mapper, id *string, f,
	latest types.EvaluationForm, scores []func(*connect.Options)) error {
	title, active := aws.ToString(f.Title), f.Status == types.EvaluationFormVersionStatusActive
	if !latest.Locked && (active || !m.sameInstance() || latest.EvaluationFormVersion != f.EvaluationFormVersion) {
		m.warn("evaluation form %q: its draft, version %d, isn't in the backup and is overwritten", title,
			latest.EvaluationFormVersion)
	}
	updated, err := svc.UpdateEvaluationForm(ctx, &connect.UpdateEvaluationFormInput{
		InstanceId: cr.ConnectInstanceId, EvaluationFormId: id,
		EvaluationFormVersion: latest.EvaluationFormVersion,
		CreateNewVersion:      aws.Bool(latest.Locked), AsDraft: !active,
		Title: f.Title, Description: f.Description, Items: f.Items, ScoringStrategy: f.ScoringStrategy,
		AutoEvaluationConfiguration: f.AutoEvaluationConfiguration, LanguageConfiguration: f.LanguageConfiguration,
		ReviewConfiguration: f.ReviewConfiguration, TargetConfiguration: f.TargetConfiguration, AIVersion: f.AIVersion,
	}, scores...)
	if err != nil {
		return fmt.Errorf("could not update evaluation form %q: %w", title, err)
	}
	if active {
		return cr.activateEvaluationForm(ctx, svc, id, updated.EvaluationFormVersion, title)
	}
	return nil
}

// activateEvaluationForm activates version of the form id, named title
func (cr *ConnectRestore) activateEvaluationForm(ctx context.Context, svc ConnectAPI, id *string, version int32,
	title string) error {
	if _, err := svc.ActivateEvaluationForm(ctx, &connect.ActivateEvaluationFormInput{
		InstanceId: cr.ConnectInstanceId, EvaluationFormId: id, EvaluationFormVersion: version,
	}); err != nil {
		return fmt.Errorf("could not activate evaluation form %q version %d: %w", title, version, err)
	}
	return nil
}

// mapReviewConfiguration maps the users a form's review notifications go to into the target
func (m *mapper) mapReviewConfiguration(ctx context.Context, c *types.EvaluationReviewConfiguration) (*types.EvaluationReviewConfiguration, error) {
	if c == nil {
		return nil, nil
	}
	out := *c
	out.ReviewNotificationRecipients = slices.Clone(c.ReviewNotificationRecipients)
	var errs []error
	for i, r := range out.ReviewNotificationRecipients {
		if r.Value != nil && r.Value.UserId != nil {
			v := *r.Value
			user, err := m.refID(ctx, Users, v.UserId, "")
			errs = append(errs, err)
			v.UserId = user
			out.ReviewNotificationRecipients[i].Value = &v
		}
	}
	return &out, errors.Join(errs...)
}
