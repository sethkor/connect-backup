//go:build awsintegration

package connect_backup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
	"github.com/aws/aws-sdk-go-v2/service/lexmodelsv2"
	lextypes "github.com/aws/aws-sdk-go-v2/service/lexmodelsv2/types"
)

const (
	// lexMadePrefix starts the name of each bot the test makes, which the run's ID ends. The role may make and delete bots, so
	// the test deletes only those.
	lexMadePrefix  = "cbit-lex-"
	lexFirstLocale = "en_AU" // the test bot's one language
	lexOtherLocale = "en_US"
	lexOtherAlias  = "cbit-second"
	lexOtherIntent = "Goodbye"
)

// lexInstance is the source instance with its Lex V2 bots held here: Connect's own list to start with, and then those a
// restore associates. Only an association is faked. Connect makes it by writing the alias's resource policy as the
// caller, and a role allowed that could let any account use the bot, so the tests' role isn't.
type lexInstance struct {
	ConnectAPI
	bots []types.LexV2Bot
}

func (i *lexInstance) ListBots(_ context.Context, in *connect.ListBotsInput, _ ...func(*connect.Options)) (*connect.ListBotsOutput, error) {
	if in.LexVersion != types.LexVersionV2 {
		return nil, errors.New("only Lex V2 bots are listed here")
	}
	out := &connect.ListBotsOutput{}
	for _, b := range i.bots {
		out.LexBots = append(out.LexBots, types.LexBotConfig{LexV2Bot: &b})
	}
	return out, nil
}

func (i *lexInstance) AssociateBot(_ context.Context, in *connect.AssociateBotInput, _ ...func(*connect.Options)) (*connect.AssociateBotOutput, error) {
	if in.LexV2Bot == nil {
		return nil, errors.New("only a Lex V2 bot is associated here")
	}
	i.bots = append(i.bots, *in.LexV2Bot)
	return &connect.AssociateBotOutput{}, nil
}

// lexTest is the test's clients, and the instance's Lex V2 bots
type lexTest struct {
	*awsEnv
	lex      *lexmodelsv2.Client
	instance *lexInstance
	testBot  string // the ID of the instance's own bot, which is never changed
}

// failed ends the test for err, without what in its message could name something in the account: the logs are public
func (e *lexTest) failed(t *testing.T, what string, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: %s: %s", what, errorCode(err), identifier.ReplaceAllString(err.Error(), "…"))
	}
}

// wait looks every five seconds, for up to five minutes, until done is true or fails
func (e *lexTest) wait(ctx context.Context, done func() (bool, error)) error {
	for range 60 {
		if ok, err := done(); ok || err != nil {
			return err
		}
		if err := sleepContext(ctx, 5*time.Second); err != nil {
			return err
		}
	}
	return errors.New("waited five minutes and Lex hasn't finished")
}

// deleteMade deletes every bot the test made, a stopped run's too, and waits until Lex has none
func (e *lexTest) deleteMade(ctx context.Context) error {
	if e.lex != nil {
		return nil // probe: keep every bot
	}
	return e.wait(ctx, func() (bool, error) {
		none := true
		pages := lexmodelsv2.NewListBotsPaginator(e.lex, &lexmodelsv2.ListBotsInput{Filters: []lextypes.BotFilter{{
			Name: lextypes.BotFilterNameBotName, Operator: lextypes.BotFilterOperatorContains, Values: []string{lexMadePrefix},
		}}})
		for pages.HasMorePages() {
			page, err := pages.NextPage(ctx)
			if err != nil {
				return false, err
			}
			for _, b := range page.BotSummaries {
				if !strings.HasPrefix(aws.ToString(b.BotName), lexMadePrefix) || aws.ToString(b.BotId) == e.testBot {
					continue
				}
				none = false
				if b.BotStatus == lextypes.BotStatusDeleting {
					continue
				}
				_, err := e.lex.DeleteBot(ctx, &lexmodelsv2.DeleteBotInput{BotId: b.BotId, SkipResourceInUseCheck: true})
				var busy *lextypes.ConflictException // it's still being made or built: the next look tries again
				var precondition *lextypes.PreconditionFailedException
				if err != nil && !notFound(err) && !errors.As(err, &busy) && !errors.As(err, &precondition) {
					return false, err
				}
			}
		}
		return none, nil
	})
}

// backup backs up the instance's Lex V2 bots, their definitions included, and returns the backup's folder
func (e *lexTest) backup(ctx context.Context, t *testing.T) (string, error) {
	t.Helper()
	base := t.TempDir()
	cb := ConnectBackup{Svc: e.instance, Lex: e.lex, TheWriter: &FileWriter{BasePath: base},
		ConnectInstance: types.Instance{Id: aws.String(e.source)}}
	if err := cb.prepare(e.source); err != nil {
		return "", err
	}
	root := filepath.Join(base, e.source)
	if err := errors.Join(os.MkdirAll(filepath.Join(root, common), 0o700), os.WriteFile(filepath.Join(root, common, "instance.json"),
		[]byte(`{"Id":"`+e.source+`"}`), 0o600)); err != nil {
		return "", err
	}
	bots, err := cb.listLexV2Bots(ctx)
	if err != nil {
		return "", err
	}
	named, err := cb.nameLexV2Bots(ctx, bots)
	if err != nil {
		return "", err
	}
	return root, errors.Join(cb.writeItem(named, true), cb.backupLexV2Definitions(ctx))
}

// definition is the one bot's file in the backup under root, and what it holds. It checks each version the aliases point
// to has its export beside it.
func (e *lexTest) definition(t *testing.T, root string) (string, lexV2BotDefinition) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(root, string(LexV2Definitions), "*"+jsonExtn))
	if err != nil || len(files) != 1 {
		t.Fatalf("the backup has %d bots' files, %v, want 1", len(files), err)
	}
	data, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	var d lexV2BotDefinition
	if err := decodeBackup(data, &d); err != nil {
		t.Fatal(err)
	}
	for _, a := range d.Aliases {
		export := filepath.Join(filepath.Dir(files[0]), safeName(d.fileStem()+"-"+aws.ToString(a.BotVersion), zipExtn))
		data, err := os.ReadFile(export)
		if err != nil {
			t.Fatalf("version %s has no export: %v", aws.ToString(a.BotVersion), err)
		}
		if _, err := readLexArchive(data); err != nil {
			t.Fatalf("version %s's export: %v", aws.ToString(a.BotVersion), err)
		}
	}
	return files[0], d
}

// restore restores the definition in file, and returns the aliases it associated. The instance has only those after it.
func (e *lexTest) restore(ctx context.Context, t *testing.T, file, newName string) []string {
	t.Helper()
	e.instance.bots = nil
	cr := ConnectRestore{ConnectInstanceId: aws.String(e.source), Config: e.cfg, Source: file, Element: LexV2Definitions,
		NewName: newName, ConnectSvc: e.instance, LexSvc: e.lex}
	e.failed(t, "restore the bot", cr.Restore(ctx))
	var aliases []string
	for _, b := range e.instance.bots {
		aliases = append(aliases, aws.ToString(b.AliasArn))
	}
	return aliases
}

// check checks aliases, by ARN, are those of want, by name, and a bot's called botName, each on a version with that language
// and no other, which has the intent named. It returns each alias's ARN by name.
func (e *lexTest) check(ctx context.Context, t *testing.T, botName string, aliases []string, want map[string][2]string) map[string]string {
	t.Helper()
	arns := map[string]string{}
	for _, aliasArn := range aliases {
		_, botID, aliasID, _ := parseLexV2AliasArn(aliasArn)
		bot, err := e.lex.DescribeBot(ctx, &lexmodelsv2.DescribeBotInput{BotId: aws.String(botID)})
		e.failed(t, "describe the restored bot", err)
		if aws.ToString(bot.BotName) != botName {
			t.Errorf("the restored bot is %q, want %q", aws.ToString(bot.BotName), botName)
		}
		alias, err := e.lex.DescribeBotAlias(ctx, &lexmodelsv2.DescribeBotAliasInput{BotId: aws.String(botID), BotAliasId: aws.String(aliasID)})
		e.failed(t, "describe a restored alias", err)
		name := aws.ToString(alias.BotAliasName)
		arns[name] = aliasArn
		holds, ok := want[name]
		if !ok {
			t.Errorf("the restore made an alias %q", name)
			continue
		}
		locales, err := e.lex.ListBotLocales(ctx, &lexmodelsv2.ListBotLocalesInput{BotId: aws.String(botID), BotVersion: alias.BotVersion})
		e.failed(t, "list a restored version's languages", err)
		if ids := localeIDs(locales); !slices.Equal(ids, []string{holds[0]}) {
			t.Errorf("alias %q is on a version with languages %q, want only %s", name, ids, holds[0])
			continue
		}
		intents, err := e.lex.ListIntents(ctx, &lexmodelsv2.ListIntentsInput{BotId: aws.String(botID), BotVersion: alias.BotVersion,
			LocaleId: aws.String(holds[0])})
		e.failed(t, "list a restored version's intents", err)
		if !slices.ContainsFunc(intents.IntentSummaries, func(i lextypes.IntentSummary) bool { return aws.ToString(i.IntentName) == holds[1] }) {
			t.Errorf("alias %q is on a version without the intent %q", name, holds[1])
		}
	}
	if len(arns) != len(want) {
		t.Errorf("the restore associated %d aliases, want %d", len(arns), len(want))
	}
	return arns
}

func localeIDs(out *lexmodelsv2.ListBotLocalesOutput) []string {
	var ids []string
	for _, l := range out.BotLocaleSummaries {
		ids = append(ids, aws.ToString(l.LocaleId))
	}
	return ids
}

// exports lists the IDs of the exports Lex holds of the instance's own bot
func (e *lexTest) exports(ctx context.Context) ([]string, error) {
	var ids []string
	pages := lexmodelsv2.NewListExportsPaginator(e.lex, &lexmodelsv2.ListExportsInput{BotId: aws.String(e.testBot)})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		for _, x := range page.ExportSummaries {
			ids = append(ids, aws.ToString(x.ExportId))
		}
	}
	return ids, nil
}

// checkKept checks the role may not replace the draft of the instance's own bot with an import that names it. An import gives
// the bot's name, not its ID, so only a try shows that a deny on its ARN covers it. It's given the
// export of the version the bot's alias uses, so one Lex takes costs least: the draft becomes that version, and isn't built.
func (e *lexTest) checkKept(ctx context.Context, t *testing.T, file string, d lexV2BotDefinition) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(filepath.Dir(file), safeName(d.fileStem()+"-"+aws.ToString(d.Aliases[0].BotVersion), zipExtn)))
	if err != nil {
		t.Fatal(err)
	}
	importID, err := (&lexBotRestore{cr: &ConnectRestore{}, lex: e.lex, region: e.cfg.Region}).send(ctx, data)
	e.failed(t, "upload the bot's export", err)
	_, err = e.lex.StartImport(ctx, &lexmodelsv2.StartImportInput{ImportId: importID, MergeStrategy: lextypes.MergeStrategyOverwrite,
		ResourceSpecification: &lextypes.ImportResourceSpecification{BotImportSpecification: &lextypes.BotImportSpecification{
			BotName: d.BotName, RoleArn: d.RoleArn, DataPrivacy: d.DataPrivacy, ErrorLogSettings: d.ErrorLogSettings,
			IdleSessionTTLInSeconds: d.IdleSessionTTLInSeconds,
		}}})
	if errorCode(err) == "AccessDeniedException" {
		return
	}
	e.failed(t, "an import over the instance's own bot, which should be denied", err)
	var status lextypes.ImportStatus
	e.failed(t, "wait for the import over the instance's own bot", e.wait(ctx, func() (bool, error) {
		i, err := e.lex.DescribeImport(ctx, &lexmodelsv2.DescribeImportInput{ImportId: importID})
		if err != nil {
			return false, notYet(err)
		}
		status = i.ImportStatus
		return status != lextypes.ImportStatusInProgress, nil
	}))
	t.Errorf("Lex took an import over the instance's own bot, which then was %s: the role must be denied it", status)
}

// addVersion gives bot botID a second version, whose only language isn't the first's, and an alias on it. It returns the
// alias's ARN, made from that of another of the bot's.
func (e *lexTest) addVersion(ctx context.Context, botID, aliasArn string) (string, error) {
	bot, draft := aws.String(botID), aws.String(lexDraft)
	r := &lexBotRestore{cr: &ConnectRestore{}, lex: e.lex, region: e.cfg.Region, botID: botID}
	if err := r.emptyDraft(ctx, []string{lexFirstLocale}); err != nil {
		return "", fmt.Errorf("empty its draft: %w", err)
	}
	if _, err := e.lex.CreateBotLocale(ctx, &lexmodelsv2.CreateBotLocaleInput{BotId: bot, BotVersion: draft,
		LocaleId: aws.String(lexOtherLocale), NluIntentConfidenceThreshold: aws.Float64(0.4)}); err != nil {
		return "", fmt.Errorf("add a language: %w", err)
	}
	if err := e.wait(ctx, func() (bool, error) {
		l, err := r.describeLocale(ctx, lexOtherLocale)
		if err != nil {
			return false, notYet(err)
		}
		if l.BotLocaleStatus == lextypes.BotLocaleStatusFailed {
			return false, lexFailed(l.FailureReasons)
		}
		return l.BotLocaleStatus == lextypes.BotLocaleStatusNotBuilt, nil
	}); err != nil {
		return "", fmt.Errorf("add a language: %w", err)
	}
	if _, err := e.lex.CreateIntent(ctx, &lexmodelsv2.CreateIntentInput{BotId: bot, BotVersion: draft,
		LocaleId: aws.String(lexOtherLocale), IntentName: aws.String(lexOtherIntent),
		SampleUtterances: []lextypes.SampleUtterance{{Utterance: aws.String("goodbye")}}}); err != nil {
		return "", fmt.Errorf("add an intent: %w", err)
	}
	if err := r.build(ctx, lexOtherLocale); err != nil {
		return "", fmt.Errorf("build it: %w", err)
	}
	v, err := e.lex.CreateBotVersion(ctx, &lexmodelsv2.CreateBotVersionInput{BotId: bot,
		BotVersionLocaleSpecification: map[string]lextypes.BotVersionLocaleDetails{lexOtherLocale: {SourceBotVersion: draft}}})
	if err != nil {
		return "", fmt.Errorf("publish it: %w", err)
	}
	if err := e.wait(ctx, func() (bool, error) {
		b, err := e.lex.DescribeBotVersion(ctx, &lexmodelsv2.DescribeBotVersionInput{BotId: bot, BotVersion: v.BotVersion})
		if err != nil {
			return false, notYet(err)
		}
		if b.BotStatus == lextypes.BotStatusFailed {
			return false, lexFailed(b.FailureReasons)
		}
		return b.BotStatus == lextypes.BotStatusAvailable, nil
	}); err != nil {
		return "", fmt.Errorf("publish it: %w", err)
	}
	a, err := e.lex.CreateBotAlias(ctx, &lexmodelsv2.CreateBotAliasInput{BotId: bot, BotAliasName: aws.String(lexOtherAlias),
		BotVersion: v.BotVersion})
	if err != nil {
		return "", fmt.Errorf("make its alias: %w", err)
	}
	if err := e.wait(ctx, func() (bool, error) {
		b, err := e.lex.DescribeBotAlias(ctx, &lexmodelsv2.DescribeBotAliasInput{BotId: bot, BotAliasId: a.BotAliasId})
		if err != nil {
			return false, notYet(err)
		}
		if b.BotAliasStatus == lextypes.BotAliasStatusFailed {
			return false, lexFailed(nil)
		}
		return b.BotAliasStatus == lextypes.BotAliasStatusAvailable, nil
	}); err != nil {
		return "", fmt.Errorf("make its alias: %w", err)
	}
	return aliasArn[:strings.LastIndex(aliasArn, "/")+1] + aws.ToString(a.BotAliasId), nil
}

// TestAWSLexBots backs up the definition of the source instance's Lex V2 bot and restores it as a bot of its own, gives
// that a second version in another language, backs it up, deletes it and restores it under its own name; then what named
// the deleted bot's alias is pointed at the new one's (https://github.com/sethkor/connect-backup/issues/289). Lex is real,
// and the instance but for its list of bots (lexInstance). The instance's bot is only read,
// and the role must be denied an import over it. It's skipped where the role is
// denied Lex.
func TestAWSLexBots(t *testing.T) {
	e := &lexTest{awsEnv: newAWSEnv(t)}
	e.lex = lexmodelsv2.NewFromConfig(e.cfg)
	e.instance = &lexInstance{ConnectAPI: e.connect}
	ctx := t.Context()

	bots, err := ConnectBackup{Svc: e.connect, ConnectInstance: types.Instance{Id: aws.String(e.source)}}.listLexV2Bots(ctx)
	e.failed(t, "list the source instance's bots", err)
	if len(bots) != 1 {
		t.Fatalf("the source instance has %d Lex V2 bots, want the test bot alone", len(bots))
	}
	e.instance.bots = bots
	_, e.testBot, _, _ = parseLexV2AliasArn(aws.ToString(bots[0].AliasArn))
	if _, err := e.lex.DescribeBot(ctx, &lexmodelsv2.DescribeBotInput{BotId: aws.String(e.testBot)}); errorCode(err) == "AccessDeniedException" {
		t.Skip("the test role is denied lex:DescribeBot: it hasn't been given Lex (CONTRIBUTING.md)")
	}
	e.failed(t, "delete a stopped run's bots", e.deleteMade(ctx))
	t.Cleanup(func() {
		if err := e.deleteMade(context.Background()); err != nil {
			t.Errorf("a test bot may be left in Lex, and the next run deletes it: %s", errorCode(err))
		}
	})

	// Lex keeps an export a stopped run left for seven days
	before, err := e.exports(ctx)
	e.failed(t, "list the bot's exports", err)
	root, err := e.backup(ctx, t)
	e.failed(t, "back up the instance's bot", err)
	file, d := e.definition(t, root)
	if len(d.Aliases) != 1 {
		t.Fatalf("the backup has %d of the bot's aliases, want the 1 the instance lists", len(d.Aliases))
	}
	firstAlias := aws.ToString(d.Aliases[0].BotAliasName)
	e.failed(t, "wait for the export to be deleted from Lex", e.wait(ctx, func() (bool, error) {
		now, err := e.exports(ctx)
		return err == nil && !slices.ContainsFunc(now, func(id string) bool { return !slices.Contains(before, id) }), err
	}))

	e.checkKept(ctx, t, file, d)

	name := lexMadePrefix + e.run
	first := [2]string{lexFirstLocale, "Hello"}
	made := e.restore(ctx, t, file, name)
	arns := e.check(ctx, t, name, made, map[string][2]string{firstAlias: first})
	if t.Failed() {
		return
	}

	_, botID, _, _ := parseLexV2AliasArn(arns[firstAlias])
	second, err := e.addVersion(ctx, botID, arns[firstAlias])
	e.failed(t, "give the bot a second version", err)
	e.instance.bots = append(e.instance.bots, types.LexV2Bot{AliasArn: aws.String(second)})
	root, err = e.backup(ctx, t)
	e.failed(t, "back up the bot with two versions", err)
	file, d = e.definition(t, root)
	if len(d.Aliases) != 2 || aws.ToString(d.Aliases[0].BotVersion) == aws.ToString(d.Aliases[1].BotVersion) {
		t.Fatalf("the backup has %d aliases, want 2 on versions of their own", len(d.Aliases))
	}
	e.failed(t, "delete the bot that was backed up", e.deleteMade(ctx))

	made = e.restore(ctx, t, file, name+"-b")
	now := e.check(ctx, t, name+"-b", made, map[string][2]string{firstAlias: first, lexOtherAlias: {lexOtherLocale, lexOtherIntent}})
	if t.Failed() {
		return
	}
	// The draft is where the second version's import would show anything of the first's that emptyDraft left: a version is
	// published with its own languages alone
	_, botID, _, _ = parseLexV2AliasArn(now[lexOtherAlias])
	draft, err := e.lex.ListBotLocales(ctx, &lexmodelsv2.ListBotLocalesInput{BotId: aws.String(botID), BotVersion: aws.String(lexDraft)})
	e.failed(t, "list the restored draft's languages", err)
	if ids := localeIDs(draft); !slices.Equal(ids, []string{lexOtherLocale}) {
		t.Errorf("the restored bot's draft has languages %q, want only the last version's, %s", ids, lexOtherLocale)
	}

	probe := func(what string, err error) {
		if err != nil {
			t.Logf("PROBE %s: %s", what, identifier.ReplaceAllString(err.Error(), "…"))
			return
		}
		t.Logf("PROBE %s: accepted", what)
	}
	_, _, aliasID, _ := parseLexV2AliasArn(now[lexOtherAlias])
	a, err := e.lex.DescribeBotAlias(ctx, &lexmodelsv2.DescribeBotAliasInput{BotId: aws.String(botID), BotAliasId: aws.String(aliasID)})
	e.failed(t, "describe the alias", err)
	_, err = e.lex.DeleteBotAlias(ctx, &lexmodelsv2.DeleteBotAliasInput{BotId: aws.String(botID), BotAliasId: aws.String(aliasID)})
	probe("DeleteBotAlias", err)
	time.Sleep(15 * time.Second)
	_, err = e.lex.DeleteBotVersion(ctx, &lexmodelsv2.DeleteBotVersionInput{BotId: aws.String(botID), BotVersion: a.BotVersion, SkipResourceInUseCheck: true})
	probe("DeleteBotVersion", err)
	_, err = e.lex.DeleteBotLocale(ctx, &lexmodelsv2.DeleteBotLocaleInput{BotId: aws.String(botID), BotVersion: aws.String(lexDraft), LocaleId: aws.String(lexOtherLocale)})
	probe("DeleteBotLocale", err)
}
