package connect_backup

import (
	"context"
	"errors"
	"fmt"
	"log"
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
	log.Println("Backing up Task Templates")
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
	return cb.done(TaskTemplates, wrapf(cb.TheWriter.write(b), "write task template %q", name))
}
