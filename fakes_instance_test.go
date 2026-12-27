package connect_backup

import (
	"context"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// fakeCommon is what a fakeConnect's instance-wide lists answer with in place of the defaults: each field that's nil
// keeps its default, and an empty one answers with none
type fakeCommon struct {
	lambdas    []string
	lexBots    []types.LexBot
	lexV2Bots  []types.LexV2Bot
	attributes []types.Attribute
}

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
	o := &connect.DescribeInstanceOutput{Instance: &types.Instance{
		Arn:                 aws.String(testInstanceArn),
		Id:                  aws.String(testInstanceID),
		InboundCallsEnabled: aws.Bool(true),
		InstanceAlias:       aws.String("example-instance"),
	}}
	if o.Instance.IdentityManagementType = f.identity; f.identity == "" {
		o.Instance.IdentityManagementType = types.DirectoryTypeConnectManaged
	}
	if !f.traffic.notReplicated {
		o.ReplicationConfiguration = &types.ReplicationConfiguration{SourceRegion: aws.String("us-east-1")}
	}
	return o, nil
}

func (f *fakeConnect) ListInstanceAttributes(_ context.Context, _ *connect.ListInstanceAttributesInput, _ ...func(*connect.Options)) (*connect.ListInstanceAttributesOutput, error) {
	if err := f.errs["ListInstanceAttributes"]; err != nil {
		return nil, err
	}
	if f.commonFake != nil && f.commonFake.attributes != nil {
		return &connect.ListInstanceAttributesOutput{Attributes: f.commonFake.attributes}, nil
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
	if f.commonFake != nil && f.commonFake.lambdas != nil {
		return &connect.ListLambdaFunctionsOutput{LambdaFunctions: f.commonFake.lambdas}, nil
	}
	return &connect.ListLambdaFunctionsOutput{LambdaFunctions: []string{
		"arn:aws:lambda:us-east-1:000000000000:function:example-function",
	}}, nil
}

func (f *fakeConnect) ListLexBots(_ context.Context, _ *connect.ListLexBotsInput, _ ...func(*connect.Options)) (*connect.ListLexBotsOutput, error) {
	if err := f.errs["ListLexBots"]; err != nil {
		return nil, err
	}
	if f.commonFake != nil && f.commonFake.lexBots != nil {
		return &connect.ListLexBotsOutput{LexBots: f.commonFake.lexBots}, nil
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
	if f.commonFake != nil && f.commonFake.lexV2Bots != nil {
		var bots []types.LexBotConfig
		for _, b := range f.commonFake.lexV2Bots {
			bots = append(bots, types.LexBotConfig{LexV2Bot: &b})
		}
		return &connect.ListBotsOutput{LexBots: bots}, nil
	}
	return &connect.ListBotsOutput{LexBots: []types.LexBotConfig{{
		LexV2Bot: &types.LexV2Bot{AliasArn: aws.String(testLexV2AliasArn)},
	}}}, nil
}

// The instance-wide restore calls record their inputs in calls and fail with errs, under the method's name

func (f *fakeConnect) AssociateLambdaFunction(_ context.Context, in *connect.AssociateLambdaFunctionInput, _ ...func(*connect.Options)) (*connect.AssociateLambdaFunctionOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.AssociateLambdaFunctionOutput{}, f.errs["AssociateLambdaFunction"]
}

func (f *fakeConnect) DisassociateLambdaFunction(_ context.Context, in *connect.DisassociateLambdaFunctionInput, _ ...func(*connect.Options)) (*connect.DisassociateLambdaFunctionOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.DisassociateLambdaFunctionOutput{}, f.errs["DisassociateLambdaFunction"]
}

func (f *fakeConnect) AssociateLexBot(_ context.Context, in *connect.AssociateLexBotInput, _ ...func(*connect.Options)) (*connect.AssociateLexBotOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.AssociateLexBotOutput{}, f.errs["AssociateLexBot"]
}

func (f *fakeConnect) DisassociateLexBot(_ context.Context, in *connect.DisassociateLexBotInput, _ ...func(*connect.Options)) (*connect.DisassociateLexBotOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.DisassociateLexBotOutput{}, f.errs["DisassociateLexBot"]
}

func (f *fakeConnect) AssociateBot(_ context.Context, in *connect.AssociateBotInput, _ ...func(*connect.Options)) (*connect.AssociateBotOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.AssociateBotOutput{}, f.errs["AssociateBot"]
}

func (f *fakeConnect) DisassociateBot(_ context.Context, in *connect.DisassociateBotInput, _ ...func(*connect.Options)) (*connect.DisassociateBotOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.DisassociateBotOutput{}, f.errs["DisassociateBot"]
}

func (f *fakeConnect) UpdateInstanceAttribute(_ context.Context, in *connect.UpdateInstanceAttributeInput, _ ...func(*connect.Options)) (*connect.UpdateInstanceAttributeOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.UpdateInstanceAttributeOutput{}, f.errs["UpdateInstanceAttribute"]
}
