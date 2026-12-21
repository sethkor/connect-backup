package connect_backup

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// testPredefinedAttributes are the fake instance's predefined attributes, as DescribePredefinedAttribute answers for
// them: one with values, purposes and a configuration, and one with values alone
func testPredefinedAttributes() []types.PredefinedAttribute {
	return []types.PredefinedAttribute{
		{
			Name:     aws.String("example-language"),
			Values:   &types.PredefinedAttributeValuesMemberStringList{Value: []string{"English", "French"}},
			Purposes: []string{"proficiency"},
			AttributeConfiguration: &types.PredefinedAttributeConfiguration{
				EnableValueValidationOnAssociation: true,
			},
		},
		{
			Name:   aws.String("example-skill"),
			Values: &types.PredefinedAttributeValuesMemberStringList{Value: []string{"billing"}},
		},
	}
}

// testPredefinedAttributePages are the attributes as ListPredefinedAttributes lists them, one to a page, so the
// backup must follow NextToken to get them all
func testPredefinedAttributePages() [][]types.PredefinedAttributeSummary {
	var pages [][]types.PredefinedAttributeSummary
	for _, a := range testPredefinedAttributes() {
		pages = append(pages, []types.PredefinedAttributeSummary{{Name: a.Name}})
	}
	return pages
}

func (f *fakeConnect) ListPredefinedAttributes(_ context.Context, in *connect.ListPredefinedAttributesInput, _ ...func(*connect.Options)) (*connect.ListPredefinedAttributesOutput, error) {
	if err := f.errs["ListPredefinedAttributes"]; err != nil {
		return nil, err
	}
	page, next, err := pageOf(testPredefinedAttributePages(), in.NextToken)
	if err != nil {
		return nil, err
	}
	return &connect.ListPredefinedAttributesOutput{PredefinedAttributeSummaryList: page, NextToken: next}, nil
}

// DescribePredefinedAttribute describes the listed attribute of the name asked for
func (f *fakeConnect) DescribePredefinedAttribute(_ context.Context, in *connect.DescribePredefinedAttributeInput, _ ...func(*connect.Options)) (*connect.DescribePredefinedAttributeOutput, error) {
	if err := f.errs["DescribePredefinedAttribute"]; err != nil {
		return nil, err
	}
	if f.noPredefinedAttribute {
		return &connect.DescribePredefinedAttributeOutput{}, nil
	}
	for _, a := range testPredefinedAttributes() {
		if aws.ToString(a.Name) == aws.ToString(in.Name) {
			if f.predefinedAttributeValues != nil {
				a.Values = f.predefinedAttributeValues
			}
			return &connect.DescribePredefinedAttributeOutput{PredefinedAttribute: &a}, nil
		}
	}
	return nil, &types.ResourceNotFoundException{Message: aws.String("fake: no such predefined attribute")}
}

func (f *fakeConnect) CreatePredefinedAttribute(_ context.Context, in *connect.CreatePredefinedAttributeInput, _ ...func(*connect.Options)) (*connect.CreatePredefinedAttributeOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.CreatePredefinedAttributeOutput{}, f.errs["CreatePredefinedAttribute"]
}

func (f *fakeConnect) UpdatePredefinedAttribute(_ context.Context, in *connect.UpdatePredefinedAttributeInput, _ ...func(*connect.Options)) (*connect.UpdatePredefinedAttributeOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.UpdatePredefinedAttributeOutput{}, f.errs["UpdatePredefinedAttribute"]
}
