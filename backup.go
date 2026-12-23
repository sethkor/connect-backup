package connect_backup

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/url"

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
type ConnectBackup struct {
	Svc             ConnectAPI
	TheWriter       Writer
	RawFlow         bool
	AllVersions     bool // back up every published version of each flow and flow module, not only those aliased
	ConnectInstance types.Instance
	// tally counts the files written and failed per resource type, for the summary Backup logs. Nil is fine: the
	// backup functions then count nothing.
	tally *tally
}

// tally counts the files a backup wrote, failed to write and skipped, per resource type. A flow or module version left
// out of its flow's file counts as skipped too.
type tally struct {
	order   []ConnectElement
	written map[ConnectElement]int
	failed  map[ConnectElement]int
	skipped map[ConnectElement]int
}

func newTally() *tally {
	return &tally{written: map[ConnectElement]int{}, failed: map[ConnectElement]int{}, skipped: map[ConnectElement]int{}}
}

func (t *tally) count(kind ConnectElement, counts map[ConnectElement]int) {
	if t.written[kind] == 0 && t.failed[kind] == 0 && t.skipped[kind] == 0 {
		t.order = append(t.order, kind)
	}
	counts[kind]++
}

func (t *tally) add(kind ConnectElement, err error) {
	if t == nil {
		return
	}
	if err != nil {
		t.count(kind, t.failed)
	} else {
		t.count(kind, t.written)
	}
}

func (t *tally) skip(kind ConnectElement) {
	if t == nil {
		return
	}
	t.count(kind, t.skipped)
}

// log prints the summary: written and failed per resource type, in the order they were backed up
func (t *tally) log() {
	if t == nil || len(t.order) == 0 {
		return
	}
	log.Println("Summary: written, failed and skipped per resource type")
	for _, kind := range t.order {
		log.Printf("  %-30s %5d written %5d failed %5d skipped", kind, t.written[kind], t.failed[kind], t.skipped[kind])
	}
}

// done counts one item of kind, written or failed, and returns err
func (cb ConnectBackup) done(kind ConnectElement, err error) error {
	cb.tally.add(kind, err)
	return err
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
	if expected(err) {
		cb.tally.skip(kind)
		log.Printf("Skipped %s: %v", what, err)
		return nil
	}
	return cb.done(kind, fmt.Errorf("%s: %w", what, err))
}

// withoutPath drops the file or object name from a write error: a user's file is named for the username, which stays out
// of the logs (writers.go). A request that fails on the way to S3 quotes the object's URL, and S3's refusal can quote its
// ARN.
func withoutPath(err error) error {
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

// backupItems backs up every resource type of the instance, whatever fails, and returns every failure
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
	)
}

// backupOneInstance prepares the writer for instance id, then backs it up
func (cb ConnectBackup) backupOneInstance(ctx context.Context, id *string) error {
	cb.ConnectInstance.Id = id
	if err := cb.TheWriter.init(aws.ToString(id)); err != nil {
		return wrapf(err, "instance %s: prepare the destination", aws.ToString(id))
	}
	return wrapf(cb.backupItems(ctx), "instance %s", aws.ToString(id))
}

// Backup backs up the instance whose ID ConnectInstance holds, or every instance in the account and region when the ID
// is empty. It goes on past failures and returns them all, joined; an instance ID that isn't found is an error.
// It logs a summary at the end: the files written and failed per resource type.
func (cb ConnectBackup) Backup(ctx context.Context) error {
	if cb.tally == nil {
		cb.tally = newTally()
	}
	defer cb.tally.log()

	want := aws.ToString(cb.ConnectInstance.Id)
	var errs []error
	found := false
	err := eachPage(ctx, connect.NewListInstancesPaginator(cb.Svc, &connect.ListInstancesInput{}), func(output *connect.ListInstancesOutput) {
		for _, v := range output.InstanceSummaryList {
			if want != "" && want != aws.ToString(v.Id) {
				continue
			}
			found = true
			log.Println("Backing up instance " + aws.ToString(v.InstanceAlias) + ", " + aws.ToString(v.Id))
			errs = append(errs, cb.backupOneInstance(ctx, v.Id))
		}
	})

	if err != nil {
		errs = append(errs, wrapf(err, "list instances"))
	} else if want != "" && !found {
		errs = append(errs, fmt.Errorf("instance ID %s was not found in this account and region", want))
	}
	return errors.Join(errs...)
}
