package connect_backup

import (
	"context"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

func (f *fakeConnect) ListInstances(_ context.Context, _ *connect.ListInstancesInput, _ ...func(*connect.Options)) (*connect.ListInstancesOutput, error) {
	if err := f.errs["ListInstances"]; err != nil {
		return nil, err
	}
	return &connect.ListInstancesOutput{InstanceSummaryList: []types.InstanceSummary{{
		Id:            aws.String(testInstanceID),
		InstanceAlias: aws.String("example-instance"),
	}}}, nil
}

func (f *fakeConnect) DescribeInstance(_ context.Context, _ *connect.DescribeInstanceInput, _ ...func(*connect.Options)) (*connect.DescribeInstanceOutput, error) {
	if err := f.errs["DescribeInstance"]; err != nil {
		return nil, err
	}
	return &connect.DescribeInstanceOutput{Instance: &types.Instance{
		Arn:                 aws.String(testInstanceArn),
		Id:                  aws.String(testInstanceID),
		InboundCallsEnabled: aws.Bool(true),
		InstanceAlias:       aws.String("example-instance"),
	}}, nil
}

func (f *fakeConnect) ListInstanceAttributes(_ context.Context, _ *connect.ListInstanceAttributesInput, _ ...func(*connect.Options)) (*connect.ListInstanceAttributesOutput, error) {
	if err := f.errs["ListInstanceAttributes"]; err != nil {
		return nil, err
	}
	return &connect.ListInstanceAttributesOutput{Attributes: []types.Attribute{{
		AttributeType: types.InstanceAttributeTypeContactflowLogs,
		Value:         aws.String("true"),
	}}}, nil
}

func (f *fakeConnect) ListLambdaFunctions(_ context.Context, _ *connect.ListLambdaFunctionsInput, _ ...func(*connect.Options)) (*connect.ListLambdaFunctionsOutput, error) {
	if err := f.errs["ListLambdaFunctions"]; err != nil {
		return nil, err
	}
	return &connect.ListLambdaFunctionsOutput{LambdaFunctions: []string{
		"arn:aws:lambda:us-east-1:000000000000:function:example-function",
	}}, nil
}

func (f *fakeConnect) ListLexBots(_ context.Context, _ *connect.ListLexBotsInput, _ ...func(*connect.Options)) (*connect.ListLexBotsOutput, error) {
	if err := f.errs["ListLexBots"]; err != nil {
		return nil, err
	}
	return &connect.ListLexBotsOutput{LexBots: []types.LexBot{{
		LexRegion: aws.String("us-east-1"),
		Name:      aws.String("ExampleBot"),
	}}}, nil
}

// ListBots answers for Lex V2 only, the one version backupLex asks it for: V1 bots come from ListLexBots
func (f *fakeConnect) ListBots(_ context.Context, in *connect.ListBotsInput, _ ...func(*connect.Options)) (*connect.ListBotsOutput, error) {
	if err := f.errs["ListBots"]; err != nil {
		return nil, err
	}
	if f.listBotsErr != nil {
		return nil, f.listBotsErr
	}
	if in.LexVersion != types.LexVersionV2 {
		return nil, fmt.Errorf("fake ListBots: LexVersion %q, want %q", in.LexVersion, types.LexVersionV2)
	}
	return &connect.ListBotsOutput{LexBots: []types.LexBotConfig{{
		LexV2Bot: &types.LexV2Bot{AliasArn: aws.String(testLexV2AliasArn)},
	}}}, nil
}
