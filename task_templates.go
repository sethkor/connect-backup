package connect_backup

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// taskTemplateBackup is one task template's backup file: the template as GetTaskTemplate returns it, with its fields,
// their defaults and constraints, the flows it names (ContactFlowId, SelfAssignFlowId, ContactHooks) and its tags
type taskTemplateBackup struct {
	Arn              *string
	Id               *string
	Name             *string
	Constraints      *types.TaskTemplateConstraints
	ContactFlowId    *string
	ContactHooks     *types.TaskTemplateContactHooks
	CreatedTime      *time.Time
	Defaults         *types.TaskTemplateDefaults
	Description      *string
	Fields           []types.TaskTemplateField
	InstanceId       *string
	LastModifiedTime *time.Time
	SelfAssignFlowId *string
	Status           types.TaskTemplateStatus
	Tags             map[string]string
}

// backupTaskTemplates gets every task template, active and inactive, and writes each to its own file, named for the
// template: its fields and the flows it names are only in GetTaskTemplate's answer, not the list's
func (cb ConnectBackup) backupTaskTemplates(ctx context.Context) error {
	cb.start(TaskTemplates, "Task Templates")
	var errs []error
	err := eachPage(ctx, connect.NewListTaskTemplatesPaginator(cb.Svc, &connect.ListTaskTemplatesInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(output *connect.ListTaskTemplatesOutput) {
		for _, v := range output.TaskTemplates {
			errs = append(errs, cb.backupTaskTemplate(ctx, v))
		}
	})
	if err != nil {
		errs = append(errs, cb.done(TaskTemplates, wrapf(err, "list task templates")))
	}
	return errors.Join(errs...)
}

// backupTaskTemplate gets one listed task template and writes it
func (cb ConnectBackup) backupTaskTemplate(ctx context.Context, v types.TaskTemplateMetadata) error {
	name := aws.ToString(v.Name)
	t, err := cb.Svc.GetTaskTemplate(ctx, &connect.GetTaskTemplateInput{
		InstanceId:     cb.ConnectInstance.Id,
		TaskTemplateId: v.Id,
	})
	if err != nil {
		return cb.describeFailed(TaskTemplates, err, "get task template %q", name)
	}
	if t.Id == nil || t.Name == nil {
		return cb.done(TaskTemplates, fmt.Errorf("get task template %q: Connect returned no task template", name))
	}
	b := taskTemplateBackup{
		Arn: t.Arn, Id: t.Id, Name: t.Name, Constraints: t.Constraints, ContactFlowId: t.ContactFlowId,
		ContactHooks: t.ContactHooks, CreatedTime: t.CreatedTime, Defaults: t.Defaults, Description: t.Description,
		Fields: t.Fields, InstanceId: t.InstanceId, LastModifiedTime: t.LastModifiedTime,
		SelfAssignFlowId: t.SelfAssignFlowId, Status: t.Status, Tags: t.Tags,
	}
	return cb.wrote(TaskTemplates, cb.TheWriter.write(b), "task template %q", name)
}

// restoreTaskTemplate restores a task template file (as GetTaskTemplate gives it) in place, by the template's ID (in
// another instance, the template of its name there), or with --create as a new template of that name: its
// description, fields, their defaults and constraints, status, and the flows (its flow and self-assign flow) and flow
// module (its wrap-up hook) it names, which are mapped to the instance restored into (remap.go), so they must exist
// there. A quick connect a field's default names is mapped too (mapQuickConnectDefaults); any other default is copied
// as it is. Its tags are added last (tags.go). A whole-backup
// restore makes a missing template first as a stub, naming the flows made (saved) just before it but not its wrap-up
// module, which isn't made yet (Connect refuses a template naming no flow), so flows can name it, and restores it in
// place once the flows are published and the modules made.
func (cr *ConnectRestore) restoreTaskTemplate(ctx context.Context) error {
	var b taskTemplateBackup
	if err := cr.readJSON(ctx, cr.Source, &b); err != nil {
		return err
	}
	if b.Id == nil || b.Name == nil {
		return errors.New("no Id and Name in task template source " + cr.Source)
	}
	name := aws.ToString(b.Name)
	m := cr.mapper(b.Arn)
	svc := cr.connectAPI()

	constraints, defaults := templateConstraints(b.Constraints), templateDefaults(b.Defaults)

	var errs []error
	ref := func(element ConnectElement, id *string) *string {
		if id == nil {
			return nil
		}
		mapped, err := m.refID(ctx, element, id, "")
		errs = append(errs, err)
		return mapped
	}
	var err error
	if defaults.DefaultFieldValues, err = m.mapQuickConnectDefaults(ctx, name, b.Fields, defaults.DefaultFieldValues, cr.stub); err != nil {
		errs = append(errs, err)
	}
	flow, selfAssign := ref(Flows, b.ContactFlowId), ref(Flows, b.SelfAssignFlowId)
	var hooks *types.TaskTemplateContactHooks
	if b.ContactHooks != nil && !cr.stub {
		// Connect's WrapUpFlowId names a flow module, despite its name
		hooks = &types.TaskTemplateContactHooks{WrapUpFlowId: ref(FlowModules, b.ContactHooks.WrapUpFlowId)}
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("could not map task template %q to instance %s: %w", name,
			aws.ToString(cr.ConnectInstanceId), err)
	}

	if cr.NewName != "" {
		out, err := svc.CreateTaskTemplate(ctx, &connect.CreateTaskTemplateInput{
			InstanceId: cr.ConnectInstanceId, Name: aws.String(cr.NewName), Description: b.Description,
			Fields: b.Fields, Constraints: constraints, Defaults: defaults, Status: b.Status,
			ContactFlowId: flow, SelfAssignFlowId: selfAssign, ContactHooks: hooks,
		})
		if err != nil {
			return fmt.Errorf("could not create task template: %w", err)
		}
		m.made(TaskTemplates, objectRef{id: *b.Id, name: cr.NewName, own: cr.NewName}, out.Id)
		// CreateTaskTemplate takes no tags
		if err := cr.restoreTags(ctx, svc, b.Arn, out.Id, b.Tags); err != nil {
			return fmt.Errorf("task template %q made: %w", cr.NewName, err)
		}
		return nil
	}

	id, err := m.objectID(ctx, TaskTemplates, b.Id, name)
	if err != nil {
		return err
	}
	if _, err := svc.UpdateTaskTemplate(ctx, &connect.UpdateTaskTemplateInput{
		InstanceId: cr.ConnectInstanceId, TaskTemplateId: id, Name: b.Name, Description: b.Description,
		Fields: b.Fields, Constraints: constraints, Defaults: defaults, Status: b.Status,
		ContactFlowId: flow, SelfAssignFlowId: selfAssign, ContactHooks: hooks,
	}); err != nil {
		return fmt.Errorf("could not update task template: %w", err)
	}
	return cr.restoreTags(ctx, svc, b.Arn, id, b.Tags)
}

// mapQuickConnectDefaults maps the default values of a template's QUICK_CONNECT fields to the instance restored into: a
// quick connect's ID, or its ARN, to the quick connect of the same name there. The API reference doesn't say what form
// the value takes, so any other is kept as it is. One with no match there (a quick connect deleted since the template
// named it, say) is left out, with a warning, rather than refuse the template for it. In the instance the backup came
// from, the backed-up ID is sent as it is, unchecked, unless this restore made that quick connect again (then its new
// ID). A stub, made before the quick
// connects are, gets none of these defaults: the template is restored whole later.
func (m *mapper) mapQuickConnectDefaults(ctx context.Context, template string, fields []types.TaskTemplateField,
	values []types.TaskTemplateDefaultFieldValue, stub bool) ([]types.TaskTemplateDefaultFieldValue, error) {
	quickConnect := map[string]bool{}
	for _, f := range fields {
		if f.Id != nil && f.Type == types.TaskTemplateFieldTypeQuickConnect {
			quickConnect[aws.ToString(f.Id.Name)] = true
		}
	}
	out := make([]types.TaskTemplateDefaultFieldValue, 0, len(values))
	for _, v := range values {
		if v.Id == nil || !quickConnect[aws.ToString(v.Id.Name)] {
			out = append(out, v)
			continue
		}
		if stub {
			continue
		}
		s := aws.ToString(v.DefaultValue)
		var err error
		if bareIDPattern.FindString(s) == s && s != "" {
			v.DefaultValue, err = m.refID(ctx, QuickConnects, v.DefaultValue, "")
		} else {
			v.DefaultValue, err = m.mapContent(ctx, v.DefaultValue)
		}
		if errors.Is(err, ErrUnmapped) {
			m.warn("task template %q: field %q's default quick connect is left out: %v", template,
				aws.ToString(v.Id.Name), err)
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// templateConstraints returns c with every list set: Connect refuses a template whose constraints, or any of their
// lists, are missing (PropertyValidationException), as a backup's file may leave them out when empty
func templateConstraints(c *types.TaskTemplateConstraints) *types.TaskTemplateConstraints {
	out := types.TaskTemplateConstraints{}
	if c != nil {
		out = *c
	}
	if out.InvisibleFields == nil {
		out.InvisibleFields = []types.InvisibleFieldInfo{}
	}
	if out.ReadOnlyFields == nil {
		out.ReadOnlyFields = []types.ReadOnlyFieldInfo{}
	}
	if out.RequiredFields == nil {
		out.RequiredFields = []types.RequiredFieldInfo{}
	}
	return &out
}

// templateDefaults returns d with its list set, as templateConstraints does for constraints
func templateDefaults(d *types.TaskTemplateDefaults) *types.TaskTemplateDefaults {
	out := types.TaskTemplateDefaults{}
	if d != nil {
		out = *d
	}
	if out.DefaultFieldValues == nil {
		out.DefaultFieldValues = []types.TaskTemplateDefaultFieldValue{}
	}
	return &out
}
