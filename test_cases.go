package connect_backup

import (
	"context"
	"errors"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// testCaseBackup is one test case's backup file, its members at the top of the file: the test case's newest content, the
// published one when that's what it is, else the saved one, with the content last published, if there is one, under
// Published
type testCaseBackup struct {
	types.TestCase
	Published *types.TestCase
}

// backupTestCases writes each test case to its own file, named for the test case's ID, as Connect doesn't say names are
// unique. The results of its runs aren't backed up.
func (cb ConnectBackup) backupTestCases(ctx context.Context) error {
	return backupListed(cb, TestCases, "Test Cases", func() ([]types.TestCaseSummary, error) {
		return allPages(ctx, connect.NewListTestCasesPaginator(cb.Svc, &connect.ListTestCasesInput{
			InstanceId: cb.ConnectInstance.Id, MaxResults: aws.Int32(listPage),
		}),
			func(o *connect.ListTestCasesOutput) []types.TestCaseSummary { return o.TestCaseSummaryList })
	}, func(c types.TestCaseSummary) error { return cb.backupTestCase(ctx, c) })
}

// backupTestCase writes one listed test case. One Connect lists as published but won't give the published content of is
// counted as failed, and written without it only where it has no file yet (writeItem).
func (cb ConnectBackup) backupTestCase(ctx context.Context, c types.TestCaseSummary) error {
	name := aws.ToString(c.Name)
	cb.saw(TestCases, c.Id)
	both, err := describeBoth(func(saved bool) (*types.TestCase, error) {
		status := types.TestCaseStatusPublished
		if saved {
			status = types.TestCaseStatusSaved
		}
		o, err := cb.Svc.DescribeTestCase(ctx, &connect.DescribeTestCaseInput{
			InstanceId: cb.ConnectInstance.Id, TestCaseId: c.Id, Status: status,
		})
		if err != nil {
			return nil, err
		}
		if o.TestCase == nil || o.TestCase.Id == nil {
			return nil, errors.New("no test case in the answer")
		}
		// Connect gives the saved content of one that has been published as PUBLISHED too (seen 2026-12-26), and a restore
		// would then publish it
		o.TestCase.Status = status
		return o.TestCase, nil
	}, c.Status == types.TestCaseStatusPublished, sameTestCase)
	if err != nil {
		return cb.describeFailed(TestCases, err, "describe test case %q", name)
	}
	cb.logUnpublished(both.unpublished, fmt.Sprintf("Test case %q", name))
	b := testCaseBackup{TestCase: *both.newest, Published: both.published}
	return cb.item(TestCases, errors.Join(
		wrapf(both.refused, "test case %q is published, but describing its published content failed", name),
		wrapf(cb.writeItem(b, both.refused == nil), "write test case %q", name)), "test case %q", name)
}

// sameTestCase reports whether a test case's saved content is what's published, whenever each was changed
func sameTestCase(saved, published types.TestCase) bool {
	return sameBut(saved, published, func(c *types.TestCase) {
		c.Arn, c.Status = nil, ""
		c.LastModifiedTime, c.LastModifiedRegion = nil, nil
	})
}
