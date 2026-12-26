package connect_backup

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// testExtractionDefinitions are the instance's extraction definitions
func testExtractionDefinitions() []types.ExtractionDefinition {
	definition := func(id, name string) types.ExtractionDefinition {
		return types.ExtractionDefinition{
			CreatedTime: aws.Time(testTime), Display: &types.ExtractionDefinitionDisplay{Label: aws.String("Example")},
			ExtractionConfiguration: &types.ExtractionConfiguration{PromptHint: aws.String("the order number"),
				NotFoundBehavior: &types.ExtractionDefinitionNotFoundBehavior{DefaultValue: aws.String("none")}},
			ExtractionDefinitionArn: aws.String(testInstanceArn + "/extraction-definition/" + id), ExtractionDefinitionId: aws.String(id),
			LastUpdatedBy: aws.String(testInstanceArn + "/agent/" + testUserID), LastUpdatedTime: aws.Time(testTime), Name: aws.String(name),
		}
	}
	return []types.ExtractionDefinition{
		definition("00000000-0000-0000-0000-000000000191", "example-extraction"),
		definition("00000000-0000-0000-0000-000000000192", "example-other-extraction"),
	}
}

// ListExtractionDefinitions lists the definitions one to a page
func (f *fakeConnect) ListExtractionDefinitions(_ context.Context, in *connect.ListExtractionDefinitionsInput, _ ...func(*connect.Options)) (*connect.ListExtractionDefinitionsOutput, error) {
	if err := f.errs["ListExtractionDefinitions"]; err != nil {
		return nil, err
	}
	if err := f.errs["ListExtractionDefinitions later page"]; err != nil && in.NextToken != nil {
		return nil, err
	}
	if err := checkList(in.InstanceId, in.MaxResults); err != nil {
		return nil, err
	}
	var pages [][]types.ExtractionDefinitionSummary
	for _, d := range testExtractionDefinitions() {
		pages = append(pages, []types.ExtractionDefinitionSummary{{ExtractionDefinitionArn: d.ExtractionDefinitionArn,
			ExtractionDefinitionId: d.ExtractionDefinitionId, Name: d.Name}})
	}
	page, next, err := pageOf(pages, in.NextToken)
	if err != nil {
		return nil, err
	}
	return &connect.ListExtractionDefinitionsOutput{ExtractionDefinitionSummaryList: page, NextToken: next}, nil
}

func (f *fakeConnect) DescribeExtractionDefinition(_ context.Context, in *connect.DescribeExtractionDefinitionInput, _ ...func(*connect.Options)) (*connect.DescribeExtractionDefinitionOutput, error) {
	if err := f.errs["DescribeExtractionDefinition"]; err != nil {
		return nil, err
	}
	if f.noNewerTypeInAnswer {
		return &connect.DescribeExtractionDefinitionOutput{}, nil
	}
	for _, d := range testExtractionDefinitions() {
		if aws.ToString(d.ExtractionDefinitionId) == aws.ToString(in.ExtractionDefinitionId) {
			return &connect.DescribeExtractionDefinitionOutput{ExtractionDefinition: &d}, inInstance(in.InstanceId)
		}
	}
	return nil, &types.ResourceNotFoundException{Message: aws.String("fake: no such extraction definition")}
}

// testExtractionID is the first extraction definition's ID, and testNewExtractionID the one CreateExtractionDefinition
// gives the definition it makes
const (
	testExtractionID    = "00000000-0000-0000-0000-000000000191"
	testNewExtractionID = "00000000-0000-0000-0000-000000000199"
)

func (f *fakeConnect) CreateExtractionDefinition(_ context.Context, in *connect.CreateExtractionDefinitionInput, _ ...func(*connect.Options)) (*connect.CreateExtractionDefinitionOutput, error) {
	f.calls = append(f.calls, in)
	if err := f.errs["CreateExtractionDefinition"]; err != nil {
		return nil, err
	}
	if f.noNewerTypeInAnswer {
		return &connect.CreateExtractionDefinitionOutput{}, nil
	}
	return &connect.CreateExtractionDefinitionOutput{ExtractionDefinitionId: aws.String(testNewExtractionID)}, nil
}

func (f *fakeConnect) UpdateExtractionDefinition(_ context.Context, in *connect.UpdateExtractionDefinitionInput, _ ...func(*connect.Options)) (*connect.UpdateExtractionDefinitionOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.UpdateExtractionDefinitionOutput{}, f.errs["UpdateExtractionDefinition"]
}

// The other instance's extraction definitions (fakeTarget)

func (f *fakeTarget) ListExtractionDefinitions(context.Context, *connect.ListExtractionDefinitionsInput, ...func(*connect.Options)) (*connect.ListExtractionDefinitionsOutput, error) {
	return &connect.ListExtractionDefinitionsOutput{ExtractionDefinitionSummaryList: summaries(f, ExtractionDefinitions,
		func(id, arn, name *string) types.ExtractionDefinitionSummary {
			return types.ExtractionDefinitionSummary{ExtractionDefinitionId: id, ExtractionDefinitionArn: arn, Name: name}
		})}, nil
}

func (f *fakeTarget) CreateExtractionDefinition(_ context.Context, in *connect.CreateExtractionDefinitionInput, _ ...func(*connect.Options)) (*connect.CreateExtractionDefinitionOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.CreateExtractionDefinitionOutput{ExtractionDefinitionId: f.made()}, nil
}

func (f *fakeTarget) UpdateExtractionDefinition(_ context.Context, in *connect.UpdateExtractionDefinitionInput, _ ...func(*connect.Options)) (*connect.UpdateExtractionDefinitionOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.UpdateExtractionDefinitionOutput{}, nil
}
