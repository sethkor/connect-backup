package connect_backup

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// The fake instance's task templates' IDs
const (
	testTaskTemplateID         = "00000000-0000-0000-0000-0000000000c0"
	testInactiveTaskTemplateID = "00000000-0000-0000-0000-0000000000c1"
)

// testTaskTemplates are the fake instance's task templates, as GetTaskTemplate answers for them: an active one naming
// the flow (and the flow module, as its wrap-up hook), with fields, constraints, a default and tags, and an inactive
// one with a field alone
func testTaskTemplates() []*connect.GetTaskTemplateOutput {
	note := &types.TaskTemplateFieldIdentifier{Name: aws.String("note")}
	return []*connect.GetTaskTemplateOutput{
		{
			Arn:           aws.String(testInstanceArn + "/task-template/" + testTaskTemplateID),
			Id:            aws.String(testTaskTemplateID),
			InstanceId:    aws.String(testInstanceID),
			Name:          aws.String("example-task-template"),
			Description:   aws.String("example task template description"),
			ContactFlowId: aws.String(testFlowID),
			// A flow and, for the wrap-up hook, a flow module: so its restore maps both
			SelfAssignFlowId: aws.String(testFlowID),
			ContactHooks:     &types.TaskTemplateContactHooks{WrapUpFlowId: aws.String(testModuleID)},
			Constraints: &types.TaskTemplateConstraints{
				RequiredFields: []types.RequiredFieldInfo{{Id: note}},
			},
			Defaults: &types.TaskTemplateDefaults{
				DefaultFieldValues: []types.TaskTemplateDefaultFieldValue{{Id: note, DefaultValue: aws.String("example")}},
			},
			Fields: []types.TaskTemplateField{
				{Id: &types.TaskTemplateFieldIdentifier{Name: aws.String("Name")}, Type: types.TaskTemplateFieldTypeName},
				{Id: note, Description: aws.String("example note"), Type: types.TaskTemplateFieldTypeText},
			},
			Status: types.TaskTemplateStatusActive,
			Tags:   map[string]string{"team": "example"},
		},
		{
			Arn:        aws.String(testInstanceArn + "/task-template/" + testInactiveTaskTemplateID),
			Id:         aws.String(testInactiveTaskTemplateID),
			InstanceId: aws.String(testInstanceID),
			Name:       aws.String("example-inactive-task-template"),
			Fields: []types.TaskTemplateField{
				{Id: &types.TaskTemplateFieldIdentifier{Name: aws.String("Name")}, Type: types.TaskTemplateFieldTypeName},
			},
			Status: types.TaskTemplateStatusInactive,
		},
	}
}

// testTaskTemplatePages are the task templates as ListTaskTemplates lists them, one to a page, so the backup must
// follow NextToken to get them all
func testTaskTemplatePages() [][]types.TaskTemplateMetadata {
	var pages [][]types.TaskTemplateMetadata
	for _, t := range testTaskTemplates() {
		pages = append(pages, []types.TaskTemplateMetadata{{Arn: t.Arn, Id: t.Id, Name: t.Name, Status: t.Status}})
	}
	return pages
}

func (f *fakeConnect) ListTaskTemplates(_ context.Context, in *connect.ListTaskTemplatesInput, _ ...func(*connect.Options)) (*connect.ListTaskTemplatesOutput, error) {
	if err := f.errs["ListTaskTemplates"]; err != nil {
		return nil, err
	}
	page, next, err := pageOf(testTaskTemplatePages(), in.NextToken)
	if err != nil {
		return nil, err
	}
	return &connect.ListTaskTemplatesOutput{TaskTemplates: page, NextToken: next}, nil
}

// GetTaskTemplate gets the listed task template with the ID asked for
func (f *fakeConnect) GetTaskTemplate(_ context.Context, in *connect.GetTaskTemplateInput, _ ...func(*connect.Options)) (*connect.GetTaskTemplateOutput, error) {
	if err := f.errs["GetTaskTemplate"]; err != nil {
		return nil, err
	}
	if f.noTaskTemplate {
		return &connect.GetTaskTemplateOutput{}, nil
	}
	for _, t := range testTaskTemplates() {
		if aws.ToString(t.Id) == aws.ToString(in.TaskTemplateId) {
			return t, nil
		}
	}
	return nil, &types.ResourceNotFoundException{Message: aws.String("fake: no such task template")}
}

// testNewTaskTemplateID is the ID CreateTaskTemplate gives the template it makes
const testNewTaskTemplateID = "00000000-0000-0000-0000-0000000000c8"

func (f *fakeConnect) CreateTaskTemplate(_ context.Context, in *connect.CreateTaskTemplateInput, _ ...func(*connect.Options)) (*connect.CreateTaskTemplateOutput, error) {
	f.calls = append(f.calls, in)
	if err := f.errs["CreateTaskTemplate"]; err != nil {
		return nil, err
	}
	return &connect.CreateTaskTemplateOutput{Id: aws.String(testNewTaskTemplateID),
		Arn: aws.String(testInstanceArn + "/task-template/" + testNewTaskTemplateID)}, nil
}

func (f *fakeConnect) UpdateTaskTemplate(_ context.Context, in *connect.UpdateTaskTemplateInput, _ ...func(*connect.Options)) (*connect.UpdateTaskTemplateOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.UpdateTaskTemplateOutput{}, f.errs["UpdateTaskTemplate"]
}
