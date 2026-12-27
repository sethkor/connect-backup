package connect_backup

import (
	"context"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

func (f *fakeConnect) ListContactFlows(_ context.Context, _ *connect.ListContactFlowsInput, _ ...func(*connect.Options)) (*connect.ListContactFlowsOutput, error) {
	if err := f.errs["ListContactFlows"]; err != nil {
		return nil, err
	}
	if f.flowArchived {
		return &connect.ListContactFlowsOutput{}, nil
	}
	return &connect.ListContactFlowsOutput{ContactFlowSummaryList: []types.ContactFlowSummary{{
		Arn:  aws.String(testInstanceArn + "/contact-flow/" + testFlowID),
		Id:   aws.String(testFlowID),
		Name: aws.String("example-flow"),
	}}}, nil
}

func (f *fakeConnect) SearchContactFlows(_ context.Context, in *connect.SearchContactFlowsInput, _ ...func(*connect.Options)) (*connect.SearchContactFlowsOutput, error) {
	if err := f.errs["SearchContactFlows"]; err != nil {
		return nil, err
	}
	if !f.flowArchived || in.SearchCriteria == nil || in.SearchCriteria.StateCondition != types.ContactFlowStateArchived {
		return &connect.SearchContactFlowsOutput{}, nil
	}
	flow := testFlow()
	return &connect.SearchContactFlowsOutput{ContactFlows: []types.ContactFlow{flow}}, nil
}

// archivedUpdate is Connect's refusal of a change to an archived flow or module
func archivedUpdate(id *string) error {
	return &types.InvalidRequestException{Message: aws.String("Contact flow module " + aws.ToString(id) + " is archived, update invalid")}
}

func (f *fakeConnect) UpdateContactFlowMetadata(_ context.Context, in *connect.UpdateContactFlowMetadataInput, _ ...func(*connect.Options)) (*connect.UpdateContactFlowMetadataOutput, error) {
	if err := f.errs["UpdateContactFlowMetadata"]; err != nil {
		return nil, err
	}
	if f.flowArchived && in.ContactFlowState != types.ContactFlowStateActive {
		return nil, archivedUpdate(in.ContactFlowId)
	}
	f.flowArchived = in.ContactFlowState == types.ContactFlowStateArchived
	f.calls = append(f.calls, in)
	return &connect.UpdateContactFlowMetadataOutput{}, nil
}

func (f *fakeConnect) DescribeContactFlow(_ context.Context, in *connect.DescribeContactFlowInput, _ ...func(*connect.Options)) (*connect.DescribeContactFlowOutput, error) {
	if err := f.errs["DescribeContactFlow"]; err != nil && !strings.Contains(aws.ToString(in.ContactFlowId), ":") {
		return nil, err
	}
	if v, err := f.flowVersion(aws.ToString(in.ContactFlowId)); v != nil || err != nil {
		return &connect.DescribeContactFlowOutput{ContactFlow: v}, err
	}
	if f.flow != nil {
		return &connect.DescribeContactFlowOutput{ContactFlow: f.flow}, nil
	}
	flow := testFlow()
	flow.Tags = testTags()
	if f.flowArchived {
		flow.State = types.ContactFlowStateArchived
	}
	return &connect.DescribeContactFlowOutput{ContactFlow: &flow}, nil
}

func (f *fakeConnect) ListContactFlowModules(_ context.Context, in *connect.ListContactFlowModulesInput, _ ...func(*connect.Options)) (*connect.ListContactFlowModulesOutput, error) {
	if err := f.errs["ListContactFlowModules"]; err != nil {
		return nil, err
	}
	if (in.ContactFlowModuleState == types.ContactFlowModuleStateArchived) != f.moduleArchived {
		return &connect.ListContactFlowModulesOutput{}, nil
	}
	return &connect.ListContactFlowModulesOutput{ContactFlowModulesSummaryList: []types.ContactFlowModuleSummary{{
		Id:   aws.String(testModuleID),
		Name: aws.String("example-module"),
	}}}, nil
}

func (f *fakeConnect) DescribeContactFlowModule(_ context.Context, in *connect.DescribeContactFlowModuleInput, _ ...func(*connect.Options)) (*connect.DescribeContactFlowModuleOutput, error) {
	if err := f.errs["DescribeContactFlowModule"]; err != nil && !strings.Contains(aws.ToString(in.ContactFlowModuleId), ":") {
		return nil, err
	}
	if v, err := f.moduleVersion(aws.ToString(in.ContactFlowModuleId)); v != nil || err != nil {
		return &connect.DescribeContactFlowModuleOutput{ContactFlowModule: v}, err
	}
	if f.flowModule != nil {
		return &connect.DescribeContactFlowModuleOutput{ContactFlowModule: f.flowModule}, nil
	}
	state := types.ContactFlowModuleStateActive
	if f.moduleArchived {
		state = "archived" // as Connect gives it
	}
	return &connect.DescribeContactFlowModuleOutput{ContactFlowModule: &types.ContactFlowModule{
		Content: aws.String(testPlainContent),
		Id:      aws.String(testModuleID),
		Name:    aws.String("example-module"),
		State:   state,
	}}, nil
}

// Restore calls: each records its input

func (f *fakeConnect) UpdateContactFlowContent(_ context.Context, in *connect.UpdateContactFlowContentInput, _ ...func(*connect.Options)) (*connect.UpdateContactFlowContentOutput, error) {
	if err := f.errs["UpdateContactFlowContent"]; err != nil {
		return nil, err
	}
	if f.flowArchived {
		return nil, archivedUpdate(in.ContactFlowId)
	}
	f.calls = append(f.calls, in)
	return &connect.UpdateContactFlowContentOutput{}, nil
}

func (f *fakeConnect) CreateContactFlow(_ context.Context, in *connect.CreateContactFlowInput, _ ...func(*connect.Options)) (*connect.CreateContactFlowOutput, error) {
	if err := f.errs["CreateContactFlow"]; err != nil {
		return nil, err
	}
	f.calls = append(f.calls, in)
	return &connect.CreateContactFlowOutput{}, nil
}

// testNewModuleID is the flow module CreateContactFlowModule makes
const testNewModuleID = "00000000-0000-0000-0000-000000000031"

func (f *fakeConnect) CreateContactFlowModule(_ context.Context, in *connect.CreateContactFlowModuleInput, _ ...func(*connect.Options)) (*connect.CreateContactFlowModuleOutput, error) {
	if err := f.errs["CreateContactFlowModule"]; err != nil {
		return nil, err
	}
	f.calls = append(f.calls, in)
	return &connect.CreateContactFlowModuleOutput{Id: aws.String(testNewModuleID)}, nil
}

func (f *fakeConnect) UpdateContactFlowModuleContent(_ context.Context, in *connect.UpdateContactFlowModuleContentInput, _ ...func(*connect.Options)) (*connect.UpdateContactFlowModuleContentOutput, error) {
	if err := f.errs["UpdateContactFlowModuleContent"]; err != nil {
		return nil, err
	}
	if f.moduleArchived {
		return nil, archivedUpdate(in.ContactFlowModuleId)
	}
	f.calls = append(f.calls, in)
	return &connect.UpdateContactFlowModuleContentOutput{}, nil
}

func (f *fakeConnect) UpdateContactFlowModuleMetadata(_ context.Context, in *connect.UpdateContactFlowModuleMetadataInput, _ ...func(*connect.Options)) (*connect.UpdateContactFlowModuleMetadataOutput, error) {
	if err := f.errs["UpdateContactFlowModuleMetadata"]; err != nil {
		return nil, err
	}
	if f.moduleArchived && (in.State != types.ContactFlowModuleStateActive || in.Name != nil || in.Description != nil) {
		return nil, archivedUpdate(in.ContactFlowModuleId)
	}
	if in.State != "" {
		f.moduleArchived = in.State == types.ContactFlowModuleStateArchived
	}
	f.calls = append(f.calls, in)
	return &connect.UpdateContactFlowModuleMetadataOutput{}, nil
}

// UpdateContactFlowName is RenameFlows's call; it records its input
func (f *fakeConnect) UpdateContactFlowName(_ context.Context, in *connect.UpdateContactFlowNameInput, _ ...func(*connect.Options)) (*connect.UpdateContactFlowNameOutput, error) {
	if err := f.errs["UpdateContactFlowName"]; err != nil {
		return nil, err
	}
	f.calls = append(f.calls, in)
	return &connect.UpdateContactFlowNameOutput{}, nil
}
