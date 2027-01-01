package connect_backup

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
	"github.com/aws/aws-sdk-go-v2/service/lexmodelsv2"
	lextypes "github.com/aws/aws-sdk-go-v2/service/lexmodelsv2/types"
)

// Lex V2 bots' own definitions, with ConnectBackup.LexDefinitions. Lex exports one version of a bot (its locales, intents,
// slots and slot types) as a zip, which is kept as it comes. The bot's IAM role and its aliases aren't in the zip, so they go
// in a JSON file beside it, with the bot's other settings. An export is a resource Lex makes, and keeps for seven days, so each is deleted once
// it's downloaded.

// How long an export may take, and how long to wait before each look at it. Tests shorten both.
var (
	lexExportTimeout = 5 * time.Minute
	lexExportPoll    = 2 * time.Second
)

// lexCallTimeout is how long the calls that make and delete an export may take, whether or not the backup is stopped.
// lexCleanUpTime is kept for them before the backup's deadline, if it has one: a Lambda is ended at its own, and an export
// it was waiting for would be left in Lex. It's both calls' longest, and ten seconds for the backup to report and end.
const (
	lexCallTimeout = 25 * time.Second
	lexCleanUpTime = 2*lexCallTimeout + 10*time.Second
)

// maxLexExport caps one export's size in bytes, as maxPromptAudio does a prompt's: it's held in memory, a Lambda's included
const maxLexExport = 50 << 20

// zipExtn is an export's extension
const zipExtn = ".zip"

// lexV2BotDefinition is a bot's file in lex-v2-bot-definitions/: its role and aliases, which Lex's export leaves
// out of its zip, and its other settings. Restore doesn't read it. Tags aren't in it.
type lexV2BotDefinition struct {
	BotId                   *string
	BotName                 *string
	Region                  *string
	Description             *string
	RoleArn                 *string
	BotType                 lextypes.BotType
	BotMembers              []lextypes.BotMember
	DataPrivacy             *lextypes.DataPrivacy
	ErrorLogSettings        *lextypes.ErrorLogSettings
	IdleSessionTTLInSeconds *int32
	// Aliases are the bot's aliases the instance uses, not every one it has
	Aliases []lexV2AliasDefinition
}

// lexV2AliasDefinition is one alias: its settings are its own, not its version's
type lexV2AliasDefinition struct {
	AliasArn                  *string
	BotAliasId                *string
	BotAliasName              *string
	BotVersion                *string
	Description               *string
	BotAliasLocaleSettings    map[string]lextypes.BotAliasLocaleSettings // each locale's Lambda function
	ConversationLogSettings   *lextypes.ConversationLogSettings
	SentimentAnalysisSettings *lextypes.SentimentAnalysisSettings
}

// fileStem is what the bot's files are named for. A name is one bot's in its account and Region; the ID tells a bot made
// again under an old name apart, and the Region a bot replicated to another, which keeps its ID.
func (d lexV2BotDefinition) fileStem() string {
	return aws.ToString(d.BotName) + "-" + aws.ToString(d.BotId) + "-" + aws.ToString(d.Region)
}

// archiveWriter is a Writer that can keep a bot's export. FileWriter and S3Writer are; StdoutWriter and NDJSONWriter
// aren't, so a backup to stdout writes the bots' settings only and exports nothing.
type archiveWriter interface {
	// writeArchive writes a file that isn't JSON, by its type's folder and its name
	writeArchive(kind ConnectElement, file, contentType string, data []byte) error
}

// lexV2BotAliases is one bot, and those of its aliases that the instance uses
type lexV2BotAliases struct {
	region, botID string
	aliasArns     []string
}

// groupLexV2Bots gathers the instance's aliases by bot, in the order Connect lists them. An ARN that isn't an alias's is
// left out: nameLexV2Bots, which sees the same list first, has warned of it.
func groupLexV2Bots(bots []types.LexV2Bot) []*lexV2BotAliases {
	var groups []*lexV2BotAliases
	byKey := map[string]*lexV2BotAliases{}
	for _, b := range bots {
		region, botID, _, ok := parseLexV2AliasArn(aws.ToString(b.AliasArn))
		if !ok {
			continue
		}
		g := byKey[region+"/"+botID]
		if g == nil {
			g = &lexV2BotAliases{region: region, botID: botID}
			byKey[region+"/"+botID] = g
			groups = append(groups, g)
		}
		g.aliasArns = append(g.aliasArns, aws.ToString(b.AliasArn))
	}
	return groups
}

// backupAllLexV2Definitions backs up the definitions of the bots of the instances with these IDs, once every instance is
// otherwise backed up: Lex can take minutes to export one, so a backup that runs out of time (a Lambda's) has everything
// else by then. Their manifests don't list them, as restore doesn't read them. A backup that's stopped first is an error.
func (cb ConnectBackup) backupAllLexV2Definitions(ctx context.Context, ids []*string) error {
	var errs []error
	for _, id := range ids {
		if cb.streamFailure() != nil {
			break // which Backup returns
		}
		if ctx.Err() != nil {
			errs = append(errs, wrapf(ctx.Err(), "back up Lex V2 bots' definitions"))
			break
		}
		cb.ConnectInstance.Id = id
		reporterOr(cb.Reporter).instance("Exporting the Lex V2 bots of instance " + aws.ToString(id))
		err := cb.prepare(aws.ToString(id))
		if err == nil {
			err = cb.backupLexV2Definitions(ctx)
		}
		errs = append(errs, wrapf(err, "instance %s", aws.ToString(id)))
	}
	return errors.Join(errs...)
}

// backupLexV2Definitions writes each of the instance's Lex V2 bots to lex-v2-bot-definitions/: its settings, and an export
// of each version its aliases point to. One that fails is counted as failed, and the rest go on.
func (cb ConnectBackup) backupLexV2Definitions(ctx context.Context) error {
	cb.start(LexV2Definitions, "Lex V2 Bot Definitions")
	if cb.Lex == nil {
		return cb.done(LexV2Definitions, errors.New("back up Lex V2 bots' definitions: no Lex client (ConnectBackup.Lex)"))
	}
	bots, err := cb.listLexV2Bots(ctx)
	if err != nil {
		return cb.done(LexV2Definitions, wrapf(err, "list lex v2 bots to back up their definitions"))
	}
	aw, keepsArchives := cb.TheWriter.(archiveWriter)
	if !keepsArchives {
		cb.warnf("Lex V2 bots aren't exported to stdout: only their settings are written")
	}
	var errs []error
	for _, g := range groupLexV2Bots(bots) {
		if cb.streamFailure() != nil {
			break // which Backup returns
		}
		if ctx.Err() != nil {
			errs = append(errs, wrapf(ctx.Err(), "back up the rest of the Lex V2 bots' definitions"))
			break
		}
		errs = append(errs, cb.backupLexV2Definition(ctx, g, aw))
	}
	return errors.Join(errs...)
}

// backupLexV2Definition writes one bot's settings, then, when aw isn't nil, an export of each version its aliases point
// to. A bot deleted from Lex is skipped. Without one of its aliases, the bot's file is written only where there's none yet
// (writeItem), as the last one may have the alias: it's then counted as failed if the alias couldn't be read, or skipped if
// it was deleted from Lex. The other aliases' versions are still exported.
func (cb ConnectBackup) backupLexV2Definition(ctx context.Context, g *lexV2BotAliases, aw archiveWriter) error {
	what := "Lex V2 bot " + g.botID + " in " + g.region
	inRegion := func(o *lexmodelsv2.Options) { o.Region = g.region }
	bot, err := cb.Lex.DescribeBot(ctx, &lexmodelsv2.DescribeBotInput{BotId: aws.String(g.botID)}, inRegion)
	if err != nil {
		return cb.describeFailed(LexV2Definitions, err, "describe %s", what)
	}
	d := lexV2BotDefinition{BotId: aws.String(g.botID), BotName: bot.BotName, Region: aws.String(g.region),
		Description: bot.Description, RoleArn: bot.RoleArn, BotType: bot.BotType, BotMembers: bot.BotMembers,
		DataPrivacy: bot.DataPrivacy, ErrorLogSettings: bot.ErrorLogSettings,
		IdleSessionTTLInSeconds: bot.IdleSessionTTLInSeconds, Aliases: []lexV2AliasDefinition{}}

	var aliasErrs []error
	aliasGone := false
	var versions []string
	seen := map[string]bool{}
	for _, aliasArn := range g.aliasArns {
		_, _, aliasID, _ := parseLexV2AliasArn(aliasArn)
		a, err := cb.Lex.DescribeBotAlias(ctx, &lexmodelsv2.DescribeBotAliasInput{
			BotId: aws.String(g.botID), BotAliasId: aws.String(aliasID),
		}, inRegion)
		if notFound(err) {
			cb.warnf("Lex has no alias %s of %s: its settings aren't backed up", aliasID, what)
			aliasGone = true
			continue
		}
		if err != nil {
			aliasErrs = append(aliasErrs, fmt.Errorf("describe alias %s of %s: %w", aliasID, what, err))
			continue
		}
		d.Aliases = append(d.Aliases, lexV2AliasDefinition{AliasArn: aws.String(aliasArn), BotAliasId: aws.String(aliasID),
			BotAliasName: a.BotAliasName, BotVersion: a.BotVersion, Description: a.Description,
			BotAliasLocaleSettings: a.BotAliasLocaleSettings, ConversationLogSettings: a.ConversationLogSettings,
			SentimentAnalysisSettings: a.SentimentAnalysisSettings})
		if v := aws.ToString(a.BotVersion); v != "" && !seen[v] {
			seen[v] = true
			versions = append(versions, v)
		}
	}
	aliasErr := errors.Join(aliasErrs...)
	writeErr := withoutPath(cb.writeItem(d, aliasErr == nil && !aliasGone))
	var errs []error
	if aliasErr == nil && errors.Is(writeErr, errKept) {
		cb.skipf(LexV2Definitions, "%s's settings: one of its aliases is gone from Lex, so the file already there is kept", what)
	} else {
		errs = append(errs, cb.done(LexV2Definitions, errors.Join(aliasErr, wrapf(writeErr, "write %s's settings", what))))
	}
	if aw == nil {
		return errors.Join(errs...)
	}
	for _, v := range versions {
		archive, err := cb.exportLexV2Bot(ctx, g, v)
		if err == nil {
			err = aw.writeArchive(LexV2Definitions, safeName(d.fileStem()+"-"+v, zipExtn), "application/zip", archive)
			err = withoutPath(err)
		}
		errs = append(errs, cb.item(LexV2Definitions, wrapf(err, "export version %s of %s", v, what), "version %s of %s", v, what))
	}
	return errors.Join(errs...)
}

// exportLexV2Bot has Lex export one version of a bot, and returns the zip. The export is deleted from Lex whatever happens
// after it's made, a backup that's being stopped included; one that can't be is left there, with a warning.
func (cb ConnectBackup) exportLexV2Bot(ctx context.Context, g *lexV2BotAliases, version string) ([]byte, error) {
	inRegion := func(o *lexmodelsv2.Options) { o.Region = g.region }
	if deadline, ok := ctx.Deadline(); ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, deadline.Add(-lexCleanUpTime))
		defer cancel()
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("the backup is stopped, or has too little time left: %w", err)
	}
	// A backup that's stopped still waits for this answer: without the export's ID it couldn't be deleted. One Lex makes but
	// doesn't answer for in time is left there, for the seven days it keeps it.
	createCtx, cancelCreate := context.WithTimeout(context.WithoutCancel(ctx), lexCallTimeout)
	defer cancelCreate()
	made, err := cb.Lex.CreateExport(createCtx, &lexmodelsv2.CreateExportInput{
		FileFormat: lextypes.ImportExportFileFormatLexJson,
		ResourceSpecification: &lextypes.ExportResourceSpecification{BotExportSpecification: &lextypes.BotExportSpecification{
			BotId: aws.String(g.botID), BotVersion: aws.String(version),
		}},
	}, inRegion)
	if err != nil {
		return nil, err
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), lexCallTimeout)
		defer cancel()
		_, err := cb.Lex.DeleteExport(ctx, &lexmodelsv2.DeleteExportInput{ExportId: made.ExportId}, inRegion)
		if err != nil && !notFound(err) {
			cb.warnf("Could not delete export %s of Lex V2 bot %s in %s, which Lex keeps for seven days: %v",
				aws.ToString(made.ExportId), g.botID, g.region, err)
		}
	}()

	ctx, cancel := context.WithTimeout(ctx, lexExportTimeout)
	defer cancel()
	for {
		e, err := cb.Lex.DescribeExport(ctx, &lexmodelsv2.DescribeExportInput{ExportId: made.ExportId}, inRegion)
		if err != nil {
			return nil, err
		}
		switch e.ExportStatus {
		case lextypes.ExportStatusCompleted:
			d, err := download(ctx, aws.ToString(e.DownloadUrl), maxLexExport, "a bot's export")
			return d.data, wrapf(err, "download it")
		case lextypes.ExportStatusInProgress:
		default:
			return nil, fmt.Errorf("the export is %s: %s", e.ExportStatus, strings.Join(e.FailureReasons, "; "))
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("the export didn't finish: %w", ctx.Err())
		case <-time.After(lexExportPoll):
		}
	}
}
