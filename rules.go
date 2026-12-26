package connect_backup

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// backupRules describes every rule (Contact Lens and the other event sources' rules: the event that triggers it, its
// conditions and its actions) and writes each to its own file, named for the rule. ListRules is called without an
// event source or publish status, so it lists every rule, drafts included, whatever its event source.
func (cb ConnectBackup) backupRules(ctx context.Context) error {
	cb.start(Rules, "Rules")
	var errs []error
	err := eachPage(ctx, connect.NewListRulesPaginator(cb.Svc, &connect.ListRulesInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(output *connect.ListRulesOutput) {
		for _, v := range output.RuleSummaryList {
			errs = append(errs, cb.backupRule(ctx, v))
		}
	})
	if err != nil {
		errs = append(errs, cb.done(Rules, wrapf(err, "list rules")))
	}
	return errors.Join(errs...)
}

// backupRule describes one listed rule and writes it
func (cb ConnectBackup) backupRule(ctx context.Context, v types.RuleSummary) error {
	name := aws.ToString(v.Name)
	result, err := cb.Svc.DescribeRule(ctx, &connect.DescribeRuleInput{
		InstanceId: cb.ConnectInstance.Id,
		RuleId:     v.RuleId,
	})
	if err != nil {
		return cb.describeFailed(Rules, err, "describe rule %q", name)
	}
	if result.Rule == nil || result.Rule.Name == nil {
		return cb.done(Rules, fmt.Errorf("describe rule %q: Connect returned no rule", name))
	}
	return cb.wrote(Rules, cb.TheWriter.write(*result.Rule), "rule %q", name)
}

// restoreRule restores a rule file: its conditions, actions and publish status, then its tags. With --create, a new
// rule is made under the new name, with the backed-up event source. In another instance the rule restored over is the
// one of its name there (remap.go), and what the rule names by ID is mapped to the target's object of the same name: a
// task action's flow, a notification's users, an automated evaluation's form, and each ID in its conditions (a queue,
// say) that's a backed-up object's. A reference restore can't map (a Cases template or field, a third-party event
// source's integration, an ID in the conditions the backup has no object for) refuses the
// restore before anything changes. Connect can't change an existing rule's event source, so an in-place restore keeps
// the target rule's.
func (cr *ConnectRestore) restoreRule(ctx context.Context) error {
	var r types.Rule
	if err := cr.readJSON(ctx, cr.Source, &r); err != nil {
		return err
	}
	if r.RuleId == nil || r.Name == nil {
		return errors.New("no RuleId and Name in rule source " + cr.Source)
	}
	m := cr.mapper(r.RuleArn)
	svc := cr.connectAPI()

	function, err := m.mapRuleFunction(ctx, r.Function)
	if err != nil {
		return fmt.Errorf("rule %q: %w", *r.Name, err)
	}
	actions, err := m.mapRuleActions(ctx, r.Actions)
	if err != nil {
		return fmt.Errorf("rule %q: %w", *r.Name, err)
	}

	if cr.NewName != "" {
		trigger := r.TriggerEventSource
		if trigger != nil && trigger.IntegrationAssociationId != nil && !m.sameInstance() {
			return fmt.Errorf("rule %q: %w: its event source is integration association %s, which restore can't map "+
				"into another instance", *r.Name, ErrUnmapped, *trigger.IntegrationAssociationId)
		}
		created, err := svc.CreateRule(ctx, &connect.CreateRuleInput{
			InstanceId: cr.ConnectInstanceId, Name: aws.String(cr.NewName), TriggerEventSource: trigger,
			Function: function, Actions: actions, PublishStatus: r.PublishStatus,
			PreEvaluationFilters: r.PreEvaluationFilters, Tags: restoredTags(r.Tags),
		})
		if err != nil {
			return fmt.Errorf("could not create rule: %w", err)
		}
		m.made(Rules, objectRef{id: *r.RuleId, name: cr.NewName, own: cr.NewName}, created.RuleId)
		return nil
	}

	id, err := m.objectID(ctx, Rules, r.RuleId, *r.Name)
	if err != nil {
		return err
	}
	if m.madeNow[Rules][aws.ToString(id)] {
		return nil // made by this restore's create pass (restore --all --create-missing), with everything
	}
	if _, err := svc.UpdateRule(ctx, &connect.UpdateRuleInput{
		InstanceId: cr.ConnectInstanceId, RuleId: id, Name: r.Name, Function: function, Actions: actions,
		PublishStatus: r.PublishStatus, PreEvaluationFilters: r.PreEvaluationFilters,
	}); err != nil {
		return fmt.Errorf("could not update rule %q: %w", *r.Name, err)
	}
	if err := cr.restoreTags(ctx, svc, r.RuleArn, id, r.Tags); err != nil {
		return fmt.Errorf("rule %q: %w", *r.Name, err)
	}
	return nil
}

// ruleFunctionRefs are the types an ID in a rule's conditions is looked for among, in the backup, to map it into
// another instance
var ruleFunctionRefs = []ConnectElement{Queues, RoutingProfiles, Users, UserHierarchyGroups, Flows, FlowModules,
	HoursOfOperation, QuickConnects, SecurityProfiles, AgentStatuses, Prompts, PhoneNumbers, EvaluationForms, Rules,
	TaskTemplates}

// bareIDPattern is an ID as Connect gives its objects', anywhere in a rule's conditions
var bareIDPattern = regexp.MustCompile(uuidPart)

// mapRuleFunction maps a rule's conditions (Connect's Rules Function language, a JSON string) into the target: their
// ARNs as a flow's content's are (mapContent), and each ID that stands alone (a queue's, in a condition on the
// contact's queue) to the target's object of the same name, found by looking the ID up in the backup's objects
// (ruleFunctionRefs). In the instance the backup came from, an ID is changed only for an object this restore made
// again. An ID the backup has no object for can't be mapped into another instance, and refuses the restore, naming it:
// an object of a type this version doesn't back up, say.
func (m *mapper) mapRuleFunction(ctx context.Context, function *string) (*string, error) {
	mapped, err := m.mapContent(ctx, function)
	if err != nil || mapped == nil {
		return mapped, err
	}
	s := *mapped
	// The ARNs mapContent mapped: the IDs in them are the target's already
	arns := append(connectARNPattern.FindAllStringIndex(s, -1), phoneARNPattern.FindAllStringIndex(s, -1)...)
	var errs []error
	var out []byte
	last := 0
	for _, loc := range bareIDPattern.FindAllStringIndex(s, -1) {
		if inSpan(loc, arns) || !standsAlone(s, loc) {
			continue
		}
		id, err := m.mapBareID(ctx, s[loc[0]:loc[1]])
		if err != nil {
			errs = append(errs, err)
			continue
		}
		out = append(out, s[last:loc[0]]...)
		out = append(out, id...)
		last = loc[1]
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	out = append(out, s[last:]...)
	return aws.String(string(out)), nil
}

// inSpan reports whether loc lies within one of spans
func inSpan(loc []int, spans [][]int) bool {
	for _, sp := range spans {
		if loc[0] >= sp[0] && loc[1] <= sp[1] {
			return true
		}
	}
	return false
}

// standsAlone reports whether s[loc[0]:loc[1]] is a whole ID, not part of a longer run of letters, digits and dashes
func standsAlone(s string, loc []int) bool {
	part := func(c byte) bool {
		return c == '-' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
	}
	return (loc[0] == 0 || !part(s[loc[0]-1])) && (loc[1] == len(s) || !part(s[loc[1]]))
}

// mapBareID is the target's ID for id, an ID in a rule's conditions (mapRuleFunction). An ID that isn't a backed-up
// object's of the first type looked in is looked for in the rest, which reads each type's objects from the backup
// (once: they're cached), up to one read per object from S3; a rule names few IDs, so that's left as it is.
func (m *mapper) mapBareID(ctx context.Context, id string) (string, error) {
	for _, element := range ruleFunctionRefs {
		if made, ok := m.created[element][id]; ok {
			return made, nil
		}
	}
	if m.sameInstance() {
		return id, nil
	}
	if id == m.source.id {
		return m.target.id, nil
	}
	for _, element := range ruleFunctionRefs {
		x, err := m.sourceIndex(ctx, element)
		if err != nil {
			return "", err
		}
		if _, ok := x.byID[id]; ok {
			mapped, err := m.refID(ctx, element, aws.String(id), "")
			if err != nil {
				return "", err
			}
			return *mapped, nil
		}
	}
	return "", fmt.Errorf("%w: its conditions name %s, which is no object's in the backup, so it can't be matched "+
		"in instance %s", ErrUnmapped, id, m.target.id)
}

// mapRuleActions maps the IDs a rule's actions name into the target: a task action's flow, a notification's users,
// an automated evaluation's form and an information extraction's definitions. A Cases action (a template, fields, an
// SLA's field) can't be mapped into another instance, and refuses the restore.
func (m *mapper) mapRuleActions(ctx context.Context, actions []types.RuleAction) ([]types.RuleAction, error) {
	if actions == nil {
		return nil, nil
	}
	out := make([]types.RuleAction, len(actions))
	var errs []error
	for i, a := range actions {
		if t := a.TaskAction; t != nil {
			c := *t
			flow, err := m.refID(ctx, Flows, c.ContactFlowId, "")
			errs = append(errs, err)
			c.ContactFlowId = flow
			a.TaskAction = &c
		}
		if n := a.SendNotificationAction; n != nil {
			c := *n
			var err1, err2 error
			c.Recipient, err1 = m.mapRecipient(ctx, c.Recipient)
			c.Exclusion, err2 = m.mapRecipient(ctx, c.Exclusion)
			errs = append(errs, err1, err2)
			a.SendNotificationAction = &c
		}
		if n := a.SendInAppNotificationAction; n != nil {
			c := *n
			var err1, err2 error
			c.Recipient, err1 = m.mapRecipient(ctx, c.Recipient)
			c.Exclusion, err2 = m.mapRecipient(ctx, c.Exclusion)
			errs = append(errs, err1, err2)
			a.SendInAppNotificationAction = &c
		}
		if e := a.SubmitAutoEvaluationAction; e != nil {
			c := *e
			form, err := m.refID(ctx, EvaluationForms, c.EvaluationFormId, "")
			errs = append(errs, err)
			c.EvaluationFormId = form
			a.SubmitAutoEvaluationAction = &c
		}
		if e := a.ExtractInformationAction; e != nil {
			c := *e
			var err error
			c.RulesExtractionDefinitions, err = m.mapRuleExtractions(ctx, c.RulesExtractionDefinitions)
			errs = append(errs, err)
			a.ExtractInformationAction = &c
		}
		if !m.sameInstance() && (a.CreateCaseAction != nil || a.UpdateCaseAction != nil ||
			(a.AssignSlaAction != nil && a.AssignSlaAction.CaseSlaConfiguration != nil)) {
			errs = append(errs, fmt.Errorf("%w: its %s action names Cases templates or fields, which restore doesn't back "+
				"up, so it can't be matched in instance %s", ErrUnmapped, a.ActionType, m.target.id))
		}
		out[i] = a
	}
	return out, errors.Join(errs...)
}

// mapRuleExtractions maps the extraction definitions an information extraction names, each by its ID or its ARN
func (m *mapper) mapRuleExtractions(ctx context.Context, definitions []types.RulesExtractionDefinitionIdentifier) ([]types.RulesExtractionDefinitionIdentifier, error) {
	out := slices.Clone(definitions)
	var errs []error
	for i, d := range out {
		mapped, err := m.mapContent(ctx, d.Identifier)
		if err == nil && !strings.HasPrefix(aws.ToString(d.Identifier), "arn:") {
			mapped, err = m.refID(ctx, ExtractionDefinitions, d.Identifier, "")
		}
		errs = append(errs, err)
		out[i].Identifier = mapped
	}
	return out, errors.Join(errs...)
}

// mapRecipient maps a notification's users into the target; their user tags are kept as they are
func (m *mapper) mapRecipient(ctx context.Context, r *types.NotificationRecipientType) (*types.NotificationRecipientType, error) {
	if r == nil {
		return nil, nil
	}
	c := *r
	ids, err := m.refIDs(ctx, Users, c.UserIds)
	c.UserIds = ids
	return &c, err
}
