package connect_backup

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/lexmodelsv2"
	"github.com/aws/smithy-go"
)

// errLexDenied is Lex denying a call: its SDK has no type for it, so it comes as a generic API error
var errLexDenied = &smithy.GenericAPIError{Code: "AccessDeniedException", Message: "not authorized to perform lex:DescribeBot"}

// fakeLex gives every bot and alias the same names. errs makes a call fail: the error under the method's name, or under
// "<method> <bot ID>", is its answer. calls records each call as "<method> <bot ID>", or "<method> <bot ID>/<alias ID>",
// and regions the Region each was sent to.
type fakeLex struct {
	errs    map[string]error
	calls   []string
	regions []string
}

func (f *fakeLex) record(call string, optFns []func(*lexmodelsv2.Options)) {
	var o lexmodelsv2.Options
	for _, fn := range optFns {
		fn(&o)
	}
	f.calls, f.regions = append(f.calls, call), append(f.regions, o.Region)
}

func (f *fakeLex) answer(method, botID string) error {
	if err := f.errs[method]; err != nil {
		return err
	}
	return f.errs[method+" "+botID]
}

func (f *fakeLex) DescribeBot(_ context.Context, in *lexmodelsv2.DescribeBotInput, optFns ...func(*lexmodelsv2.Options)) (*lexmodelsv2.DescribeBotOutput, error) {
	id := aws.ToString(in.BotId)
	f.record("DescribeBot "+id, optFns)
	if err := f.answer("DescribeBot", id); err != nil {
		return nil, err
	}
	return &lexmodelsv2.DescribeBotOutput{BotId: in.BotId, BotName: aws.String("ExampleV2Bot")}, nil
}

func (f *fakeLex) DescribeBotAlias(_ context.Context, in *lexmodelsv2.DescribeBotAliasInput, optFns ...func(*lexmodelsv2.Options)) (*lexmodelsv2.DescribeBotAliasOutput, error) {
	id := aws.ToString(in.BotId)
	f.record("DescribeBotAlias "+id+"/"+aws.ToString(in.BotAliasId), optFns)
	if err := f.answer("DescribeBotAlias", id); err != nil {
		return nil, err
	}
	return &lexmodelsv2.DescribeBotAliasOutput{BotId: in.BotId, BotAliasId: in.BotAliasId,
		BotAliasName: aws.String("live"), BotVersion: aws.String("3")}, nil
}
