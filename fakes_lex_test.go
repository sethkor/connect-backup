package connect_backup

import (
	"cmp"
	"context"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/lexmodelsv2"
	lextypes "github.com/aws/aws-sdk-go-v2/service/lexmodelsv2/types"
	"github.com/aws/smithy-go"
)

// errLexDenied is Lex denying a call: its SDK has no type for it, so it comes as a generic API error
var errLexDenied = &smithy.GenericAPIError{Code: "AccessDeniedException", Message: "not authorized to perform lex:DescribeBot"}

// fakeLex gives every bot and alias the same names. errs makes a call fail: the error under the method's name, or under
// "<method> <bot ID>" (or an alias's, as calls has it), is its answer. calls records each call as "<method> <bot ID>", or "<method> <bot ID>/<alias ID>",
// and regions the Region each was sent to.
type fakeLex struct {
	errs    map[string]error
	calls   []string
	regions []string
	// exportStates are an export's status each time it's described, the last one from then on: Completed when empty
	exportStates []lextypes.ExportStatus
	described    int
	// versions are the versions aliases point to, by alias ID: 3 for one not in it
	versions map[string]string
	// onDescribeExport, when set, is called as an export is described; deletedCtxErr is the delete's context's error
	onDescribeExport func()
	onCreateExport   func() // and this as one is made
	deletedCtxErr    error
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
	return &lexmodelsv2.DescribeBotOutput{BotId: in.BotId, BotName: aws.String("ExampleV2Bot"),
		RoleArn: aws.String(testLexRoleArn), DataPrivacy: &lextypes.DataPrivacy{}, IdleSessionTTLInSeconds: aws.Int32(300)}, nil
}

func (f *fakeLex) DescribeBotAlias(_ context.Context, in *lexmodelsv2.DescribeBotAliasInput, optFns ...func(*lexmodelsv2.Options)) (*lexmodelsv2.DescribeBotAliasOutput, error) {
	id := aws.ToString(in.BotId)
	f.record("DescribeBotAlias "+id+"/"+aws.ToString(in.BotAliasId), optFns)
	if err := cmp.Or(f.answer("DescribeBotAlias", id), f.errs["DescribeBotAlias "+id+"/"+aws.ToString(in.BotAliasId)]); err != nil {
		return nil, err
	}
	return &lexmodelsv2.DescribeBotAliasOutput{BotId: in.BotId, BotAliasId: in.BotAliasId,
		BotAliasName: aws.String("live"), BotVersion: aws.String(cmp.Or(f.versions[aws.ToString(in.BotAliasId)], "3")),
		BotAliasLocaleSettings: map[string]lextypes.BotAliasLocaleSettings{"en_US": {Enabled: true,
			CodeHookSpecification: &lextypes.CodeHookSpecification{LambdaCodeHook: &lextypes.LambdaCodeHook{
				CodeHookInterfaceVersion: aws.String("1.0"), LambdaARN: aws.String(testFunctionA)}}}}}, nil
}

// testLexRoleArn is the role every bot has
const testLexRoleArn = "arn:aws:iam::000000000000:role/example-lex-role"

func (f *fakeLex) CreateExport(ctx context.Context, in *lexmodelsv2.CreateExportInput, optFns ...func(*lexmodelsv2.Options)) (*lexmodelsv2.CreateExportOutput, error) {
	bot := in.ResourceSpecification.BotExportSpecification
	f.record("CreateExport "+aws.ToString(bot.BotId)+"/"+aws.ToString(bot.BotVersion), optFns)
	if f.onCreateExport != nil {
		f.onCreateExport()
	}
	if err := cmp.Or(ctx.Err(), f.answer("CreateExport", aws.ToString(bot.BotId))); err != nil {
		return nil, err
	}
	return &lexmodelsv2.CreateExportOutput{ExportId: aws.String("EXPORT")}, nil
}

func (f *fakeLex) DescribeExport(_ context.Context, in *lexmodelsv2.DescribeExportInput, optFns ...func(*lexmodelsv2.Options)) (*lexmodelsv2.DescribeExportOutput, error) {
	f.record("DescribeExport "+aws.ToString(in.ExportId), optFns)
	if f.onDescribeExport != nil {
		f.onDescribeExport()
	}
	if err := f.answer("DescribeExport", ""); err != nil {
		return nil, err
	}
	status := lextypes.ExportStatusCompleted
	if len(f.exportStates) > 0 {
		status = f.exportStates[min(f.described, len(f.exportStates)-1)]
	}
	f.described++
	out := &lexmodelsv2.DescribeExportOutput{ExportId: in.ExportId, ExportStatus: status}
	switch status {
	case lextypes.ExportStatusCompleted:
		out.DownloadUrl = aws.String("https://" + testAudioHost + "/export.zip?X-Amz-Signature=" + testSignature)
	case lextypes.ExportStatusFailed:
		out.FailureReasons = []string{"example reason"}
	}
	return out, nil
}

func (f *fakeLex) DeleteExport(ctx context.Context, in *lexmodelsv2.DeleteExportInput, optFns ...func(*lexmodelsv2.Options)) (*lexmodelsv2.DeleteExportOutput, error) {
	f.record("DeleteExport "+aws.ToString(in.ExportId), optFns)
	f.deletedCtxErr = ctx.Err()
	if err := f.answer("DeleteExport", ""); err != nil {
		return nil, err
	}
	return &lexmodelsv2.DeleteExportOutput{}, nil
}
