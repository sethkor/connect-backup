package connect_backup

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
	"github.com/aws/aws-sdk-go-v2/service/lexmodelsv2"
)

// fakeLexNames is a Lex with these aliases' names, by "<bot ID>/<alias ID>", and no others
type fakeLexNames struct {
	LexRestoreAPI
	names map[string]lexAliasName
	err   error
	calls int
	// regions are those each call was sent to
	regions []string
}

func (f *fakeLexNames) sent(optFns []func(*lexmodelsv2.Options)) {
	var o lexmodelsv2.Options
	for _, fn := range optFns {
		fn(&o)
	}
	f.regions = append(f.regions, o.Region)
}

func (f *fakeLexNames) DescribeBotAlias(_ context.Context, in *lexmodelsv2.DescribeBotAliasInput, optFns ...func(*lexmodelsv2.Options)) (*lexmodelsv2.DescribeBotAliasOutput, error) {
	f.calls++
	f.sent(optFns)
	name, ok := f.names[*in.BotId+"/"+*in.BotAliasId]
	if !ok {
		return nil, cmp.Or[error](f.err, errLexNotFound)
	}
	return &lexmodelsv2.DescribeBotAliasOutput{BotAliasName: aws.String(name.alias)}, f.err
}

func (f *fakeLexNames) DescribeBot(_ context.Context, in *lexmodelsv2.DescribeBotInput, optFns ...func(*lexmodelsv2.Options)) (*lexmodelsv2.DescribeBotOutput, error) {
	f.sent(optFns)
	for id, name := range f.names {
		if strings.HasPrefix(id, *in.BotId+"/") {
			return &lexmodelsv2.DescribeBotOutput{BotName: aws.String(name.bot)}, nil
		}
	}
	return nil, errLexNotFound
}

// TestMapLexAliases checks a flow's bot alias becomes the instance's alias of the same name where the backed-up one is gone,
// and otherwise stays, with a warning when it couldn't be matched
func TestMapLexAliases(t *testing.T) {
	const old, now, other = lexV2ArnPrefix + "OLDBOT/OLDALIAS", lexV2ArnPrefix + "NEWBOT/NEWALIAS", lexV2ArnPrefix + "OTHER/OTHER"
	live := lexAliasName{"ExampleV2Bot", "live"}
	named := `[{"AliasArn":"` + old + `","AliasName":"live","BotName":"ExampleV2Bot","BotVersion":"3"}]`
	for name, tt := range map[string]struct {
		file   string // common/lex-v2-bots.json
		listed []string
		names  map[string]lexAliasName
		lexErr error
		want   string
		says   string // "" for nothing
	}{
		"made again":                {named, []string{other, now}, map[string]lexAliasName{"NEWBOT/NEWALIAS": live, "OTHER/OTHER": {"ExampleV2Bot", "test"}}, nil, now, "→ " + now},
		"still there":               {named, []string{now, old}, map[string]lexAliasName{"OLDBOT/OLDALIAS": live, "NEWBOT/NEWALIAS": live}, nil, old, ""},
		"listed, but gone from Lex": {named, []string{old, now}, map[string]lexAliasName{"NEWBOT/NEWALIAS": live}, nil, now, "→ " + now},
		"Lex can't be asked":        {named, []string{old}, nil, errLexDenied, old, ""},
		"names can't be read":       {named, []string{now}, nil, errLexDenied, old, "could not read the name"},
		"another bot's alias":       {named, []string{now}, map[string]lexAliasName{"NEWBOT/NEWALIAS": {"AnotherBot", "live"}}, nil, old, "has no alias \"live\""},
		"two of the name":           {named, []string{now, other}, map[string]lexAliasName{"NEWBOT/NEWALIAS": live, "OTHER/OTHER": live}, nil, old, "has 2 aliases"},
		"a backup without names":    {`[{"AliasArn":"` + old + `"}]`, []string{now}, map[string]lexAliasName{"NEWBOT/NEWALIAS": live}, nil, old, "doesn't have its name"},
		"a file on its own":         {"", []string{now}, nil, nil, old, "its name isn't known"},
	} {
		t.Run(name, func(t *testing.T) {
			logs := captureLog(t)
			root := t.TempDir()
			if err := os.Mkdir(filepath.Join(root, common), 0o700); err != nil {
				t.Fatal(err)
			}
			if tt.file != "" {
				if err := os.WriteFile(filepath.Join(root, common, "lex-v2-bots.json"), []byte(tt.file), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			bots := []types.LexV2Bot{}
			for _, a := range tt.listed {
				bots = append(bots, types.LexV2Bot{AliasArn: aws.String(a)})
			}
			cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: filepath.Join(root, "flows", "x.json"),
				ConnectSvc: &fakeConnect{commonFake: &fakeCommon{lexV2Bots: bots}}, LexSvc: &fakeLexNames{names: tt.names, err: tt.lexErr}}
			m := cr.mapper(aws.String(testInstanceArn))
			for range 2 {
				content := `{"AliasArn":"` + old + `","Again":"` + old + `"}`
				got, err := m.mapContent(context.Background(), &content)
				if want := `{"AliasArn":"` + tt.want + `","Again":"` + tt.want + `"}`; err != nil || *got != want {
					t.Errorf("mapContent() = %s, %v, want %s", aws.ToString(got), err, want)
				}
			}
			lines := strings.Count(logs.String(), "\n")
			if tt.says == "" && lines > 0 || tt.says != "" && (lines != 1 || !strings.Contains(logs.String(), tt.says)) {
				t.Errorf("the log should say %q, once: %q", tt.says, logs)
			}
		})
	}
}

// TestMapLexAliasesCalls checks content without a bot's alias asks Connect and Lex for nothing, and a stopped restore ends
func TestMapLexAliasesCalls(t *testing.T) {
	lex := &fakeLexNames{}
	// Its ListBots would panic: there's no fake of it
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), ConnectSvc: struct{ ConnectAPI }{}, LexSvc: lex}
	content := `{"Text":"arn:aws:lex:us-east-1:000000000000:bot:Example"}`
	if got, err := cr.mapper(nil).mapContent(context.Background(), &content); err != nil || *got != content || lex.calls > 0 {
		t.Errorf("mapContent() = %s, %v with %d calls to Lex", aws.ToString(got), err, lex.calls)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	captureLog(t)
	cr = ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), ConnectSvc: &fakeConnect{}, LexSvc: lex}
	content = testLexV2AliasArn
	if _, err := cr.mapper(nil).mapContent(ctx, &content); !errors.Is(err, context.Canceled) {
		t.Errorf("stopped, mapContent() = %v, want %v", err, context.Canceled)
	}
}

// TestRestoreFlowIntoOtherInstanceMapsLex checks a flow restored into another instance names that instance's bot
func TestRestoreFlowIntoOtherInstanceMapsLex(t *testing.T) {
	captureLog(t)
	const now = "arn:aws:lex:eu-west-1:111111111111:bot-alias/NEWBOT/NEWALIAS"
	target := targetFrom(t)
	target.lexAliases = []string{now}
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, ConnectSvc: target,
		Source: filepath.Join(goldenBackup, "flows", "x.json"),
		LexSvc: &fakeLexNames{names: map[string]lexAliasName{"NEWBOT/NEWALIAS": {"ExampleV2Bot", "live"}}}}
	content := testInstanceArn + " " + testLexV2AliasArn
	got, err := cr.mapper(aws.String(testInstanceArn)).mapContent(context.Background(), &content)
	if want := targetInstanceArn + " " + now; err != nil || *got != want {
		t.Errorf("mapContent() = %s, %v, want %s", aws.ToString(got), err, want)
	}
	if writes := target.writeNames(); slices.Contains(writes, "AssociateBot") {
		t.Errorf("mapping changed the instance: %q", writes)
	}
}

// lexMapper is a mapper from the golden backup into the target instance, which has the alias now of the backup's bot
func lexMapper(t *testing.T, now string) (*ConnectRestore, *mapper, *fakeLexNames) {
	t.Helper()
	target := targetFrom(t)
	target.lexAliases = []string{now}
	_, botID, aliasID, _ := parseLexV2AliasArn(now)
	lex := &fakeLexNames{names: map[string]lexAliasName{botID + "/" + aliasID: {"ExampleV2Bot", "live"}}}
	cr := &ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, ConnectSvc: target,
		Source: filepath.Join(goldenBackup, "flows", "x.json"), LexSvc: lex}
	return cr, cr.mapper(aws.String(testInstanceArn)), lex
}

const targetLexAliasArn = "arn:aws:lex:eu-west-1:111111111111:bot-alias/NEWBOT/NEWALIAS"

// TestMatchVersionWithOldBot checks a flow version restored before its bot was made again is still taken for the backup's,
// with a warning, but one that names the new bot is preferred
func TestMatchVersionWithOldBot(t *testing.T) {
	flow := func(alias string) *string { return aws.String(`{"Bot":"` + alias + `"}`) }
	for name, tt := range map[string]struct {
		target map[int64]*string
		want   int64
		warns  bool
	}{
		"only the old":    {map[int64]*string{4: flow(testLexV2AliasArn), 5: aws.String(`{"Bot":"none"}`)}, 4, true},
		"both":            {map[int64]*string{4: flow(targetLexAliasArn), 5: flow(testLexV2AliasArn)}, 4, false},
		"neither of them": {map[int64]*string{5: aws.String(`{"Bot":"none"}`)}, 0, false},
	} {
		t.Run(name, func(t *testing.T) {
			logs := captureLog(t)
			_, m, _ := lexMapper(t, targetLexAliasArn)
			v := &flowVersions{element: Flows, id: testFlowID, name: "example-flow", numbers: map[int64]int64{},
				targetContent: map[int64]versionContent{}, matching: map[int64]bool{},
				versions: []versionContent{{number: 2, content: flow(testLexV2AliasArn)}}}
			v.listed.versions = true
			for n, content := range tt.target {
				v.targetVersions = append(v.targetVersions, n)
				v.targetContent[n] = versionContent{number: n, content: content}
			}
			got, ok, c, err := m.matchVersion(context.Background(), v, targetID(testFlowID), 2)
			if err != nil || got != tt.want || ok != (tt.want != 0) {
				t.Errorf("matchVersion() = %d, %t, %v, want %d", got, ok, err, tt.want)
			}
			if !ok && aws.ToString(c.content) != *flow(targetLexAliasArn) {
				t.Errorf("the version to make is %s, want it to name the new bot", aws.ToString(c.content))
			}
			if warned := strings.Contains(logs.String(), "alias that's been replaced"); warned != tt.warns {
				t.Errorf("warned of the old bot: %t, want %t: %s", warned, tt.warns, logs)
			}
		})
	}
}

// TestMapLexAliasesDryRun checks a dry run prints what an alias becomes
func TestMapLexAliasesDryRun(t *testing.T) {
	cr, _, _ := lexMapper(t, targetLexAliasArn)
	var out bytes.Buffer
	cr.m, cr.DryRun, cr.Out = nil, true, &out
	content := testLexV2AliasArn
	if _, err := cr.mapper(aws.String(testInstanceArn)).mapContent(context.Background(), &content); err != nil {
		t.Fatal(err)
	}
	if want := "backup " + testLexV2AliasArn + " → " + targetLexAliasArn; !strings.Contains(out.String(), want) {
		t.Errorf("the dry run doesn't say %q: %s", want, &out)
	}
}

// TestMapLexAliasesRegion checks Lex is asked in the Region the instance's alias is in
func TestMapLexAliasesRegion(t *testing.T) {
	captureLog(t)
	_, m, lex := lexMapper(t, "arn:aws:lex:eu-west-2:111111111111:bot-alias/NEWBOT/NEWALIAS")
	content := testLexV2AliasArn
	if _, err := m.mapContent(context.Background(), &content); err != nil {
		t.Fatal(err)
	}
	if want := []string{"eu-west-2", "eu-west-2"}; !slices.Equal(lex.regions, want) {
		t.Errorf("Lex was asked in %q, want %q", lex.regions, want)
	}
}

// deniedBots is an instance whose bots the role may not list
type deniedBots struct {
	*fakeTarget
	lists int
}

func (f *deniedBots) ListBots(context.Context, *connect.ListBotsInput, ...func(*connect.Options)) (*connect.ListBotsOutput, error) {
	f.lists++
	return nil, errLexDenied
}

// TestMapLexAliasesDenied checks a role that may not list the bots restores what names them as before, with a warning for
// each, having asked once
func TestMapLexAliasesDenied(t *testing.T) {
	logs := captureLog(t)
	cr, _, _ := lexMapper(t, targetLexAliasArn)
	denied := &deniedBots{fakeTarget: targetFrom(t)}
	cr.m, cr.svc, cr.ConnectSvc = nil, nil, denied
	content := testLexV2AliasArn + " " + lexV2ArnPrefix + "OTHER/OTHER"
	got, err := cr.mapper(aws.String(testInstanceArn)).mapContent(context.Background(), &content)
	if err != nil || *got != content {
		t.Errorf("mapContent() = %s, %v, want it as it was", aws.ToString(got), err)
	}
	if n := strings.Count(logs.String(), "is left as it is"); n != 2 || denied.lists != 1 {
		t.Errorf("%d warnings and %d lists, want 2 and 1: %s", n, denied.lists, logs)
	}
}

// TestTableValuesLexAlias checks a data table's values that name a bot that can't be matched are counted, not shown
func TestTableValuesLexAlias(t *testing.T) {
	logs := captureLog(t)
	_, m, _ := lexMapper(t, targetLexAliasArn)
	unknown := lexV2ArnPrefix + "OTHER/OTHER"
	value := func(attribute, v string) types.DataTableValueSummary {
		return types.DataTableValueSummary{AttributeName: aws.String(attribute), Value: aws.String(v), RecordId: aws.String("one")}
	}
	// A flow met it first, with its own warning
	flow := unknown
	if _, err := m.mapContent(context.Background(), &flow); err != nil {
		t.Fatal(err)
	}
	logs.Reset()
	got, err := m.tableValues(context.Background(), dataTableBackup{DataTable: types.DataTable{Name: aws.String("example-table")},
		Attributes: []types.DataTableAttribute{}, Values: []types.DataTableValueSummary{value("a", testLexV2AliasArn), value("b", unknown)}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].value != targetLexAliasArn || got[1].value != unknown {
		t.Errorf("the values are %+v", got)
	}
	if !strings.Contains(logs.String(), "its values name 1 Lex V2 bot aliases") || strings.Contains(logs.String(), "OTHER") {
		t.Errorf("the log should count the one left, without its ARN: %s", logs)
	}
}
