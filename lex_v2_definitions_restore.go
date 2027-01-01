package connect_backup

import (
	"archive/zip"
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/arn"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
	"github.com/aws/aws-sdk-go-v2/service/lexmodelsv2"
	lextypes "github.com/aws/aws-sdk-go-v2/service/lexmodelsv2/types"
)

// A Lex V2 bot's restore always makes a new bot, and never changes one that's there: other instances may use it. Lex's
// import makes only a bot's draft, so each version an alias pointed to is imported, built and published in turn, and the
// aliases are then made on the new versions. Everything the restore can check, it checks before it makes anything.

// lexDraft is the version of a bot that's edited, and lexTestAlias the ID of the alias every bot has on it, which can't
// be made, only changed
const (
	lexDraft     = "DRAFT"
	lexTestAlias = "TSTALIASID"
)

// lexRestoreWait is how long each thing Lex makes (an import, a build, a version, an alias) may take, and lexRestorePoll
// the wait between looks at it
const (
	lexRestoreWait = 20 * time.Minute
	lexRestorePoll = 5 * time.Second
)

// An export is sent to a link that's good for five minutes, so one try gets a little less. A failed one is tried again, with
// a new link: by a later version, starting again would cost every build before it.
const (
	lexUploadTimeout = 4 * time.Minute
	lexUploadTries   = 3
)

// maxLexArchive caps what one export's files may hold unzipped, so one that isn't Lex's can't fill the memory
const maxLexArchive = 1 << 30

// lexArchive is one version's export: the zip, the languages it holds, and the ARNs its files name
type lexArchive struct {
	data    []byte
	locales []string
	arns    []arn.ARN
}

// arnPattern is any ARN in a bot's files: a Bedrock model's, a Kendra index's and the like
var arnPattern = regexp.MustCompile(`arn:aws[a-z-]*:[a-z0-9-]+:[a-z0-9-]*:[0-9]*:[^\s"'\\<>,]+`)

// readLexArchive reads what a restore needs to know of an export. A bot's files are in <bot>/BotLocales/<locale>/
// (https://docs.aws.amazon.com/lexv2/latest/dg/import-export-format.html), found here under any folder above that too.
func readLexArchive(data []byte) (lexArchive, error) {
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return lexArchive{}, err
	}
	a := lexArchive{data: data}
	left := int64(maxLexArchive)
	for _, f := range z.File {
		parts := strings.Split(f.Name, "/")
		// Not the first part, which is the bot's name, whatever that is
		if i := slices.Index(parts[1:], "BotLocales") + 1; i > 0 && i+2 < len(parts) && !slices.Contains(a.locales, parts[i+1]) {
			a.locales = append(a.locales, parts[i+1])
		}
		if !strings.HasSuffix(f.Name, jsonExtn) {
			continue
		}
		r, err := f.Open()
		if err != nil {
			return lexArchive{}, err
		}
		content, err := io.ReadAll(io.LimitReader(r, left+1))
		_ = r.Close()
		if err != nil {
			return lexArchive{}, err
		}
		if left -= int64(len(content)); left < 0 {
			return lexArchive{}, fmt.Errorf("its files are over %d bytes, more than a bot's export holds", maxLexArchive)
		}
		for _, s := range arnPattern.FindAllString(string(content), -1) {
			if parsed, err := arn.Parse(s); err == nil && !slices.Contains(a.arns, parsed) {
				a.arns = append(a.arns, parsed)
			}
		}
	}
	if len(a.locales) == 0 {
		return lexArchive{}, errors.New("it holds no language of a bot")
	}
	slices.Sort(a.locales)
	return a, nil
}

// lexBotRestore is the restore of one bot
type lexBotRestore struct {
	cr  *ConnectRestore
	m   *mapper
	lex LexRestoreAPI
	d   lexV2BotDefinition
	// name, region and role are what the bot is made with. target is the instance, in whose account it's made, and source
	// the ARN of one of the backed-up bot's aliases.
	name, region, role string
	target             instanceARN
	source             arn.ARN
	// versions are the backed-up versions to make, oldest first and the draft last, and archives their exports
	versions []string
	archives map[string]lexArchive
	// botID is the new bot's, once Lex has made it, importing is set once it may have, and made maps each backed-up
	// version to the new one
	botID     string
	importing bool
	made      map[string]string
}

// leaveLexDefinitions says, when the backup has Lex V2 bots' definitions, that a whole-backup restore leaves them alone
func (cr *ConnectRestore) leaveLexDefinitions(ctx context.Context, m *mapper) error {
	files, err := m.files(ctx, joinSource(m.root, string(LexV2Definitions)))
	if err != nil {
		return fmt.Errorf("could not list the backup's %s: %w", LexV2Definitions, err)
	}
	if len(files) > 0 {
		m.say("Skipped %s: not restored by --all, as each restore makes a new bot (restore each bot's file with --type %s)",
			LexV2Definitions, LexV2Definitions)
	}
	return nil
}

// lexRestoreAPI returns the Lex client to restore with: LexSvc when set, otherwise one made from Config
func (cr *ConnectRestore) lexRestoreAPI() LexRestoreAPI {
	if cr.LexSvc != nil {
		return cr.LexSvc
	}
	return lexmodelsv2.NewFromConfig(cr.Config)
}

// restoreLexV2Definition makes a backed-up Lex V2 bot again, as a new bot, from its file in lex-v2-bot-definitions/ and
// the exports beside it, and associates its aliases with the instance. It's made under its own name, or NewName, and
// refused when the account has a bot of that name already.
func (cr *ConnectRestore) restoreLexV2Definition(ctx context.Context) error {
	r := &lexBotRestore{cr: cr, m: cr.mapper(nil), lex: cr.lexRestoreAPI(), made: map[string]string{}}
	if err := r.prepare(ctx); err != nil {
		return err
	}
	r.warnOfReferences()
	if cr.DryRun {
		r.printPlan()
		return nil
	}
	aliases, err := r.makeBot(ctx)
	if err != nil {
		switch {
		case r.botID != "":
			return fmt.Errorf("%w (bot %q, %s in %s, is left unfinished: delete it in Lex before restoring it again)", err,
				r.name, r.botID, r.region)
		case r.importing:
			// The name may be someone else's: a bot made since the check is one reason for a failure
			return fmt.Errorf("%w (Lex may have made bot %q in %s: look there before restoring it again)", err, r.name, r.region)
		}
		return err
	}
	return r.associate(ctx, aliases)
}

// prepare reads the backup and the target and checks them, changing nothing
func (r *lexBotRestore) prepare(ctx context.Context) error {
	cr := r.cr
	if err := cr.readJSON(ctx, cr.Source, &r.d); err != nil {
		return err
	}
	d := r.d
	if aws.ToString(d.BotName) == "" || aws.ToString(d.BotId) == "" || aws.ToString(d.Region) == "" {
		return fmt.Errorf("%s isn't a Lex V2 bot's file: give one from the backup's %s/", cr.Source, LexV2Definitions)
	}
	r.name = aws.ToString(d.BotName)
	if cr.NewName != "" {
		r.name = cr.NewName
	}
	if d.BotType == lextypes.BotTypeBotNetwork || len(d.BotMembers) > 0 {
		return fmt.Errorf("bot %q is a network of bots, which restore can't make: make it in Lex by hand", r.name)
	}
	if d.DataPrivacy == nil {
		return fmt.Errorf("%s doesn't say whether bot %q is directed at children, which Lex must be told", cr.Source, r.name)
	}
	if len(d.Aliases) == 0 {
		return fmt.Errorf("%s has no aliases, so the backup has no version of bot %q to restore", cr.Source, r.name)
	}
	for _, a := range d.Aliases {
		parsed, err := arn.Parse(aws.ToString(a.AliasArn))
		if err != nil || aws.ToString(a.BotAliasName) == "" || aws.ToString(a.BotAliasId) == "" || aws.ToString(a.BotVersion) == "" {
			return fmt.Errorf("%s has an alias without its ARN, ID, name or version", cr.Source)
		}
		r.source = parsed
		if v := *a.BotVersion; !slices.Contains(r.versions, v) {
			if _, err := strconv.Atoi(v); err != nil && v != lexDraft {
				return fmt.Errorf("%s has an alias of version %q, which isn't a number or %s", cr.Source, v, lexDraft)
			}
			r.versions = append(r.versions, v)
		}
	}
	// Oldest first, and the draft last, which then stays as the new bot's draft
	order := func(v string) int {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
		return math.MaxInt
	}
	slices.SortFunc(r.versions, func(a, b string) int { return cmp.Compare(order(a), order(b)) })
	if err := r.readArchives(ctx); err != nil {
		return err
	}
	if err := r.chooseTarget(ctx); err != nil {
		return err
	}
	return r.checkName(ctx)
}

// readArchives reads every version's export, from beside the bot's file
func (r *lexBotRestore) readArchives(ctx context.Context) error {
	folder := filepath.Dir(r.cr.Source)
	if bucket, key, ok := s3Object(r.cr.Source); ok {
		folder = "s3://" + bucket + "/" + path.Dir(key)
	}
	r.archives = map[string]lexArchive{}
	for _, v := range r.versions {
		source := joinSource(folder, safeName(r.d.fileStem()+"-"+v, zipExtn))
		data, err := r.cr.readSource(ctx, source)
		if err != nil {
			return fmt.Errorf("version %s of bot %q: its export is needed beside the bot's file: %w", v, r.name, err)
		}
		if r.archives[v], err = readLexArchive(data); err != nil {
			return fmt.Errorf("version %s of bot %q: %s isn't a bot's export: %w", v, r.name, source, err)
		}
	}
	return nil
}

// chooseTarget works out where the bot is made and with which role: in the instance's account, and in the Region it was
// in, or for another instance that instance's
func (r *lexBotRestore) chooseTarget(ctx context.Context) error {
	var err error
	if r.target, err = r.m.targetInstance(ctx); err != nil {
		return err
	}
	source, err := r.cr.sourceInstance(ctx)
	if err != nil {
		return err
	}
	r.region = aws.ToString(r.d.Region)
	if source != r.target.id && (source != "" || r.cr.IntoAnotherInstance) {
		r.region = r.target.region
	} else if source == "" && r.region != r.target.region {
		// It may be another instance's bot, whose alias this one couldn't use, or its own in another Region
		return fmt.Errorf("bot %q was in %s and the instance is in %s, and the backup doesn't say which instance it came from "+
			"(common/instance.json): restore it from its place in a whole backup, or to make it in %s add --into-another-instance",
			r.name, r.region, r.target.region, r.target.region)
	}
	if r.role = r.cr.LexRoleArn; r.role != "" {
		role, err := arn.Parse(r.role)
		if err != nil || role.Service != "iam" || !strings.HasPrefix(role.Resource, "role/") {
			return fmt.Errorf("%q isn't an IAM role's ARN", r.role)
		}
		if role.AccountID != r.target.account {
			return fmt.Errorf("role %s isn't in the instance's account, %s, where the bot is made", r.role, r.target.account)
		}
		return nil
	}
	if r.source.AccountID != r.target.account {
		return fmt.Errorf("bot %q comes from another account, whose role it can't use here: give one of this account's with "+
			"--lex-role (the backed-up bot had %s)", r.name, aws.ToString(r.d.RoleArn))
	}
	if r.role = aws.ToString(r.d.RoleArn); r.role == "" {
		return fmt.Errorf("%s doesn't say which IAM role bot %q had: give one with --lex-role", r.cr.Source, r.name)
	}
	return nil
}

// checkName refuses a name a bot has already: Lex would refuse it too, but only once it has the export
func (r *lexBotRestore) checkName(ctx context.Context) error {
	pages := lexmodelsv2.NewListBotsPaginator(r.lex, &lexmodelsv2.ListBotsInput{Filters: []lextypes.BotFilter{{
		Name: lextypes.BotFilterNameBotName, Operator: lextypes.BotFilterOperatorEquals, Values: []string{r.name},
	}}})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx, r.inRegion)
		if err != nil {
			return fmt.Errorf("could not check whether Lex has a bot %q in %s: %w", r.name, r.region, err)
		}
		for _, b := range page.BotSummaries {
			if aws.ToString(b.BotName) == r.name {
				return fmt.Errorf("there's a bot %q in %s already (%s), and restore doesn't change a bot that's there, which "+
					"other instances may use: give the new one another name with --create", r.name, r.region, aws.ToString(b.BotId))
			}
		}
	}
	return nil
}

func (r *lexBotRestore) inRegion(o *lexmodelsv2.Options) { o.Region = r.region }

// moved reports whether the bot is made in another account or Region than it came from
func (r *lexBotRestore) moved() bool {
	return r.source.AccountID != r.target.account || aws.ToString(r.d.Region) != r.region
}

// warnOfReferences warns of what the bot names in the account or Region it came from, when it's made in another: it's
// inside the export, so it's restored as it is
func (r *lexBotRestore) warnOfReferences() {
	if !r.moved() {
		return
	}
	warned := map[string]bool{}
	for _, v := range r.versions {
		for _, a := range r.archives[v].arns {
			left := a.AccountID == r.source.AccountID && a.AccountID != r.target.account ||
				a.Region == aws.ToString(r.d.Region) && a.Region != r.region
			if s := a.String(); left && !warned[s] {
				warned[s] = true
				r.m.warn("bot %q names %s, which is restored as it is: change it in Lex to this account's and Region's own",
					r.name, s)
			}
		}
	}
}

// printPlan prints what a restore would do
func (r *lexBotRestore) printPlan() {
	r.m.logf("Lex V2 bot %q: backup %s in %s → would be made in %s with role %s", r.name, aws.ToString(r.d.BotId),
		aws.ToString(r.d.Region), r.region, r.role)
	for _, v := range r.versions {
		then := "and publish it as a new version"
		if v == lexDraft {
			then = "and leave it as the draft (a draft that can't be built fails the restore)"
		}
		r.m.logf("would import version %s, build %s %s", v, strings.Join(r.archives[v].locales, ", "), then)
	}
	for _, a := range r.d.Aliases {
		r.warnOfAlias(a, "the new alias")
		r.m.logf("would make alias %q on what was version %s, and associate it with the instance", *a.BotAliasName, *a.BotVersion)
	}
}

// newLexAlias is an alias the restore made: its name, and its ARN in the backup and now
type newLexAlias struct{ name, old, arn string }

// makeBot makes the bot, its versions and its aliases
func (r *lexBotRestore) makeBot(ctx context.Context) ([]newLexAlias, error) {
	for i, v := range r.versions {
		if i > 0 {
			// The next import would leave in the draft whatever this version has and that one doesn't
			if err := r.emptyDraft(ctx, r.archives[r.versions[i-1]].locales); err != nil {
				return nil, fmt.Errorf("empty the draft for version %s: %w", v, err)
			}
		}
		if err := r.makeVersion(ctx, v); err != nil {
			return nil, fmt.Errorf("restore version %s of bot %q: %w", v, r.name, err)
		}
	}
	var aliases []newLexAlias
	for _, a := range r.d.Aliases {
		made, err := r.makeAlias(ctx, a)
		if err != nil {
			return nil, fmt.Errorf("make alias %q of bot %q: %w", *a.BotAliasName, r.name, err)
		}
		aliases = append(aliases, made)
	}
	return aliases, nil
}

// makeVersion imports a version into the draft, builds it, and unless it was the draft publishes it
func (r *lexBotRestore) makeVersion(ctx context.Context, v string) error {
	a := r.archives[v]
	r.cr.progressf("Importing version %s of Lex V2 bot %q", v, r.name)
	if err := r.importDraft(ctx, a.data); err != nil {
		return fmt.Errorf("import it: %w", err)
	}
	for _, locale := range a.locales {
		r.cr.progressf("Building %s of version %s of Lex V2 bot %q, which can take minutes", locale, v, r.name)
		if err := r.build(ctx, locale); err != nil {
			return fmt.Errorf("build %s: %w", locale, err)
		}
	}
	if v == lexDraft {
		r.made[v] = lexDraft
		return nil
	}
	spec := map[string]lextypes.BotVersionLocaleDetails{}
	for _, locale := range a.locales {
		spec[locale] = lextypes.BotVersionLocaleDetails{SourceBotVersion: aws.String(lexDraft)}
	}
	out, err := r.lex.CreateBotVersion(ctx, &lexmodelsv2.CreateBotVersionInput{BotId: aws.String(r.botID),
		BotVersionLocaleSpecification: spec, Description: aws.String("Restored from version " + v)}, r.inRegion)
	if err != nil {
		return fmt.Errorf("publish it: %w", err)
	}
	err = r.wait(ctx, func() (bool, error) {
		b, err := r.lex.DescribeBotVersion(ctx, &lexmodelsv2.DescribeBotVersionInput{BotId: aws.String(r.botID),
			BotVersion: out.BotVersion}, r.inRegion)
		if err != nil {
			return false, notYet(err)
		}
		if b.BotStatus == lextypes.BotStatusFailed {
			return false, lexFailed(b.FailureReasons)
		}
		return b.BotStatus == lextypes.BotStatusAvailable, nil
	})
	r.made[v] = aws.ToString(out.BotVersion)
	return wrapf(err, "publish it")
}

// importDraft has Lex import an export as the bot's draft: the first makes the bot, and fails if there's one of its name
func (r *lexBotRestore) importDraft(ctx context.Context, data []byte) error {
	importID, err := r.send(ctx, data)
	if err != nil {
		return err
	}
	strategy := lextypes.MergeStrategyFailOnConflict
	if r.botID != "" {
		strategy = lextypes.MergeStrategyOverwrite
	}
	// Set even for an import Lex refuses outright: an answer that's lost may be to one it began
	r.importing = true
	if _, err := r.lex.StartImport(ctx, &lexmodelsv2.StartImportInput{ImportId: importID, MergeStrategy: strategy,
		ResourceSpecification: &lextypes.ImportResourceSpecification{BotImportSpecification: &lextypes.BotImportSpecification{
			BotName: aws.String(r.name), RoleArn: aws.String(r.role), DataPrivacy: r.d.DataPrivacy,
			ErrorLogSettings: r.d.ErrorLogSettings, IdleSessionTTLInSeconds: r.d.IdleSessionTTLInSeconds,
		}}}, r.inRegion); err != nil {
		return err
	}
	id := ""
	err = r.wait(ctx, func() (bool, error) {
		i, err := r.lex.DescribeImport(ctx, &lexmodelsv2.DescribeImportInput{ImportId: importID}, r.inRegion)
		if err != nil {
			return false, notYet(err)
		}
		switch i.ImportStatus {
		case lextypes.ImportStatusFailed, lextypes.ImportStatusDeleting:
			return false, lexFailed(i.FailureReasons)
		}
		id = aws.ToString(i.ImportedResourceId)
		return i.ImportStatus == lextypes.ImportStatusCompleted, nil
	})
	if err != nil {
		return err
	}
	if id == "" || r.botID != "" && id != r.botID {
		return fmt.Errorf("it was imported as bot %q, not the one this restore made", id)
	}
	r.botID = id
	return nil
}

// send uploads an export for an import, and returns the import's ID
func (r *lexBotRestore) send(ctx context.Context, data []byte) (*string, error) {
	for try := 1; ; try++ {
		up, err := r.lex.CreateUploadUrl(ctx, &lexmodelsv2.CreateUploadUrlInput{}, r.inRegion)
		if err != nil {
			return nil, err
		}
		if err = upload(ctx, aws.ToString(up.UploadUrl), data); err == nil {
			return up.ImportId, nil
		}
		if try == lexUploadTries || ctx.Err() != nil {
			return nil, fmt.Errorf("upload it: %w", err)
		}
		r.cr.progressf("Uploading it again: %v", err)
	}
}

// build builds one language of the draft
func (r *lexBotRestore) build(ctx context.Context, locale string) error {
	if _, err := r.lex.BuildBotLocale(ctx, &lexmodelsv2.BuildBotLocaleInput{BotId: aws.String(r.botID),
		BotVersion: aws.String(lexDraft), LocaleId: aws.String(locale)}, r.inRegion); err != nil {
		return err
	}
	return r.wait(ctx, func() (bool, error) {
		l, err := r.describeLocale(ctx, locale)
		if err != nil {
			return false, notYet(err)
		}
		if l.BotLocaleStatus == lextypes.BotLocaleStatusFailed {
			return false, lexFailed(l.FailureReasons)
		}
		return l.BotLocaleStatus == lextypes.BotLocaleStatusBuilt, nil
	})
}

// emptyDraft takes the languages of the version imported last out of the new bot's draft. The version keeps its own.
func (r *lexBotRestore) emptyDraft(ctx context.Context, locales []string) error {
	for _, locale := range locales {
		if _, err := r.lex.DeleteBotLocale(ctx, &lexmodelsv2.DeleteBotLocaleInput{BotId: aws.String(r.botID),
			BotVersion: aws.String(lexDraft), LocaleId: aws.String(locale)}, r.inRegion); err != nil {
			return err
		}
		if err := r.wait(ctx, func() (bool, error) {
			l, err := r.describeLocale(ctx, locale)
			if notFound(err) {
				return true, nil
			}
			if err == nil && l.BotLocaleStatus == lextypes.BotLocaleStatusFailed {
				err = lexFailed(l.FailureReasons)
			}
			return false, err
		}); err != nil {
			return err
		}
	}
	return nil
}

func (r *lexBotRestore) describeLocale(ctx context.Context, locale string) (*lexmodelsv2.DescribeBotLocaleOutput, error) {
	return r.lex.DescribeBotLocale(ctx, &lexmodelsv2.DescribeBotLocaleInput{BotId: aws.String(r.botID),
		BotVersion: aws.String(lexDraft), LocaleId: aws.String(locale)}, r.inRegion)
}

// makeAlias makes an alias on the new version, with its settings. The test alias, which every bot has, is only given them.
func (r *lexBotRestore) makeAlias(ctx context.Context, a lexV2AliasDefinition) (newLexAlias, error) {
	id := aws.ToString(a.BotAliasId)
	version := aws.String(r.made[*a.BotVersion])
	locales, logs := r.mapAliasSettings(a)
	if id == lexTestAlias {
		if _, err := r.lex.UpdateBotAlias(ctx, &lexmodelsv2.UpdateBotAliasInput{BotId: aws.String(r.botID),
			BotAliasId: a.BotAliasId, BotAliasName: a.BotAliasName, BotVersion: version, Description: a.Description,
			BotAliasLocaleSettings: locales, ConversationLogSettings: logs,
			SentimentAnalysisSettings: a.SentimentAnalysisSettings}, r.inRegion); err != nil {
			return newLexAlias{}, err
		}
	} else {
		out, err := r.lex.CreateBotAlias(ctx, &lexmodelsv2.CreateBotAliasInput{BotId: aws.String(r.botID),
			BotAliasName: a.BotAliasName, BotVersion: version, Description: a.Description,
			BotAliasLocaleSettings: locales, ConversationLogSettings: logs,
			SentimentAnalysisSettings: a.SentimentAnalysisSettings}, r.inRegion)
		if err != nil {
			return newLexAlias{}, err
		}
		id = aws.ToString(out.BotAliasId)
	}
	err := r.wait(ctx, func() (bool, error) {
		b, err := r.lex.DescribeBotAlias(ctx, &lexmodelsv2.DescribeBotAliasInput{BotId: aws.String(r.botID),
			BotAliasId: aws.String(id)}, r.inRegion)
		if err != nil {
			return false, notYet(err)
		}
		if b.BotAliasStatus == lextypes.BotAliasStatusFailed {
			return false, lexFailed(nil)
		}
		return b.BotAliasStatus == lextypes.BotAliasStatusAvailable, nil
	})
	if err != nil {
		return newLexAlias{}, err
	}
	made := newLexAlias{name: *a.BotAliasName, old: *a.AliasArn, arn: "arn:" + r.target.partition + ":lex:" + r.region + ":" +
		r.target.account + ":bot-alias/" + r.botID + "/" + id}
	r.warnOfAlias(a, made.arn)
	return made, nil
}

// mapAliasSettings is an alias's languages and logs as the new alias has them: a Lambda function in the account and Region
// the bot came from becomes the one of the same name where it's made, and logs, whose groups and buckets are the old
// account's or Region's, are left out when that's another
func (r *lexBotRestore) mapAliasSettings(a lexV2AliasDefinition) (map[string]lextypes.BotAliasLocaleSettings, *lextypes.ConversationLogSettings) {
	if !r.moved() {
		return a.BotAliasLocaleSettings, a.ConversationLogSettings
	}
	locales := map[string]lextypes.BotAliasLocaleSettings{}
	for locale, s := range a.BotAliasLocaleSettings {
		if s.CodeHookSpecification != nil && s.CodeHookSpecification.LambdaCodeHook != nil {
			hook := *s.CodeHookSpecification.LambdaCodeHook
			if fn, err := arn.Parse(aws.ToString(hook.LambdaARN)); err == nil && fn.AccountID == r.source.AccountID &&
				fn.Region == aws.ToString(r.d.Region) {
				fn.Partition, fn.AccountID, fn.Region = r.target.partition, r.target.account, r.region
				hook.LambdaARN = aws.String(fn.String())
			}
			s.CodeHookSpecification = &lextypes.CodeHookSpecification{LambdaCodeHook: &hook}
		}
		locales[locale] = s
	}
	return locales, nil
}

// warnOfAlias warns of what the new alias, at aliasARN, needs that restore doesn't do
func (r *lexBotRestore) warnOfAlias(a lexV2AliasDefinition, aliasARN string) {
	locales, logs := r.mapAliasSettings(a)
	if a.ConversationLogSettings != nil && logs == nil {
		r.m.warn("alias %q's conversation logs are left out, as they went to the other account or Region: set them in Lex",
			*a.BotAliasName)
	}
	var functions []string
	for _, s := range locales {
		if s.CodeHookSpecification == nil || s.CodeHookSpecification.LambdaCodeHook == nil {
			continue
		}
		if fn := aws.ToString(s.CodeHookSpecification.LambdaCodeHook.LambdaARN); fn != "" && !slices.Contains(functions, fn) {
			functions = append(functions, fn)
		}
	}
	slices.Sort(functions)
	for _, fn := range functions {
		r.m.warn("alias %q calls Lambda function %s, which must exist and let lexv2.amazonaws.com invoke it for %s: restore "+
			"doesn't check or change its policy", *a.BotAliasName, fn, aliasARN)
	}
}

// associate associates the new aliases with the instance, and says what the flows that named the old ones need. The bot is
// whole by now, so one that fails is only to be associated by hand.
func (r *lexBotRestore) associate(ctx context.Context, aliases []newLexAlias) error {
	var errs []error
	for _, a := range aliases {
		r.cr.progressf("Associating alias %q of Lex V2 bot %q", a.name, r.name)
		_, err := r.cr.connectAPI().AssociateBot(ctx, &connect.AssociateBotInput{InstanceId: r.cr.ConnectInstanceId,
			LexV2Bot: &types.LexV2Bot{AliasArn: aws.String(a.arn)}})
		if err != nil {
			errs = append(errs, fmt.Errorf("bot %q is restored, but its alias %q (%s) could not be associated with the "+
				"instance: associate it in Connect: %w", r.name, a.name, a.arn, err))
		}
		r.m.say("Lex V2 bot %q, alias %q: backup %s → made as %s. A flow that names the old one needs pointing at the new one",
			r.name, a.name, a.old, a.arn)
	}
	return errors.Join(errs...)
}

// wait looks at something Lex is making until it's done, fails or has taken lexRestoreWait
func (r *lexBotRestore) wait(ctx context.Context, done func() (bool, error)) error {
	sleep := r.cr.sleep
	if sleep == nil {
		sleep = sleepContext
	}
	for waited := time.Duration(0); ; waited += lexRestorePoll {
		if ok, err := done(); ok || err != nil {
			return err
		}
		if waited >= lexRestoreWait {
			return fmt.Errorf("waited %s and Lex hasn't finished", lexRestoreWait)
		}
		if err := sleep(ctx, lexRestorePoll); err != nil {
			return fmt.Errorf("stopped waiting for Lex: %w", err)
		}
	}
}

// notYet is the error of a look at something just made, nil when Lex only doesn't have it yet
func notYet(err error) error {
	if notFound(err) {
		return nil
	}
	return err
}

// lexFailed is the error for something Lex couldn't make, for these reasons
func lexFailed(reasons []string) error {
	if len(reasons) == 0 {
		return errors.New("it failed in Lex, which gives no reason")
	}
	return fmt.Errorf("it failed in Lex: %s", strings.Join(reasons, "; "))
}

// upload puts data at presigned, a link Lex gave for a bot's export. No error it returns holds the URL.
func upload(ctx context.Context, presigned string, data []byte) error {
	u, err := url.Parse(presigned)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		// url.Parse's error quotes the URL, so it isn't passed on
		return errors.New("the presigned URL isn't an https URL")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, u.String(), bytes.NewReader(data))
	if err != nil {
		return redact(err, presigned)
	}
	client := *promptAudioHTTP
	client.Timeout = lexUploadTimeout
	resp, err := client.Do(req)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err // its message quotes the URL
		}
		return redact(err, presigned)
	}
	// S3's error body names the bucket and key and may echo the request, so only the status is kept
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP status %d", resp.StatusCode)
	}
	return nil
}
