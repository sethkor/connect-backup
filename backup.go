package connect_backup

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/url"
	"sync"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
	"github.com/aws/smithy-go"
)

// ConnectBackup backs up Connect instances to TheWriter.
//
// A failed Connect call or write doesn't stop a backup: the item is skipped, the backup goes on with everything else,
// and the failures come back together from Backup (or BackupFlowByName, RenameFlows) as one error made with
// errors.Join, each wrapped with the item it was for. A caller that gets an error knows the backup is incomplete.
//
// Expected states aren't failures in a full backup: a flow that was saved but never published (DescribeContactFlow
// can't describe it), or an item deleted between being listed and described, is logged, skipped and counted as
// skipped. BackupFlowByName fails on them instead: the one flow asked for wasn't backed up.
//
// Once a writer that prints every item to one stream (StdoutWriter, NDJSONWriter) can't, the backup stops there: the
// rest couldn't be written. That failure is returned once, not for each item left.
type ConnectBackup struct {
	Svc             ConnectAPI
	Lex             LexAPI // gives Lex V2 bots their names; nil leaves the names out of the backup
	TheWriter       Writer
	RawFlow         bool
	LexDefinitions  bool // back up the definitions of the instance's Lex V2 bots too, which needs Lex
	AllVersions     bool // back up every published version of each flow and flow module, not only those aliased
	ConnectInstance types.Instance
	// Reporter takes the backup's progress and summary. Nil logs them as plain lines, through the log package.
	Reporter Reporter
	// tally counts the files written and failed per resource type, for the summary Backup reports. Nil is fine: the
	// backup functions then count nothing.
	tally *tally
	// emails is the instance's email addresses, searched for once in its backup (backupOneInstance). Nil searches each
	// time.
	emails *emailSearch
	// seen records the instance's manifest (backupOneInstance). Nil records none.
	seen *manifestRecorder
}

// tally counts the files a backup wrote, failed to write and skipped, per resource type. A flow or module whose
// versions file lacks one deleted meanwhile counts once as skipped too. It's safe for concurrent use.
type tally struct {
	mu      sync.Mutex
	order   []ConnectElement
	written map[ConnectElement]int
	failed  map[ConnectElement]int
	skipped map[ConnectElement]int
}

func newTally() *tally {
	return &tally{written: map[ConnectElement]int{}, failed: map[ConnectElement]int{}, skipped: map[ConnectElement]int{}}
}

func (t *tally) count(kind ConnectElement, o outcome) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.written[kind] == 0 && t.failed[kind] == 0 && t.skipped[kind] == 0 {
		t.order = append(t.order, kind)
	}
	switch o {
	case written:
		t.written[kind]++
	case failed:
		t.failed[kind]++
	case skipped:
		t.skipped[kind]++
	}
}

// of is kind's counts
func (t *tally) of(kind ConnectElement) (written, failed, skipped int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.written[kind], t.failed[kind], t.skipped[kind]
}

// each calls fn with each resource type's counts, in the order they were backed up
func (t *tally) each(fn func(kind ConnectElement, written, failed, skipped int)) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, kind := range t.order {
		fn(kind, t.written[kind], t.failed[kind], t.skipped[kind])
	}
}

// start reports that the backup of a resource type starts
func (cb ConnectBackup) start(kind ConnectElement, title string) {
	if cb.streamFailure() != nil {
		return
	}
	reporterOr(cb.Reporter).start(kind, title)
}

// infof reports progress, warnf something the user should look at. Neither may name a user, phone number or email
// address but by ID (reporter.go). Once a stream has failed they're silent, as start is: the backup has stopped.
func (cb ConnectBackup) infof(format string, args ...interface{}) {
	cb.message(slog.LevelInfo, format, args...)
}

func (cb ConnectBackup) warnf(format string, args ...interface{}) {
	cb.message(slog.LevelWarn, format, args...)
}

func (cb ConnectBackup) message(level slog.Level, format string, args ...interface{}) {
	if cb.streamFailure() != nil {
		return
	}
	reporterOr(cb.Reporter).message(level, fmt.Sprintf(format, args...))
}

// finish reports the summary
func (cb ConnectBackup) finish() { reporterOr(cb.Reporter).summary(cb.tally) }

// item counts and reports one item of kind, written or failed, and returns err. format names the item, for the report
// of one written: a user, phone number or email address by its ID.
//
// Once the output has failed, an item that couldn't be read or written because of that is only counted: Backup returns
// the failure itself (result).
func (cb ConnectBackup) item(kind ConnectElement, err error, format string, args ...interface{}) error {
	if (errors.Is(err, errStreamStopped) || errors.Is(err, context.Canceled)) && cb.streamFailure() != nil {
		cb.tally.count(kind, failed)
		return nil
	}
	o, text := written, ""
	if err != nil {
		o, text = failed, "Failed: "+err.Error()
	} else {
		text = "Wrote " + fmt.Sprintf(format, args...)
	}
	cb.tally.count(kind, o)
	reporterOr(cb.Reporter).item(kind, o, text)
	return err
}

// wrote is item for an item that's just been written, err being the write's: it's wrapped with what wasn't written
func (cb ConnectBackup) wrote(kind ConnectElement, err error, format string, args ...interface{}) error {
	return cb.item(kind, wrapf(err, "write "+format, args...), format, args...)
}

// done is item for a type with one file, or a failure that's no one item's (its list's)
func (cb ConnectBackup) done(kind ConnectElement, err error) error {
	return cb.item(kind, err, "%s", kind)
}

// skipf counts and reports one item of kind skipped; format says what, and why. Once a stream has failed it's only
// counted.
func (cb ConnectBackup) skipf(kind ConnectElement, format string, args ...interface{}) {
	cb.tally.count(kind, skipped)
	if cb.streamFailure() != nil {
		return
	}
	reporterOr(cb.Reporter).item(kind, skipped, "Skipped "+fmt.Sprintf(format, args...))
}

// expected reports whether a describe error is an expected state rather than a failure: a flow that was saved but
// never published, or an item deleted since it was listed
func expected(err error) bool {
	var apiErr smithy.APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	switch apiErr.ErrorCode() {
	case (&types.ContactFlowNotPublishedException{}).ErrorCode(), (&types.ResourceNotFoundException{}).ErrorCode():
		return true
	}
	return false
}

// describeFailed handles a failed describe of one listed item: an expected state is logged, counted as skipped and
// returns nil; anything else is counted as failed and returned, wrapped with what failed
func (cb ConnectBackup) describeFailed(kind ConnectElement, err error, format string, args ...interface{}) error {
	what := fmt.Sprintf(format, args...)
	if notFound(err) {
		cb.seen.gone(kind)
	}
	if expected(err) {
		cb.skipf(kind, "%s: %v", what, err)
		return nil
	}
	return cb.done(kind, fmt.Errorf("%s: %w", what, err))
}

// errKept is what writing an incomplete item gives when there was a file already, which was kept: the last backup's, or,
// if S3's answer to this one's put was lost and the SDK sent it again, the one just written
var errKept = errors.New("incomplete, so the file already there is kept")

// writeItem writes b, an item's backup. When it isn't complete (a list that's part of it failed), it's written only
// where there's no file of its name yet: part of an item is better than none, but mustn't replace the last backup's
// file, which may have the whole of it. That file is then kept, and errKept returned.
func (cb ConnectBackup) writeItem(b interface{}, complete bool) error {
	if w, ok := cb.TheWriter.(newWriter); ok && !complete {
		return w.writeNew(b)
	}
	return cb.TheWriter.write(b)
}

// withoutPath drops the file or object name from a write error: a user's file is named for the username, which stays out
// of the logs (writers.go). A request that fails on the way to S3 quotes the object's URL, and S3's refusal can quote its
// ARN. A stream's error names no item, so it's returned as it is.
func withoutPath(err error) error {
	var streamErr *streamError
	if errors.As(err, &streamErr) {
		return err
	}
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		return fmt.Errorf("%s: %w", pathErr.Op, pathErr.Err)
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return fmt.Errorf("%s: %w", urlErr.Op, urlErr.Err)
	}
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		return codeOnlyError{apiErr}
	}
	return err
}

// codeOnlyError is an AWS error whose text is its code alone, for one whose message can name what mustn't be logged
type codeOnlyError struct{ err smithy.APIError }

func (e codeOnlyError) Error() string { return "refused with " + e.err.ErrorCode() }
func (e codeOnlyError) Unwrap() error { return e.err }

// wrapf wraps a non-nil err with what failed; a nil err stays nil
func wrapf(err error, format string, args ...interface{}) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: %w", fmt.Sprintf(format, args...), err)
}

// backupItems backs up every resource type of the instance, whatever fails, and returns every failure (once a
// stream has failed, item leaves out those it caused)
func (cb ConnectBackup) backupItems(ctx context.Context) error {
	return errors.Join(
		cb.backupInstanceAttributes(ctx),
		cb.backupInstance(ctx),
		cb.backupLambdas(ctx),
		cb.backupLex(ctx),
		cb.backupInstanceIntegrations(ctx),
		cb.backupPrompts(ctx),
		cb.backupHours(ctx),
		cb.backupQuickConnects(ctx),
		cb.backupFlows(ctx),
		cb.backupFlowModules(ctx),
		cb.backupFlowVersions(ctx),
		cb.backupFlowModuleVersions(ctx),
		cb.backupUsers(ctx),
		cb.backupSecurityProfiles(ctx),
		cb.backupAgentStatuses(ctx),
		cb.backupPredefinedAttributes(ctx),
		cb.backupTaskTemplates(ctx),
		cb.backupViews(ctx),
		cb.backupVocabularies(ctx),
		cb.backupDefaultVocabularies(ctx),
		cb.backupPhoneNumbers(ctx),
		cb.backupEmailAddresses(ctx),
		cb.backupRoutingProfile(ctx),
		cb.backupUserHierarchyGroups(ctx),
		cb.backupUserHierarchyStructure(ctx),
		cb.backupTrafficDistribution(ctx),
		cb.backupQueues(ctx),
		cb.backupRules(ctx),
		cb.backupEvaluationForms(ctx),
		cb.backupDataTables(ctx),
		cb.backupMetrics(ctx),
		cb.backupNotifications(ctx),
		cb.backupWorkspaces(ctx),
		cb.backupTestCases(ctx),
		cb.backupExtractionDefinitions(ctx),
	)
}

// prepare readies the writer for instance id, its warnings going to the backup's reporter
func (cb ConnectBackup) prepare(id string) error {
	if w, ok := cb.TheWriter.(interface{ setReporter(Reporter) }); ok {
		w.setReporter(cb.Reporter)
	}
	return cb.TheWriter.init(id)
}

// stopOnFailure gives a context for the backup that ends when TheWriter, if it's one that prints to a stream, can't
// write: the Connect calls left then fail at once instead of being made. The caller calls the function it returns when
// the backup is done.
func (cb ConnectBackup) stopOnFailure(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(ctx)
	if w, ok := cb.TheWriter.(interface{ onFailure(func()) }); ok {
		w.onFailure(cancel)
	}
	return ctx, cancel
}

// streamFailure is the write error that stopped a writer that prints to a stream, nil for none or another writer
func (cb ConnectBackup) streamFailure() error {
	if w, ok := cb.TheWriter.(interface{ failure() error }); ok {
		return w.failure()
	}
	return nil
}

// result joins a backup's errors, with the write error that stopped it if they don't hold it, so a backup whose output
// failed never passes
func (cb ConnectBackup) result(errs []error) error {
	err := errors.Join(errs...)
	if failure := cb.streamFailure(); failure != nil && !errors.Is(err, failure) {
		return errors.Join(err, wrapf(failure, "write the backup"))
	}
	return err
}

// unprepared is the error of an instance whose destination couldn't be readied, so nothing of it was backed up
type unprepared struct{ error }

func (e unprepared) Unwrap() error { return e.error }

// backupOneInstance prepares the writer for instance id, then backs it up, its manifest last
func (cb ConnectBackup) backupOneInstance(ctx context.Context, id *string) error {
	cb.ConnectInstance.Id = id
	cb.emails = &emailSearch{}
	if err := cb.prepare(aws.ToString(id)); err != nil {
		return unprepared{wrapf(err, "instance %s: prepare the destination", aws.ToString(id))}
	}
	cb.record()
	err := cb.backupItems(ctx)
	return wrapf(errors.Join(err, cb.writeManifest(ctx.Err() != nil)), "instance %s", aws.ToString(id))
}

// Backup backs up the instance whose ID ConnectInstance holds, or every instance in the account and region when the ID
// is empty. It goes on past failures, except a failed write to a stream (see ConnectBackup), and returns them all,
// joined; an instance ID that isn't found is an error.
// It reports a summary at the end: the files written and failed per resource type.
func (cb ConnectBackup) Backup(ctx context.Context) error {
	if cb.tally == nil {
		cb.tally = newTally()
	}
	defer cb.finish()
	ctx, cancel := cb.stopOnFailure(ctx)
	defer cancel()

	want := aws.ToString(cb.ConnectInstance.Id)
	var errs []error
	var ids []*string
	found := false
	err := eachPage(ctx, connect.NewListInstancesPaginator(cb.Svc, &connect.ListInstancesInput{}), func(output *connect.ListInstancesOutput) {
		for _, v := range output.InstanceSummaryList {
			if want != "" && want != aws.ToString(v.Id) {
				continue
			}
			found = true
			if cb.streamFailure() != nil {
				return
			}
			reporterOr(cb.Reporter).instance(fmt.Sprintf("Backing up instance %s, %s", aws.ToString(v.InstanceAlias),
				aws.ToString(v.Id)))
			err := cb.backupOneInstance(ctx, v.Id)
			errs = append(errs, err)
			if !errors.As(err, new(unprepared)) {
				ids = append(ids, v.Id)
			}
		}
	})

	if err != nil && cb.streamFailure() == nil {
		errs = append(errs, wrapf(err, "list instances"))
	} else if err == nil && want != "" && !found {
		errs = append(errs, fmt.Errorf("instance ID %s was not found in this account and region", want))
	} else if err == nil && !found {
		errs = append(errs, errors.New("this account has no Connect instance in this region, so nothing was backed up"))
	}
	if cb.LexDefinitions {
		errs = append(errs, cb.backupAllLexV2Definitions(ctx, ids))
	}
	return cb.result(errs)
}
