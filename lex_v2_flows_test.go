package connect_backup

import (
	"cmp"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
	"github.com/aws/aws-sdk-go-v2/service/lexmodelsv2"
)

// fakeLexNames is a Lex with these aliases' names, by "<bot ID>/<alias ID>", and no others
type fakeLexNames struct {
	LexRestoreAPI
	names map[string]lexAliasName
	err   error
	calls int
}

func (f *fakeLexNames) DescribeBotAlias(_ context.Context, in *lexmodelsv2.DescribeBotAliasInput, _ ...func(*lexmodelsv2.Options)) (*lexmodelsv2.DescribeBotAliasOutput, error) {
	f.calls++
	name, ok := f.names[*in.BotId+"/"+*in.BotAliasId]
	if !ok {
		return nil, cmp.Or[error](f.err, errLexNotFound)
	}
	return &lexmodelsv2.DescribeBotAliasOutput{BotAliasName: aws.String(name.alias)}, f.err
}

func (f *fakeLexNames) DescribeBot(_ context.Context, in *lexmodelsv2.DescribeBotInput, _ ...func(*lexmodelsv2.Options)) (*lexmodelsv2.DescribeBotOutput, error) {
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
