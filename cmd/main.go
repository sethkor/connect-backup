package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/alecthomas/kingpin/v2"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
	"github.com/aws/aws-sdk-go-v2/service/lexmodelsv2"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/sethkor/connect-backup"
)

var (
	version = "dev-local-version"
	commit  = "none"
	date    = "unknown"
)

// cli is the command line: the application and the values its flags and arguments parse into. newCLI makes a fresh
// one, so each run (each test) parses into its own values.
type cli struct {
	app      *kingpin.Application
	profile  *string
	region   *string
	instance *string
	quiet    *bool
	verbose  *bool

	backup      *kingpin.CmdClause
	file        *string
	s3          **url.URL
	bucketOwner *bool
	rawFlow     *bool
	versions    *bool
	lexBots     *bool
	flowName    *string
	ndjson      *bool

	restore       *kingpin.CmdClause
	typ           *string
	all           *bool
	create        *string
	createMissing *bool
	olderFiles    *bool
	removeExtras  *bool
	intoAnother   *bool
	dryRun        *bool
	republish     *bool
	tableValues   *bool
	lexRole       *string
	source        *string

	renameFlows  *kingpin.CmdClause
	prefix       *string
	allFlows     *bool
	renameDryRun *bool
	yes          *bool
}

func newCLI() *cli {
	c := &cli{app: kingpin.New("connect-backup", "A tool to backup and restore your AWS Connect instance")}
	app := c.app
	app.Version(version + " " + date + " " + commit)
	app.HelpFlag.Short('h')
	app.VersionFlag.Short('v')

	c.profile = app.Flag("profile", "AWS credentials/config file profile to use").String()
	c.region = app.Flag("region", "AWS region").String()
	c.instance = app.Flag("instance", "The AWS Connect instance id to backup").String()
	c.quiet = app.Flag("quiet", "Print only warnings and errors, on stderr").Default("false").Bool()
	c.verbose = app.Flag("verbose", "Log each item backed up, and a restore's progress, as structured lines on stderr").Default("false").Bool()

	c.backup = app.Command("backup", "Backup your instance")
	c.file = c.backup.Flag("file", "Write output to file with the provided path").ExistingDir()
	c.s3 = c.backup.Flag("s3", "Write file to S3 destination with path as a url").URL()
	c.bucketOwner = c.backup.Flag("bucket-owner-full-control", "With --s3, put objects with the bucket-owner-full-control ACL, for another account's bucket that uses ACLs").Default("false").Bool()
	c.rawFlow = c.backup.Flag("flows-raw", "writes the raw flow as an unescaped json object without the encapsulating connect ContactFlow object data").Default("false").Bool()
	c.versions = c.backup.Flag("versions", "Back up every published version of each flow and flow module, not only the versions an alias points at").Default("false").Bool()
	c.lexBots = c.backup.Flag("lex-bots", "Back up the definitions of the Lex V2 bots the instance uses too, by having Lex export them, which needs more permissions").Default("false").Bool()
	c.flowName = c.backup.Flag("flow-name", "name of a specific flow to backup/export").String()
	c.ndjson = c.backup.Flag("ndjson", "Write to stdout as one JSON object per line (NDJSON), each naming its item's instance, type and file; not with --file or --s3").Default("false").Bool()

	c.restore = app.Command("restore", "Restore a connect component, or with --all a whole backup, into --instance (the instance it came from or another)")
	// The values and the help come from the types Restore handles, so they can't drift from it
	c.typ = c.restore.Flag("type", "Type to restore: one of "+strings.Join(connect_backup.RestoreTypeNames(), ", ")+" (or --all)").Enum(
		connect_backup.RestoreTypeNames()...)
	c.all = c.restore.Flag("all", "Restore every object of the backup folder given, in dependency order, instead of one --type file").Default("false").Bool()
	c.create = c.restore.Flag("create", "Restore the object as a new one with this name (an email address: with this address) instead of overwriting").String()
	c.createMissing = c.restore.Flag("create-missing", "With --all, make each object the instance has none of the same name for, instead of refusing").Default("false").Bool()
	c.olderFiles = c.restore.Flag("include-older-files", "With --all, restore every file in the folder, not only those of the last backup: with --create-missing this makes deleted objects again, users included").Default("false").Bool()
	c.removeExtras = c.restore.Flag("remove-extras", "Remove the Lambda functions, Lex bots, approved origins, security keys, integration associations (and use cases), traffic distribution groups' agents and workspaces' assignments the instance has and the backup doesn't, instead of keeping them").Default("false").Bool()
	c.intoAnother = c.restore.Flag("into-another-instance", "Allow a restore into another instance than the one the backup came from, where objects of the same name are overwritten").Default("false").Bool()
	c.dryRun = c.restore.Flag("dry-run", "Print how the backup's objects map to the instance's and each call that would change it, and change nothing").Default("false").Bool()
	c.republish = c.restore.Flag("republish-versions", "Make a flow or module version the instance lacks by publishing its old content on the flow for a moment, then the current content again: contacts reaching the flow meanwhile run the old content").Default("false").Bool()
	c.tableValues = c.restore.Flag("data-table-values", "Restore data tables' values too, with --type data-tables or --all: adds those the instance lacks and overwrites live ones that differ from the backup, with no undo. Without it only their definitions are restored").Default("false").Bool()
	c.lexRole = c.restore.Flag("lex-role", "With --type lex-v2-bot-definitions, the ARN of the IAM role the bot gets, instead of the one it had: needed for a bot from another account").String()
	c.source = c.restore.Arg("json", "Location of restoration json (s3 URL or file), or with --all the backup's folder (the one named for the instance it came from)").Required().String()

	c.renameFlows = app.Command("rename-flows", "Rename all demo call flows with a prefix, asking first unless --yes is given.  Defaults to just the AWS Demo flows")
	c.prefix = c.renameFlows.Flag("prefix", "Prefix to use").Default("~").String()
	c.allFlows = c.renameFlows.Flag("all-flows", "Rename all flows").Default("false").Bool()
	c.renameDryRun = c.renameFlows.Flag("dry-run", "Print each flow's name and new name, and rename nothing").Default("false").Bool()
	c.yes = c.renameFlows.Flag("yes", "Rename without asking for confirmation").Short('y').Default("false").Bool()
	return c
}

// deps is what a run reaches AWS through: the configuration loader and the clients made from it. main uses the real
// ones (awsDeps); tests pass fakes, so nothing calls AWS.
type deps struct {
	loadConfig func(ctx context.Context, profile, region string) (aws.Config, error)
	connect    func(aws.Config) connect_backup.ConnectAPI
	lex        func(aws.Config) connect_backup.LexAPI
	lexRestore func(aws.Config) connect_backup.LexRestoreAPI
	s3         func(aws.Config) connect_backup.S3API
	// stderr, when set, takes the usage errors and usage in place of kingpin's own writers, and the progress line and
	// rename-flows' question in place of os.Stderr
	stderr io.Writer
	// stdin, when set, takes the place of the terminal rename-flows' confirmation is read from
	stdin io.Reader
	// terminal, when set, reports whether a stream is a terminal; unset, none is
	terminal func(*os.File) bool
	// terminate, when set, replaces kingpin's os.Exit, which it calls itself for --help, --version and no command
	// (usage, then exit 0)
	terminate func(int)
}

func awsDeps() deps {
	return deps{
		loadConfig: connect_backup.LoadAWSConfig,
		connect:    func(cfg aws.Config) connect_backup.ConnectAPI { return connect.NewFromConfig(cfg) },
		lex:        func(cfg aws.Config) connect_backup.LexAPI { return lexmodelsv2.NewFromConfig(cfg) },
		lexRestore: func(cfg aws.Config) connect_backup.LexRestoreAPI { return lexmodelsv2.NewFromConfig(cfg) },
		s3:         func(cfg aws.Config) connect_backup.S3API { return s3.NewFromConfig(cfg) },
		terminal:   isTerminal,
	}
}

// isTerminal reports whether f is a terminal: a character device, as the standard library sees one, that isn't said to
// be a dumb one. The null device is one too, where what's printed doesn't matter.
func isTerminal(f *os.File) bool {
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0 && os.Getenv("TERM") != "dumb"
}

// reporter is where command's progress goes: --quiet, --verbose, or by default a progress line for a backup in a terminal
// and plain lines (nil) for anything else. A backup to stdout gets plain lines too: its JSON, or what a pipe makes of it, may
// go to the same terminal, where the progress line would run into it.
func (c *cli) reporter(command string, d deps) connect_backup.Reporter {
	var out io.Writer = os.Stderr
	if d.stderr != nil {
		out = d.stderr
	}
	switch {
	case *c.quiet:
		return connect_backup.QuietReporter()
	case *c.verbose:
		return connect_backup.SlogReporter(slog.New(slog.NewTextHandler(out, &slog.HandlerOptions{Level: slog.LevelDebug})))
	case command == c.backup.FullCommand() && (*c.file != "" || *c.s3 != nil) && d.terminal != nil && d.terminal(os.Stderr):
		return connect_backup.TerminalReporter(out)
	}
	return nil
}

func main() {
	os.Exit(run(context.Background(), os.Args[1:], awsDeps()))
}

// run runs the command line args and returns the exit status: 0, or 1 for any failure, a partial one included. A usage
// error is written as kingpin writes it ("connect-backup: error: ..."); any other failure is logged.
func run(ctx context.Context, args []string, d deps) int {
	c := newCLI()
	if d.stderr != nil {
		c.app.ErrorWriter(d.stderr)
		c.app.UsageWriter(d.stderr)
	}
	if d.terminate != nil {
		c.app.Terminate(d.terminate)
	}

	command, err := c.app.Parse(args)
	if err != nil {
		c.app.Errorf("%s, try --help", err)
		return 1
	}
	if *c.quiet && *c.verbose {
		c.app.Errorf("%s", "--quiet and --verbose can't be used together")
		return 1
	}
	if command == c.backup.FullCommand() {
		if err := checkBackupFlags(*c.file, *c.s3, *c.bucketOwner, *c.ndjson); err != nil {
			c.app.Errorf("%s", err)
			return 1
		}
		if *c.lexBots && *c.flowName != "" {
			c.app.Errorf("%s", "--lex-bots applies to a whole backup: use it without --flow-name")
			return 1
		}
	}
	if command == c.restore.FullCommand() {
		if err := checkRestoreFlags(*c.typ, *c.all, *c.create, *c.createMissing, *c.olderFiles, *c.republish, *c.tableValues); err != nil {
			c.app.Errorf("%s", err)
			return 1
		}
		if *c.lexRole != "" && *c.typ != string(connect_backup.LexV2Definitions) {
			c.app.Errorf("%s", "--lex-role applies to a Lex V2 bot's definition: use it with --type lex-v2-bot-definitions")
			return 1
		}
	}

	if err := c.execute(ctx, command, d); err != nil {
		log.Print(err)
		if hint := connect_backup.PermissionHint(err, version); hint != "" {
			log.Print(hint)
		}
		return 1
	}
	return 0
}

// execute runs the parsed command
func (c *cli) execute(ctx context.Context, command string, d deps) error {
	cfg, err := d.loadConfig(ctx, *c.profile, *c.region)
	if err != nil {
		return err
	}

	switch command {
	case c.backup.FullCommand():
		var theWriter connect_backup.Writer = &connect_backup.StdoutWriter{}
		if *c.file != "" {
			theWriter = &connect_backup.FileWriter{
				BasePath: *c.file + string(os.PathSeparator),
			}
		} else if *c.s3 != nil {
			theWriter = &connect_backup.S3Writer{
				Destination:            *(*c.s3),
				Config:                 cfg,
				BucketOwnerFullControl: *c.bucketOwner,
				S3Client:               d.s3(cfg),
			}
		} else if *c.ndjson {
			theWriter = &connect_backup.NDJSONWriter{}
		}

		cb := connect_backup.ConnectBackup{
			ConnectInstance: types.Instance{
				Id: c.instance,
			},
			TheWriter:      theWriter,
			Svc:            d.connect(cfg),
			Lex:            d.lex(cfg),
			RawFlow:        *c.rawFlow,
			AllVersions:    *c.versions,
			LexDefinitions: *c.lexBots,
			Reporter:       c.reporter(command, d),
		}

		if *c.lexBots {
			// Ctrl-C ends the backup once the export Lex is making is deleted; a second ends it at once
			var stop context.CancelFunc
			ctx, stop = signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
			defer stop()
			context.AfterFunc(ctx, stop)
		}
		if *c.flowName == "" {
			return cb.Backup(ctx)
		}
		return cb.BackupFlowByName(ctx, *c.flowName)

	case c.restore.FullCommand():
		cr := connect_backup.ConnectRestore{
			ConnectInstanceId: c.instance,
			Config:            cfg,
			Source:            *c.source,
			Element:           connect_backup.ConnectElement(*c.typ),
			NewName:           *c.create,
			ConnectSvc:        d.connect(cfg),
			S3Svc:             d.s3(cfg),
			DryRun:            *c.dryRun,
			CreateMissing:     *c.createMissing,
			IncludeOlderFiles: *c.olderFiles,
			RemoveExtras:      *c.removeExtras,
			RepublishVersions: *c.republish,
			LexSvc:            d.lexRestore(cfg),
			LexRoleArn:        *c.lexRole,
			Reporter:          c.reporter(command, d),

			IntoAnotherInstance:    *c.intoAnother,
			RestoreDataTableValues: *c.tableValues,
		}
		// Ctrl-C ends the restore once a flow with an old version's content has its current content back, and an archived
		// flow or module that was made active to be restored is archived again
		ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
		defer stop()
		if *c.all {
			return cr.RestoreBackup(ctx)
		}
		return cr.Restore(ctx)

	case c.renameFlows.FullCommand():
		return renameFlows(ctx, d.connect(cfg), c.instance, *c.prefix, *c.allFlows, c.renameMode(d))
	}
	return fmt.Errorf("unknown command %q", command)
}

// renameMode is how rename-flows goes about it: confirm is asked before anything is renamed, unless yes says not to ask
type renameMode struct {
	dryRun, yes bool
	confirm     func(question string) (bool, error)
	// reporter takes each rename made, or that there was none to make
	reporter connect_backup.Reporter
}

// renameMode reads the mode from the flags: --dry-run renames nothing, and --yes doesn't ask
func (c *cli) renameMode(d deps) renameMode {
	m := renameMode{dryRun: *c.renameDryRun, yes: *c.yes,
		reporter: c.reporter(c.renameFlows.FullCommand(), d)}
	if !*c.yes {
		var in io.Reader = os.Stdin
		if d.stdin != nil {
			in = d.stdin
		}
		var out io.Writer = os.Stderr
		if d.stderr != nil {
			out = d.stderr
		}
		m.confirm = func(question string) (bool, error) { return confirm(in, out, question) }
	}
	return m
}

// confirm asks question on out and reports whether in answers y or yes. No answer at all (a script's empty stdin) is
// an error that names --yes, so an unattended run fails rather than quietly renames nothing.
func confirm(in io.Reader, out io.Writer, question string) (bool, error) {
	_, _ = fmt.Fprint(out, question+" [y/N] ")
	answer, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && (answer == "" || !errors.Is(err, io.EOF)) {
		_, _ = fmt.Fprintln(out)
		return false, errors.New("nothing renamed: no answer to the confirmation (give --yes to rename without asking)")
	}
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "y", "yes":
		return true, nil
	}
	return false, nil
}

// instanceName is how the question names an instance: its alias with its ID, or its ID alone when it has no alias
func instanceName(i *types.Instance) string {
	if alias := aws.ToString(i.InstanceAlias); alias != "" {
		return fmt.Sprintf("%s (%s)", alias, aws.ToString(i.Id))
	}
	return aws.ToString(i.Id)
}

// renameFlows checks the instance exists, prints each rename, and once confirmed makes them. Every failure is returned,
// so main exits non-zero; so is a refusal.
func renameFlows(ctx context.Context, svc connect_backup.ConnectAPI, instanceID *string, prefix string, allFlows bool,
	mode renameMode) error {
	result, err := svc.DescribeInstance(ctx, &connect.DescribeInstanceInput{
		InstanceId: instanceID,
	})
	if err != nil {
		return fmt.Errorf("connect instance not found in this account (or an IAM permissions issue): %w", err)
	}
	cb := connect_backup.ConnectBackup{
		ConnectInstance: *result.Instance,
		Svc:             svc,
		Reporter:        mode.reporter,
	}
	renames, err := cb.PlanRenameFlows(ctx, prefix, allFlows)
	if err != nil {
		return err
	}
	if len(renames) == 0 {
		return nil
	}
	if mode.dryRun || !mode.yes {
		for _, r := range renames {
			fmt.Printf("%q → %q\n", r.From, r.To)
		}
	}
	if mode.dryRun {
		return nil
	}
	if !mode.yes {
		if mode.confirm == nil {
			return errors.New("nothing renamed: neither confirmed nor told not to ask")
		}
		ok, err := mode.confirm(fmt.Sprintf("Flows to rename in instance %s: %d. Rename them?",
			instanceName(result.Instance), len(renames)))
		if err != nil {
			return err
		}
		if !ok {
			return errors.New("nothing renamed: not confirmed")
		}
	}
	return cb.ApplyRenameFlows(ctx, renames)
}

// checkBackupFlags refuses backup flags that don't go together: --file with --s3, as a backup goes to one place;
// --bucket-owner-full-control without --s3, as no ACL applies to a file or to stdout, so it would be ignored; and --ndjson
// with either of --file and --s3, as it's how a backup to stdout is written. It also refuses an --s3 that names no bucket
// here, before the instance is read rather than at the first object put.
func checkBackupFlags(file string, s3 *url.URL, bucketOwnerFullControl, ndjson bool) error {
	if ndjson && (s3 != nil || file != "") {
		return errors.New("--ndjson applies only to a backup to stdout: use it without --file and --s3")
	}
	if s3 != nil && file != "" {
		return errors.New("--file and --s3 can't be used together: back up to one, then the other")
	}
	if bucketOwnerFullControl && s3 == nil {
		return errors.New("--bucket-owner-full-control applies only to a backup to S3: use it with --s3 and without --file")
	}
	if s3 != nil && (s3.Scheme != "s3" || s3.Host == "") {
		return fmt.Errorf("--s3 %q isn't an S3 URL: give s3://<bucket>, or s3://<bucket>/<prefix>", s3)
	}
	return nil
}

// checkRestoreFlags takes either --type or --all, never both, and the flags that go with each: --create names one
// object, --create-missing and --include-older-files apply to a whole backup, --republish-versions to flow and module versions, --data-table-values to
// data tables
func checkRestoreFlags(typ string, all bool, create string, createMissing, olderFiles, republish, tableValues bool) error {
	switch {
	case typ == "" && !all:
		return errors.New("required flag --type not provided: give --type, or --all for a whole backup")
	case typ != "" && all:
		return errors.New("--type and --all can't be used together")
	case all && create != "":
		return errors.New("--create names one object: use it with --type, or --create-missing with --all")
	case !all && createMissing:
		return errors.New("--create-missing applies to a whole backup: use it with --all, or --create with --type")
	case !all && olderFiles:
		return errors.New("--include-older-files applies to a whole backup: use it with --all")
	case republish && !all && typ != string(connect_backup.FlowVersions) && typ != string(connect_backup.FlowModuleVersions):
		return errors.New("--republish-versions applies to flow versions: use it with --all, or --type flow-versions or flow-module-versions")
	case tableValues && !all && typ != string(connect_backup.DataTables):
		return errors.New("--data-table-values applies to data tables: use it with --all or --type data-tables")
	}
	return nil
}
