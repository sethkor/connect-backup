package connect_backup

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

const testPhoneArn = "arn:aws:connect:us-east-1:000000000000:phone-number/" + testPhoneID

// testFlowAssociationPages are the instance's voice flow associations, in two pages, so the backup must follow
// NextToken: the fake number's, by its ARN, and another number's that isn't claimed to the instance
var testFlowAssociationPages = [][]types.FlowAssociationSummary{
	{{
		FlowId:       aws.String(testFlowID),
		ResourceId:   aws.String(testPhoneArn),
		ResourceType: types.ListFlowAssociationResourceTypeVoicePhoneNumber,
	}},
	{{
		FlowId:       aws.String(testFlowID),
		ResourceId:   aws.String(testOtherPhoneID),
		ResourceType: types.ListFlowAssociationResourceTypeVoicePhoneNumber,
	}},
}

func (f *fakeConnect) ListPhoneNumbersV2(_ context.Context, _ *connect.ListPhoneNumbersV2Input, _ ...func(*connect.Options)) (*connect.ListPhoneNumbersV2Output, error) {
	if err := f.errs["ListPhoneNumbersV2"]; err != nil {
		return nil, err
	}
	if f.noPhoneNumbers {
		return &connect.ListPhoneNumbersV2Output{}, nil
	}
	return &connect.ListPhoneNumbersV2Output{ListPhoneNumbersSummaryList: []types.ListPhoneNumbersSummary{{
		InstanceId:     aws.String(testInstanceID),
		PhoneNumber:    aws.String(testPhoneNumber),
		PhoneNumberArn: aws.String(testPhoneArn),
		PhoneNumberId:  aws.String(testPhoneID),
	}}}, nil
}

func (f *fakeConnect) DescribePhoneNumber(_ context.Context, _ *connect.DescribePhoneNumberInput, _ ...func(*connect.Options)) (*connect.DescribePhoneNumberOutput, error) {
	if err := f.errs["DescribePhoneNumber"]; err != nil {
		return nil, err
	}
	if f.noPhoneNumberInAnswer {
		return &connect.DescribePhoneNumberOutput{}, nil
	}
	return &connect.DescribePhoneNumberOutput{ClaimedPhoneNumberSummary: &types.ClaimedPhoneNumberSummary{
		InstanceId:             aws.String(testInstanceID),
		PhoneNumber:            aws.String(testPhoneNumber),
		PhoneNumberArn:         aws.String(testPhoneArn),
		PhoneNumberCountryCode: types.PhoneNumberCountryCodeUs,
		PhoneNumberDescription: aws.String("example phone number description"),
		PhoneNumberId:          aws.String(testPhoneID),
		PhoneNumberStatus:      &types.PhoneNumberStatus{Status: types.PhoneNumberWorkflowStatusClaimed},
		PhoneNumberType:        types.PhoneNumberTypeDid,
		Tags:                   map[string]string{"team": "example", "aws:cloudformation:stack-name": "example-stack"},
		TargetArn:              aws.String(testInstanceArn),
	}}, nil
}

func (f *fakeConnect) ListFlowAssociations(_ context.Context, in *connect.ListFlowAssociationsInput, _ ...func(*connect.Options)) (*connect.ListFlowAssociationsOutput, error) {
	if err := f.errs["ListFlowAssociations"]; err != nil {
		return nil, err
	}
	if f.noFlowAssociations || in.ResourceType != types.ListFlowAssociationResourceTypeVoicePhoneNumber {
		return &connect.ListFlowAssociationsOutput{}, nil
	}
	pages := testFlowAssociationPages
	if f.flowAssociationPages != nil {
		pages = f.flowAssociationPages
	}
	page, next, err := pageOf(pages, in.NextToken)
	if err != nil {
		return nil, err
	}
	return &connect.ListFlowAssociationsOutput{FlowAssociationSummaryList: page, NextToken: next}, nil
}

// The phone number restore calls record their inputs in calls and fail with errs's error for their name

func (f *fakeConnect) UpdatePhoneNumberMetadata(_ context.Context, in *connect.UpdatePhoneNumberMetadataInput, _ ...func(*connect.Options)) (*connect.UpdatePhoneNumberMetadataOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.UpdatePhoneNumberMetadataOutput{}, f.errs["UpdatePhoneNumberMetadata"]
}

func (f *fakeConnect) AssociatePhoneNumberContactFlow(_ context.Context, in *connect.AssociatePhoneNumberContactFlowInput, _ ...func(*connect.Options)) (*connect.AssociatePhoneNumberContactFlowOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.AssociatePhoneNumberContactFlowOutput{}, f.errs["AssociatePhoneNumberContactFlow"]
}
