//go:build awsintegration

package connect_backup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// The items the newer types' restore tests make in the source instance, restore and delete
const (
	testMadeMetric     = seedPrefix + "restored metric"
	testMadeTestCase   = seedPrefix + "restored test case"
	testMadeExtraction = seedPrefix + "restored extraction"
)

// notAnItem is an ID no item has
const notAnItem = "00000000-0000-0000-0000-0000000000e3"

// newerItem is an item of one type a test makes from a backup file (restore --create), changes, restores in place and
// deletes. Its calls are Connect's own, so a wrong restore can't hide.
type newerItem struct {
	element ConnectElement
	name    string
	// list gives the ID of each item in the instance, by name; an item twice by one name can't be told apart
	list   func(ctx context.Context) (map[string]string, error)
	remove func(ctx context.Context, id string) error
	// file is the backup's file for the item, with that ID
	file func(id string) any
	// backup, where set, backs the item up once it's made: the restores in place are then of what it gives, not of file
	backup func(ctx context.Context, id string) (any, error)
	change func(ctx context.Context, id string) error
	// restored and changed report whether the item is as the file has it, and as change left it
	restored, changed func(ctx context.Context, id string) (bool, error)
}

// test makes the item, changes it, restores it in place and deletes it, first deleting one a stopped run left. A role
// that may not delete one makes none. Errors are reduced to Connect's code (errorCode): the logs are public.
func (item newerItem) test(t *testing.T, e *awsEnv) {
	ctx := t.Context()
	items, err := item.list(ctx)
	skipDenied(t, "listing "+string(item.element), err)
	if err != nil && featureMissing(err) {
		t.Skipf("Connect doesn't offer the source instance %s: %s", item.element, errorCode(err))
	}
	if err != nil {
		t.Fatalf("list %s: %s", item.element, errorCode(err))
	}
	skipDenied(t, "deleting "+string(item.element), item.remove(ctx, notAnItem))
	if left, ok := items[item.name]; ok {
		if err := item.remove(ctx, left); err != nil {
			t.Fatalf("delete %s %s, left by a stopped run: %s", item.element, left, errorCode(err))
		}
		item.wait(t, "the one a stopped run left to be gone", func() (bool, error) {
			items, err := item.list(ctx)
			_, there := items[item.name]
			return !there, err
		})
	}

	source := filepath.Join(t.TempDir(), "item.json")
	restore := func(id, create string) error {
		data, err := encodeBackup(item.file(id))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(source, data, 0o600); err != nil {
			t.Fatal(err)
		}
		cr := ConnectRestore{ConnectInstanceId: aws.String(e.source), Config: e.cfg, Source: source, Element: item.element,
			NewName: create, ConnectSvc: e.connect, S3Svc: e.s3}
		return cr.Restore(ctx)
	}
	id := ""
	// By name when there's no ID: a create that failed may have made it, and one whose second write failed did
	t.Cleanup(func() {
		ctx := context.Background()
		if id == "" {
			items, err := item.list(ctx)
			if err != nil {
				t.Errorf("looking for a %s the failed create made: %s", item.element, errorCode(err))
			}
			if id = items[item.name]; id == "" {
				return
			}
		}
		if err := item.remove(ctx, id); err != nil {
			t.Errorf("%s %s is left in the instance: %s", item.element, id, errorCode(err))
		}
	})
	if err := restore(notAnItem, item.name); err != nil {
		skipDenied(t, "making "+string(item.element), err)
		t.Fatalf("make %s: %s", item.element, whyRefused(err))
	}
	item.wait(t, "the one made to be listed", func() (bool, error) {
		items, err := item.list(ctx)
		id = items[item.name]
		return id != "", err
	})
	item.wait(t, "the one made to be as backed up", func() (bool, error) { return item.restored(ctx, id) })
	if item.backup != nil {
		backup, err := item.backup(ctx, id)
		if err != nil {
			t.Fatalf("back up %s %s: %s", item.element, id, errorCode(err))
		}
		item.file = func(string) any { return backup }
	}

	if err := item.change(ctx, id); err != nil {
		skipDenied(t, "changing "+string(item.element), err)
		t.Fatalf("change %s %s: %s", item.element, id, whyRefused(err))
	}
	// Without this, a change that never took would pass as restored
	item.wait(t, "the change to show", func() (bool, error) { return item.changed(ctx, id) })
	for _, when := range []string{"restored", "restored again"} {
		if err := restore(id, ""); err != nil {
			t.Fatalf("%s %s, %s in place: %s", item.element, id, when, whyRefused(err))
		}
		item.wait(t, "the item "+when+" to be as backed up", func() (bool, error) { return item.restored(ctx, id) })
	}
}

// wait looks every five seconds, for up to a minute, for ok to be true: Connect can take a while to show a change
func (item newerItem) wait(t *testing.T, what string, ok func() (bool, error)) {
	t.Helper()
	for try := range 12 {
		if try > 0 {
			time.Sleep(5 * time.Second)
		}
		done, err := ok()
		if err != nil {
			skipDenied(t, "reading "+string(item.element), err)
			t.Fatalf("%s: waiting for %s: %s", item.element, what, errorCode(err))
		}
		if done {
			return
		}
	}
	t.Fatalf("%s: waited a minute for %s", item.element, what)
}

// backedUpItem runs backup, one type's, into a folder of its own and reads the file it wrote for the item id into v
func backedUpItem(t *testing.T, e *awsEnv, element ConnectElement, id string, v any, backup func(ConnectBackup) error) error {
	t.Helper()
	files := &FileWriter{BasePath: t.TempDir()}
	if err := files.init(e.source); err != nil {
		t.Fatal("the backup's folder can't be made")
	}
	if err := backup(ConnectBackup{Svc: e.connect, ConnectInstance: types.Instance{Id: aws.String(e.source)}, TheWriter: files}); err != nil {
		return err
	}
	data, err := os.ReadFile(filepath.Join(files.path, string(element), safeFileName(id)))
	if err != nil {
		t.Fatalf("the backup has no file for %s %s", element, id)
	}
	if err := decodeBackup(data, v); err != nil {
		t.Fatalf("the backup of %s %s can't be read", element, id)
	}
	return nil
}

// whyRefused is an error's code, with the problems Connect names in a test case, whose content is this test's own
func whyRefused(err error) string {
	why := errorCode(err)
	var invalid *types.InvalidTestCaseException
	if errors.As(err, &invalid) {
		for _, p := range invalid.Problems {
			why += "; " + aws.ToString(p.Message)
		}
	}
	return why
}

// newerTypesRestored tests the restore of custom metrics, test cases and extraction definitions, each with items of its
// own. No test case is run. flow is the flow the test case would start at.
func newerTypesRestored(t *testing.T, e *awsEnv, flow string) {
	in := aws.String(e.source)
	cb := ConnectBackup{Svc: e.connect, ConnectInstance: types.Instance{Id: in}}

	const publishedSum, savedSum = "SUM(M1) / SUM(M2)", "100 * SUM(M1) / SUM(M2)"
	metric := func(id, sum string, status types.MetricStatus) types.MetricDefinition {
		return types.MetricDefinition{Id: aws.String(id), Name: aws.String(testMadeMetric), Description: aws.String(seedDescription),
			Status: status, Type: types.MetricTypeCustomerManaged, Unit: types.MetricUnitPercent,
			MetricCalculation: &types.MetricCalculation{Calculation: aws.String(sum), CalculationComponents: []types.CalculationComponent{
				{Alias: aws.String("M1"), MetricName: aws.String("CONTACTS_HANDLED")},
				{Alias: aws.String("M2"), MetricName: aws.String("CONTACTS_QUEUED")}}}}
	}
	metricIs := func(published, saved, description string) func(context.Context, string) (bool, error) {
		return func(ctx context.Context, id string) (bool, error) {
			for qualifier, want := range map[string]string{"": published, metricSaved: saved} {
				got, err := cb.metric(ctx, id+qualifier)
				if err != nil {
					return false, err
				}
				if got.MetricCalculation == nil || aws.ToString(got.MetricCalculation.Calculation) != want ||
					aws.ToString(got.Description) != description {
					return false, nil
				}
			}
			return true, nil
		}
	}
	const changedSum = "SUM(M2) / SUM(M1)"
	t.Run("edited metric made, then restored in place", func(t *testing.T) {
		newerItem{element: Metrics, name: testMadeMetric,
			list: func(ctx context.Context) (map[string]string, error) {
				ids := map[string]string{}
				err := eachPage(ctx, connect.NewListMetricsPaginator(e.connect, &connect.ListMetricsInput{InstanceId: in,
					Type: types.MetricTypeCustomerManaged, MaxResults: aws.Int32(listPage)}), func(o *connect.ListMetricsOutput) {
					for _, m := range o.MetricSummaryList {
						ids[aws.ToString(m.Name)] = aws.ToString(m.Id)
					}
				})
				return ids, err
			},
			remove: func(ctx context.Context, id string) error {
				_, err := e.connect.DeleteMetric(ctx, &connect.DeleteMetricInput{InstanceId: in, MetricId: aws.String(id)})
				return err
			},
			file: func(id string) any {
				published := metric(id, publishedSum, types.MetricStatusPublished)
				return metricBackup{MetricDefinition: metric(id, savedSum, types.MetricStatusSaved), Published: &published}
			},
			backup: func(ctx context.Context, id string) (any, error) {
				var b metricBackup
				err := backedUpItem(t, e, Metrics, id, &b, func(cb ConnectBackup) error { return cb.backupMetrics(ctx) })
				if err != nil {
					return nil, err
				}
				if b.Status != types.MetricStatusSaved || b.MetricCalculation == nil || aws.ToString(b.MetricCalculation.Calculation) != savedSum {
					t.Errorf("the backup's newest definition is %s, want the edited one, SAVED", b.Status)
				}
				if p := b.Published; p == nil || p.Status != types.MetricStatusPublished || p.MetricCalculation == nil ||
					aws.ToString(p.MetricCalculation.Calculation) != publishedSum {
					t.Errorf("the backup doesn't hold the published definition (any there: %t)", p != nil)
				}
				return b, nil
			},
			change: func(ctx context.Context, id string) error {
				for _, qualifier := range []string{"", metricSaved} {
					d := metric(id, changedSum, "")
					if _, err := e.connect.UpdateMetricContent(ctx, &connect.UpdateMetricContentInput{InstanceId: in,
						MetricId: aws.String(id + qualifier), MetricCalculation: d.MetricCalculation, Unit: d.Unit}); err != nil {
						return err
					}
					if _, err := e.connect.UpdateMetricMetadata(ctx, &connect.UpdateMetricMetadataInput{InstanceId: in,
						MetricId: aws.String(id + qualifier), Name: d.Name, Description: aws.String("changed by run " + e.run)}); err != nil {
						return err
					}
				}
				return nil
			},
			restored: metricIs(publishedSum, savedSum, seedDescription),
			changed:  metricIs(changedSum, changedSum, "changed by run "+e.run),
		}.test(t, e)
	})

	// A test case that would only end itself, from AWS's example of the testing language. step names its one step, which
	// tells one content from another.
	content := func(step string) *string {
		return aws.String(`{"Version":"2019-10-30","Metadata":{},"Observations":[{"Identifier":"` + step + `",` +
			`"Event":{"Identifier":"started","Type":"TestInitiated","Actor":"System","Properties":{}},` +
			`"Actions":[{"Identifier":"end","Type":"TestControl","Parameters":{"ActionType":"TestControl",` +
			`"Command":{"Type":"EndTest"}},"Transitions":{}}],"Transitions":{"NextObservations":[]}}]}`)
	}
	testCase := func(id, step string, status types.TestCaseStatus) types.TestCase {
		return types.TestCase{Id: aws.String(id), Name: aws.String(testMadeTestCase), Description: aws.String(seedDescription),
			Content: content(step), Status: status, EntryPoint: &types.TestCaseEntryPoint{Type: types.TestCaseEntryPointTypeChat,
				ChatEntryPointParameters: &types.ChatEntryPointParameters{FlowId: aws.String(flow)}}}
	}
	testCaseIs := func(published, saved string) func(context.Context, string) (bool, error) {
		return func(ctx context.Context, id string) (bool, error) {
			for status, step := range map[types.TestCaseStatus]string{types.TestCaseStatusPublished: published,
				types.TestCaseStatusSaved: saved} {
				got, err := e.connect.DescribeTestCase(ctx, &connect.DescribeTestCaseInput{InstanceId: in,
					TestCaseId: aws.String(id), Status: status})
				if err != nil {
					return false, err
				}
				if got.TestCase == nil || !strings.Contains(aws.ToString(got.TestCase.Content), `"`+step+`"`) {
					return false, nil
				}
			}
			return true, nil
		}
	}
	t.Run("edited test case made, then restored in place", func(t *testing.T) {
		newerItem{element: TestCases, name: testMadeTestCase,
			list: func(ctx context.Context) (map[string]string, error) {
				ids := map[string]string{}
				err := eachPage(ctx, connect.NewListTestCasesPaginator(e.connect, &connect.ListTestCasesInput{InstanceId: in,
					MaxResults: aws.Int32(listPage)}), func(o *connect.ListTestCasesOutput) {
					for _, c := range o.TestCaseSummaryList {
						ids[aws.ToString(c.Name)] = aws.ToString(c.Id)
					}
				})
				return ids, err
			},
			remove: func(ctx context.Context, id string) error {
				_, err := e.connect.DeleteTestCase(ctx, &connect.DeleteTestCaseInput{InstanceId: in, TestCaseId: aws.String(id)})
				return err
			},
			file: func(id string) any {
				published := testCase(id, "cbit published", types.TestCaseStatusPublished)
				return testCaseBackup{TestCase: testCase(id, "cbit saved", types.TestCaseStatusSaved), Published: &published}
			},
			backup: func(ctx context.Context, id string) (any, error) {
				var b testCaseBackup
				err := backedUpItem(t, e, TestCases, id, &b, func(cb ConnectBackup) error { return cb.backupTestCases(ctx) })
				if err != nil {
					return nil, err
				}
				if b.Status != types.TestCaseStatusSaved || !strings.Contains(aws.ToString(b.Content), `"cbit saved"`) {
					t.Errorf("the backup's newest content is %s, want the edited one, SAVED", b.Status)
				}
				if b.Published == nil || b.Published.Status != types.TestCaseStatusPublished ||
					!strings.Contains(aws.ToString(b.Published.Content), `"cbit published"`) {
					t.Errorf("the backup doesn't hold the published content (any there: %t)", b.Published != nil)
				}
				return b, nil
			},
			change: func(ctx context.Context, id string) error {
				for _, status := range []types.TestCaseStatus{types.TestCaseStatusPublished, types.TestCaseStatusSaved} {
					c := testCase(id, "cbit changed", status)
					if _, err := e.connect.UpdateTestCase(ctx, &connect.UpdateTestCaseInput{InstanceId: in, TestCaseId: c.Id,
						Name: c.Name, Content: c.Content, EntryPoint: c.EntryPoint, Status: status}); err != nil {
						return err
					}
				}
				return nil
			},
			restored: testCaseIs("cbit published", "cbit saved"),
			changed:  testCaseIs("cbit changed", "cbit changed"),
		}.test(t, e)
	})

	configuration := func(hint string) *types.ExtractionConfiguration {
		return &types.ExtractionConfiguration{PromptHint: aws.String(hint), NotFoundBehavior: &types.ExtractionDefinitionNotFoundBehavior{
			Behavior: types.NotFoundBehaviorTypeOmit}}
	}
	extractionIs := func(hint string) func(context.Context, string) (bool, error) {
		return func(ctx context.Context, id string) (bool, error) {
			got, err := e.connect.DescribeExtractionDefinition(ctx, &connect.DescribeExtractionDefinitionInput{InstanceId: in,
				ExtractionDefinitionId: aws.String(id)})
			if err != nil {
				return false, err
			}
			d := got.ExtractionDefinition
			return d != nil && d.ExtractionConfiguration != nil && aws.ToString(d.ExtractionConfiguration.PromptHint) == hint, nil
		}
	}
	const hint, changedHint = "The order number the customer gives", "The postcode the customer gives"
	t.Run("extraction definition made, then restored in place", func(t *testing.T) {
		newerItem{element: ExtractionDefinitions, name: testMadeExtraction,
			list: func(ctx context.Context) (map[string]string, error) {
				ids := map[string]string{}
				err := eachPage(ctx, connect.NewListExtractionDefinitionsPaginator(e.connect, &connect.ListExtractionDefinitionsInput{
					InstanceId: in, MaxResults: aws.Int32(listPage)}), func(o *connect.ListExtractionDefinitionsOutput) {
					for _, d := range o.ExtractionDefinitionSummaryList {
						ids[aws.ToString(d.Name)] = aws.ToString(d.ExtractionDefinitionId)
					}
				})
				return ids, err
			},
			remove: func(ctx context.Context, id string) error {
				_, err := e.connect.DeleteExtractionDefinition(ctx, &connect.DeleteExtractionDefinitionInput{InstanceId: in,
					ExtractionDefinitionId: aws.String(id)})
				return err
			},
			file: func(id string) any {
				return types.ExtractionDefinition{ExtractionDefinitionId: aws.String(id), Name: aws.String(testMadeExtraction),
					Display: &types.ExtractionDefinitionDisplay{Label: aws.String("cbit")}, ExtractionConfiguration: configuration(hint)}
			},
			change: func(ctx context.Context, id string) error {
				_, err := e.connect.UpdateExtractionDefinition(ctx, &connect.UpdateExtractionDefinitionInput{InstanceId: in,
					ExtractionDefinitionId: aws.String(id), Name: aws.String(testMadeExtraction),
					ExtractionConfiguration: configuration(changedHint)})
				return err
			},
			restored: extractionIs(hint),
			changed:  extractionIs(changedHint),
		}.test(t, e)
	})
}
