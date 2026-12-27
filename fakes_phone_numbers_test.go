package connect_backup

import (
	"context"
	"errors"
	"strings"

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

// testGroupPhoneNumber is a number claimed to a traffic distribution group, with testOtherPhoneID as its ID
const testGroupPhoneNumber = "+10000000009"

func (f *fakeConnect) ListPhoneNumbersV2(_ context.Context, in *connect.ListPhoneNumbersV2Input, _ ...func(*connect.Options)) (*connect.ListPhoneNumbersV2Output, error) {
	if err := f.errs["ListPhoneNumbersV2"]; err != nil {
		return nil, err
	}
	if in.TargetArn != nil {
		if in.InstanceId != nil {
			return nil, errors.New("fake: InstanceId and TargetArn, where Connect takes one")
		}
		f.numberTargets = append(f.numberTargets, *in.TargetArn)
		return &connect.ListPhoneNumbersV2Output{ListPhoneNumbersSummaryList: f.groupNumbers[*in.TargetArn]}, f.groupNumbersErr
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

// groupNumber is testGroupPhoneNumber as ListPhoneNumbersV2 gives it for the group whose ARN is group
func groupNumber(group string) types.ListPhoneNumbersSummary {
	return types.ListPhoneNumbersSummary{PhoneNumber: aws.String(testGroupPhoneNumber), PhoneNumberId: aws.String(testOtherPhoneID),
		PhoneNumberArn: aws.String("arn:aws:connect:us-east-1:000000000000:phone-number/" + testOtherPhoneID), TargetArn: aws.String(group)}
}

func (f *fakeConnect) DescribePhoneNumber(_ context.Context, in *connect.DescribePhoneNumberInput, _ ...func(*connect.Options)) (*connect.DescribePhoneNumberOutput, error) {
	if err := f.errs["DescribePhoneNumber"]; err != nil {
		return nil, err
	}
	if f.noPhoneNumberInAnswer {
		return &connect.DescribePhoneNumberOutput{}, nil
	}
	switch ref := aws.ToString(in.PhoneNumberId); {
	case ref == testOtherPhoneID:
		// As Connect answers in the group's other Region
		return nil, &types.ResourceNotFoundException{Message: aws.String("fake: a group's number by its ID")}
	case strings.HasSuffix(ref, "/"+testOtherPhoneID):
		n := groupNumber(testTDGArnPrefix + testTDGID)
		return &connect.DescribePhoneNumberOutput{ClaimedPhoneNumberSummary: &types.ClaimedPhoneNumberSummary{
			PhoneNumber: n.PhoneNumber, PhoneNumberArn: n.PhoneNumberArn, PhoneNumberId: n.PhoneNumberId, TargetArn: n.TargetArn}}, nil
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
