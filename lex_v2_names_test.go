package connect_backup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
	lextypes "github.com/aws/aws-sdk-go-v2/service/lexmodelsv2/types"
)

const lexV2ArnPrefix = "arn:aws:lex:us-east-1:000000000000:bot-alias/"

// backupLexV2 backs the instance's bots up to out, and returns common/lex-v2-bots.json, the counts and the error
func backupLexV2(t *testing.T, out string, lex LexAPI, aliasArns ...string) (string, *tally, error) {
	t.Helper()
	bots := []types.LexV2Bot{}
	for _, a := range aliasArns {
		bots = append(bots, types.LexV2Bot{AliasArn: aws.String(a)})
	}
	fw := &FileWriter{BasePath: out}
	if err := fw.init(testInstanceID); err != nil {
		t.Fatal(err)
	}
	cb := ConnectBackup{Svc: &fakeConnect{commonFake: &fakeCommon{lexV2Bots: bots}}, Lex: lex, TheWriter: fw,
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)}, tally: newTally()}
	backupErr := cb.backupLex(context.Background())
	got, err := os.ReadFile(filepath.Join(out, testInstanceID, common, "lex-v2-bots.json"))
	if err != nil {
		t.Fatal(err)
	}
	return string(normalise(got)), cb.tally, backupErr
}

// TestBackupLexV2Names checks each bot alias is written with the names and version Lex gives, and a bot with two aliases
// is asked for once
func TestBackupLexV2Names(t *testing.T) {
	lex := &fakeLex{}
	got, _, err := backupLexV2(t, t.TempDir(), lex, lexV2ArnPrefix+"BOTA/ONE", lexV2ArnPrefix+"BOTA/TWO")
	if err != nil {
		t.Fatal(err)
	}
	names := `,"AliasName":"live","BotName":"ExampleV2Bot","BotVersion":"3"}`
	if want := `[{"AliasArn":"` + lexV2ArnPrefix + `BOTA/ONE"` + names + `,{"AliasArn":"` + lexV2ArnPrefix + `BOTA/TWO"` +
		names + `]`; got != want {
		t.Errorf("lex-v2-bots.json:\ngot:  %s\nwant: %s", got, want)
	}
	if want := []string{"DescribeBotAlias BOTA/ONE", "DescribeBot BOTA", "DescribeBotAlias BOTA/TWO"}; !slices.Equal(lex.calls, want) {
		t.Errorf("calls %q, want %q", lex.calls, want)
	}
}

// TestBackupLexV2Regions checks a bot is looked up in the Region its ARN names, and two Regions' bots of one ID apart
func TestBackupLexV2Regions(t *testing.T) {
	lex := &fakeLex{}
	if _, _, err := backupLexV2(t, t.TempDir(), lex, lexV2ArnPrefix+"BOTA/ONE",
		"arn:aws:lex:eu-west-2:000000000000:bot-alias/BOTA/ONE"); err != nil {
		t.Fatal(err)
	}
	if want := []string{"us-east-1", "us-east-1", "eu-west-2", "eu-west-2"}; !slices.Equal(lex.regions, want) {
		t.Errorf("calls %q sent to %q, want %q", lex.calls, lex.regions, want)
	}
}

// TestBackupLexV2WithoutNames checks what isn't a failure: no Lex client, a bot and alias Lex no longer has, and an ARN
// that isn't a bot alias's. Each keeps its ARN, and another bot its names.
func TestBackupLexV2WithoutNames(t *testing.T) {
	gone := &lextypes.ResourceNotFoundException{}
	named := `{"AliasArn":"` + lexV2ArnPrefix + `BOTB/ONE","AliasName":"live","BotName":"ExampleV2Bot","BotVersion":"3"}`
	for _, tt := range []struct {
		name, arn string
		lex       LexAPI
		second    string
	}{
		{"no client", lexV2ArnPrefix + "BOTA/ONE", nil, `{"AliasArn":"` + lexV2ArnPrefix + `BOTB/ONE"}`},
		{"deleted", lexV2ArnPrefix + "BOTA/ONE",
			&fakeLex{errs: map[string]error{"DescribeBot BOTA": gone, "DescribeBotAlias BOTA": gone}}, named},
		{"another ARN", "arn:aws:lex:us-east-1:000000000000:bot:Example", &fakeLex{}, named},
		{"no Region", "arn:aws:lex::000000000000:bot-alias/BOTA/ONE", &fakeLex{}, named},
		{"not an ARN", "example", &fakeLex{}, named},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, counts, err := backupLexV2(t, t.TempDir(), tt.lex, tt.arn, lexV2ArnPrefix+"BOTB/ONE")
			if err != nil || counts.written[LexV2Bots] != 1 {
				t.Errorf("backupLex() = %v, %d written, want no error and 1", err, counts.written[LexV2Bots])
			}
			if want := `[{"AliasArn":"` + tt.arn + `"},` + tt.second + `]`; got != want {
				t.Errorf("lex-v2-bots.json:\ngot:  %s\nwant: %s", got, want)
			}
		})
	}
}

// TestBackupLexV2NamesFail checks a call Lex fails is reported, that a first backup still holds the ARN and the name the
// other call gave, and that a later one keeps the last backup's file
func TestBackupLexV2NamesFail(t *testing.T) {
	for method, want := range map[string]string{
		"DescribeBot":      `,"AliasName":"live","BotVersion":"3"}]`,
		"DescribeBotAlias": `,"BotName":"ExampleV2Bot"}]`,
	} {
		t.Run(method, func(t *testing.T) {
			lex := &fakeLex{errs: map[string]error{method: errLexDenied}}
			got, counts, err := backupLexV2(t, t.TempDir(), lex, testLexV2AliasArn)
			if !errors.Is(err, errLexDenied) || errors.Is(err, errKept) || counts.failed[LexV2Bots] != 1 {
				t.Errorf("a first backup gave %v, %d failed, want %v alone and 1", err, counts.failed[LexV2Bots], errLexDenied)
			}
			if want := `[{"AliasArn":"` + testLexV2AliasArn + `"` + want; got != want {
				t.Errorf("lex-v2-bots.json:\ngot:  %s\nwant: %s", got, want)
			}

			out := t.TempDir()
			before, _, err := backupLexV2(t, out, &fakeLex{}, testLexV2AliasArn)
			if err != nil {
				t.Fatal(err)
			}
			after, _, err := backupLexV2(t, out, lex, testLexV2AliasArn)
			if !errors.Is(err, errLexDenied) || !errors.Is(err, errKept) {
				t.Errorf("a later backup gave %v, want %v and %v", err, errLexDenied, errKept)
			}
			if after != before {
				t.Errorf("the last backup's file was replaced by an incomplete one: %s", after)
			}
		})
	}
}
