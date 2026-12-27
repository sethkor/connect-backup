//go:build awsintegration

package connect_backup

// Integration tests against real Amazon Connect (CONTRIBUTING.md, "Integration tests against Connect"), run by
// .github/workflows/integration-aws.yml. They need two long-lived test instances, found by their aliases, and a test
// bucket, and they run only with CB_AWS_TEST=1:
//
//   - CB_AWS_BUCKET: the bucket the backups are written to (objects there expire on their own)
//   - CB_AWS_RUN: this run's prefix in the bucket (default: local-<time>)
//   - CB_AWS_TEST_PHONE_NUMBER: 1 when the source instance has a claimed test number (claimed outside this repo,
//     never by the tests); unset, only a backup of an instance with no numbers is checked
//
// Credentials and the Region come from the usual AWS settings. One run at a time per pair of instances: the tests
// change seeded objects and put them back, and the workflow's concurrency group keeps runs apart.
//
// What's tested: the seeder fills the source instance (awsseed_test.go); a backup of it holds a file for each seeded
// object, each of the source's prompts with its description and audio (the seeded prompt's is the tone the seeder
// uploaded), and each claimed phone number with its flow
// (when CB_AWS_TEST_PHONE_NUMBER is 1); its Lambda functions name the test function the seeder associates, and its Lex
// V2 bots are the ones Connect lists, at least one (the test bot, associated outside this repo); a routing profile, a
// queue, a flow module, a user, the custom agent status and a security profile restored in place get back what the
// backup holds (the instance's own Available and Offline are left alone, and a profile restored again then matches it,
// with nothing to write); hours of operation restored in place get back the backup's description, overrides and child
// hours; the user hierarchy structure and a group restored in place get back the backup's level and group names; the
// test function, unlinked, and seedAttribute, changed, are put back by their restore, and the bots restored over
// themselves are left alone; a queue's tags are backed up, and restoring it in place puts back a changed tag and keeps
// one added since (when the test role may tag: it skips otherwise); a flow restored into the target instance under its
// own name has the source's content; an edited custom metric, an edited test case (never run) and an extraction
// definition are made by their restore, changed, restored in place and deleted (awsintegration_newer_types_test.go; each
// skips where the role is denied), and so, made by Connect's own calls and backed up first, are a workspace, which only
// the seeded user is assigned to (awsintegration_workspaces_test.go), and a data table with its values; a notification,
// for the seeded user alone, is made by its restore, changed, restored in place, deleted and made again once
// (awsintegration_notifications_test.go); a prompt restored as a copy from the backup in S3 has the backup's audio, and one
// restored over itself has nothing to write; S3 keeps an object an incomplete item would replace; and the whole backup restored into the target (seeded with the same names,
// some of its references and its agent status's description and its security profile's permissions changed and its
// queue flow, module and seeded prompt deleted) makes the prompt again with its audio, and leaves every reference naming the target's object of the same name, and nothing naming
// the source instance (https://github.com/sethkor/connect-backup/issues/128).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
)

// seedExtraOverride is an override the hours restore test adds to seedHours, for the restore to delete
const seedExtraOverride = seedPrefix + "extra override"

// The tags restore test tags seedQueue with seedTagKey, backs it up, changes that tag and adds seedExtraTagKey, then
// restores the queue: the tag gets its backed-up value back, and the extra tag stays. The test takes the extra tag off
// at its start and end, so a stopped run's is gone by the next.
const (
	seedTagKey      = "cbit-tag"
	seedTagValue    = "backed up"
	seedExtraTagKey = "cbit-extra-tag"
)

// The test instances' aliases (they're made outside this repo)
const (
	sourceAlias = "sethkor-connect-test-source"
	targetAlias = "sethkor-connect-test-target"
)

type awsEnv struct {
	cfg            aws.Config
	connect        *connect.Client
	s3             *s3.Client
	bucket, run    string
	source, target string // instance IDs
	// denied holds the common/ files (and folders) a backup couldn't write because the role is denied their call
	// (deniable)
	denied map[string]bool
}

// deniedQueueEmail is deniable's name for the queues' email addresses, which are in the queues' files
const deniedQueueEmail = "the queues' EmailAddresses"

// deniable are the calls the tests' role may be denied, and the common/ file or the folder (ending in "/") each
// writes. The integration config can name buckets, streams, keys and integrations, which the role may be kept from
// reading so the public logs can't show them; the role may not have been given the rules and evaluation forms calls
// yet (https://github.com/sethkor/connect-backup/issues/120). A backup denied one of these goes on, and the checks of
// its file or folder are skipped, saying so.
var deniable = map[string]string{
	// Task templates and views (issue 119): the role may not have been given them yet
	"connect:ListTaskTemplates": string(TaskTemplates) + "/",
	"connect:GetTaskTemplate":   string(TaskTemplates) + "/",
	"connect:ListViews":         string(Views) + "/",
	"connect:DescribeView":      string(Views) + "/",
	"connect:ListViewVersions":  string(Views) + "/",
	// Vocabularies (issue 121): the role may not have been given them yet
	"connect:SearchVocabularies":      string(Vocabularies) + "/",
	"connect:DescribeVocabulary":      string(Vocabularies) + "/",
	"connect:ListDefaultVocabularies": "common/" + string(DefaultVocabularies) + ".json",

	// Flow and module versions and aliases (issue 123): the role may not have been given them yet
	"connect:ListContactFlowAliases":        string(FlowVersions) + "/",
	"connect:ListContactFlowVersions":       string(FlowVersions) + "/",
	"connect:ListContactFlowModuleAliases":  string(FlowModuleVersions) + "/",
	"connect:ListContactFlowModuleVersions": string(FlowModuleVersions) + "/",

	"connect:ListInstanceStorageConfigs":  "common/" + string(StorageConfigs) + ".json",
	"connect:ListSecurityKeys":            "common/" + string(SecurityKeys) + ".json",
	"connect:ListIntegrationAssociations": "common/" + string(IntegrationAssociations) + ".json",
	// Global Resiliency (issue 126): the role may not have been given these. ListTrafficDistributionGroups isn't here:
	// Connect denies it to an instance without the feature, and that mustn't fail a backup
	"connect:DescribeTrafficDistributionGroup":  string(TrafficDistributionGroups) + "/",
	"connect:GetTrafficDistribution":            string(TrafficDistributionGroups) + "/",
	"connect:ListTrafficDistributionGroupUsers": string(TrafficDistributionGroups) + "/",
	"connect:GetCrossRegionRouting":             "common/" + string(CrossRegionRouting) + ".json",
	// The types of issue 127, data tables to extraction definitions: the role may not have been given these
	"connect:ListDataTables":               string(DataTables) + "/",
	"connect:DescribeDataTable":            string(DataTables) + "/",
	"connect:ListDataTableAttributes":      string(DataTables) + "/",
	"connect:ListDataTablePrimaryValues":   string(DataTables) + "/",
	"connect:ListDataTableValues":          string(DataTables) + "/",
	"connect:ListMetrics":                  string(Metrics) + "/",
	"connect:DescribeMetric":               string(Metrics) + "/",
	"connect:ListNotifications":            string(Notifications) + "/",
	"connect:DescribeNotification":         string(Notifications) + "/",
	"connect:ListWorkspaces":               string(Workspaces) + "/",
	"connect:DescribeWorkspace":            string(Workspaces) + "/",
	"connect:ListWorkspacePages":           string(Workspaces) + "/",
	"connect:ListWorkspaceMedia":           string(Workspaces) + "/",
	"connect:SearchWorkspaceAssociations":  string(Workspaces) + "/",
	"connect:ListTestCases":                string(TestCases) + "/",
	"connect:DescribeTestCase":             string(TestCases) + "/",
	"connect:ListExtractionDefinitions":    string(ExtractionDefinitions) + "/",
	"connect:DescribeExtractionDefinition": string(ExtractionDefinitions) + "/",
	// The email channel (issue 122): the role may not have been given it yet. A queue is written without its addresses
	"connect:SearchEmailAddresses":    string(EmailAddresses) + "/",
	"connect:DescribeEmailAddress":    string(EmailAddresses) + "/",
	"connect:ListQueueEmailAddresses": deniedQueueEmail,
	"connect:ListRules":               string(Rules) + "/",
	"connect:DescribeRule":            string(Rules) + "/",
	"connect:ListEvaluationForms":     string(EvaluationForms) + "/",
	"connect:DescribeEvaluationForm":  string(EvaluationForms) + "/",
}

// leafErrors flattens err's joined errors, each leaf keeping the messages wrapped around it alone
func leafErrors(err error) []error {
	if j, ok := err.(interface{ Unwrap() []error }); ok {
		var leaves []error
		for _, e := range j.Unwrap() {
			leaves = append(leaves, leafErrors(e)...)
		}
		return leaves
	}
	if u := errors.Unwrap(err); u != nil {
		if inner := leafErrors(u); len(inner) > 1 {
			return inner
		}
	}
	return []error{err}
}

// deniedFile is the common/ file or the folder err, one leaf of a backup's error, left unwritten because the role is
// denied a deniable call; "" for any other error
func deniedFile(err error) string {
	var denied *types.AccessDeniedException
	if !errors.As(err, &denied) {
		return ""
	}
	for action, file := range deniable {
		if strings.Contains(err.Error(), action+" ") {
			return file
		}
	}
	return ""
}

func newAWSEnv(t *testing.T) *awsEnv {
	t.Helper()
	if os.Getenv("CB_AWS_TEST") != "1" {
		t.Skip("CB_AWS_TEST isn't 1: no real-Connect tests")
	}
	bucket := os.Getenv("CB_AWS_BUCKET")
	if bucket == "" {
		t.Fatal("CB_AWS_BUCKET is empty")
	}
	run := os.Getenv("CB_AWS_RUN")
	if run == "" {
		run = "local-" + time.Now().UTC().Format("20060102T150405Z")
	}
	// The tool's own configuration, so its retries too: Connect throttles the tests' calls (429) for longer than the
	// SDK's default 3 attempts last
	cfg, err := LoadAWSConfig(t.Context(), "", "")
	if err != nil {
		t.Fatal(err)
	}
	e := &awsEnv{cfg: cfg, connect: connect.NewFromConfig(cfg), s3: s3.NewFromConfig(cfg), bucket: bucket, run: run,
		denied: map[string]bool{}}

	ids := map[string]string{}
	err = eachPage(t.Context(), connect.NewListInstancesPaginator(e.connect, &connect.ListInstancesInput{}),
		func(o *connect.ListInstancesOutput) {
			for _, i := range o.InstanceSummaryList {
				ids[aws.ToString(i.InstanceAlias)] = aws.ToString(i.Id)
			}
		})
	if err != nil {
		t.Fatal(err)
	}
	e.source, e.target = ids[sourceAlias], ids[targetAlias]
	if e.source == "" || e.target == "" {
		t.Fatalf("instances %s and %s: found %q and %q", sourceAlias, targetAlias, e.source, e.target)
	}
	return e
}

// backup backs instance up to <run>/<name>/ in the bucket and returns the prefix its files are under
func (e *awsEnv) backup(t *testing.T, name, instance string) string {
	t.Helper()
	dest := url.URL{Scheme: "s3", Host: e.bucket, Path: "/" + path.Join(e.run, name)}
	cb := ConnectBackup{
		Svc:             e.connect,
		TheWriter:       &S3Writer{Destination: dest, Config: e.cfg, S3Client: e.s3},
		ConnectInstance: types.Instance{Id: aws.String(instance)},
	}
	if err := cb.Backup(t.Context()); err != nil {
		var other []error
		for _, leaf := range leafErrors(err) {
			if file := deniedFile(leaf); file != "" {
				if !e.denied[file] {
					t.Logf("the role is denied the call for %s: its checks are skipped", file)
				}
				e.denied[file] = true
				continue
			}
			other = append(other, leaf)
		}
		if len(other) > 0 {
			t.Fatalf("back up %s: %v", name, errors.Join(other...))
		}
	}
	return path.Join(e.run, name, instance) + "/"
}

// checkUnseeded checks the backup under src has one file for each item of kind that listing the source gives, named by
// file, and that holds reports each file holds its item. It's for a type the tests can't seed: denied, refused or with no
// items, the rest of the check is skipped, saying so.
func checkUnseeded[S, B any](t *testing.T, e *awsEnv, src string, kind ConnectElement, listed []S, listErr error, file func(S) string, holds func(S, B) bool) {
	t.Helper()
	if e.denied[string(kind)+"/"] {
		t.Skipf("the role is denied backing up %s", kind)
	}
	refused := listErr != nil && featureMissing(listErr)
	if listErr != nil && !refused {
		t.Fatalf("list %s: %v", kind, withoutPath(listErr))
	}
	if files := e.keys(t, src+string(kind)+"/"); len(files) != len(listed) {
		t.Errorf("%d files of %s in the backup, want one for each of the instance's %d", len(files), kind, len(listed))
	}
	if refused {
		// The code alone: the logs are public
		t.Skipf("the list is %v, so only that the backup goes on and has no %s is checked", withoutPath(listErr), kind)
	}
	if len(listed) == 0 {
		t.Skipf("the source instance has no %s: only that its backup has none is checked", kind)
	}
	for i, item := range listed { // named by number: the logs are public
		var got B
		if err := decodeBackup(e.get(t, src+string(kind)+"/"+safeFileName(file(item))), &got); err != nil {
			t.Errorf("%s, item %d: %v", kind, i+1, err)
			continue
		}
		if !holds(item, got) {
			t.Errorf("%s, item %d: the file doesn't hold the whole of it", kind, i+1)
		}
	}
}

// keys lists the object keys under prefix, without it
func (e *awsEnv) keys(t *testing.T, prefix string) []string {
	t.Helper()
	var keys []string
	p := s3.NewListObjectsV2Paginator(e.s3, &s3.ListObjectsV2Input{Bucket: aws.String(e.bucket), Prefix: aws.String(prefix)})
	for p.HasMorePages() {
		page, err := p.NextPage(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for _, o := range page.Contents {
			keys = append(keys, strings.TrimPrefix(aws.ToString(o.Key), prefix))
		}
	}
	return keys
}

func (e *awsEnv) get(t *testing.T, key string) []byte {
	t.Helper()
	out, err := e.s3.GetObject(t.Context(), &s3.GetObjectInput{Bucket: aws.String(e.bucket), Key: aws.String(key)})
	if err != nil {
		if strings.Contains(key, string(PhoneNumbers)+"/") {
			// Named for the number, which the log never names
			t.Fatalf("get a phone number file: %v", err)
		}
		if strings.Contains(key, string(EmailAddresses)+"/") {
			t.Fatalf("get an email address file: %v", err) // named for the address, which the log never names
		}
		t.Fatalf("get %s: %v", key, err)
	}
	defer func() { _ = out.Body.Close() }()
	data, err := io.ReadAll(out.Body)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// copyWithout copies the backup under prefix to dest, leaving out each of without (a backup folder ending in "/", or a
// file), and returns dest. Each copy keeps the content type and the SHA-256 checksum the backup gave the object, which
// a prompt's audio has: Connect reads the copy as it would the backup's own.
func (e *awsEnv) copyWithout(t *testing.T, prefix, dest string, without ...string) string {
	t.Helper()
	for _, k := range e.keys(t, prefix) {
		if slices.ContainsFunc(without, func(w string) bool { return strings.HasPrefix(k, w) }) {
			continue
		}
		if err := e.copyObject(t.Context(), prefix+k, dest+k); err != nil {
			if strings.HasPrefix(k, string(PhoneNumbers)+"/") {
				// Named for the number, which the log never names
				t.Fatalf("copy a phone number file to %s: %v", dest, err)
			}
			if strings.HasPrefix(k, string(EmailAddresses)+"/") {
				t.Fatalf("copy an email address file to %s: %v", dest, err)
			}
			t.Fatalf("copy %s to %s: %v", k, dest, err)
		}
	}
	// The copy's manifest lists only what's in it, or a restore of the copy is refused for the files it lacks
	var m manifest
	if err := json.Unmarshal(e.get(t, prefix+manifestFile), &m); err != nil {
		t.Fatalf("the manifest of %s: %v", prefix, err)
	}
	for kind, in := range m.Types {
		folder := string(kind)
		if _, ok := backupRefFields[kind]; !ok {
			folder = common
		}
		in.Objects = slices.DeleteFunc(in.Objects, func(o manifestObject) bool {
			return o.File != "" && slices.ContainsFunc(without, func(w string) bool {
				return strings.HasPrefix(folder+"/"+o.File, w)
			})
		})
	}
	data, err := encodeBackup(m)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.s3.PutObject(t.Context(), &s3.PutObjectInput{Bucket: aws.String(e.bucket),
		Key: aws.String(dest + manifestFile), Body: bytes.NewReader(data), ContentType: aws.String("application/json")}); err != nil {
		t.Fatalf("put the copy's manifest: %v", err)
	}
	return dest
}

// copyObject copies the bucket's object from to the key to, with its content type and SHA-256 checksum, if it has one
func (e *awsEnv) copyObject(ctx context.Context, from, to string) error {
	out, err := e.s3.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(e.bucket), Key: aws.String(from),
		ChecksumMode: s3types.ChecksumModeEnabled})
	if err != nil {
		return err
	}
	defer func() { _ = out.Body.Close() }()
	data, err := io.ReadAll(out.Body)
	if err != nil {
		return err
	}
	_, err = e.s3.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(e.bucket), Key: aws.String(to),
		Body: bytes.NewReader(data), ContentType: out.ContentType, ChecksumSHA256: out.ChecksumSHA256})
	return err
}

// skipDenied skips the test when err is Connect denying the role a call (AccessDeniedException) that what needs. It
// doesn't log the error itself: its message holds the role's ARN, which stays out of the public log.
func skipDenied(t *testing.T, what string, err error) {
	t.Helper()
	var denied *types.AccessDeniedException
	if errors.As(err, &denied) {
		t.Skipf("the test role is denied a call %s needs (AccessDeniedException)", what)
	}
}

func (e *awsEnv) restore(t *testing.T, instance string, element ConnectElement, key, newName string) {
	t.Helper()
	if err := e.tryRestore(t.Context(), instance, element, key, newName); err != nil {
		if element == PhoneNumbers {
			// The key is named for the number, which the log never names
			t.Fatalf("restore %s: %v", element, err)
		}
		t.Fatalf("restore %s %s: %v", element, key, err)
	}
}

// tryRestore restores the bucket's key as restore does, and returns the error
func (e *awsEnv) tryRestore(ctx context.Context, instance string, element ConnectElement, key, newName string) error {
	cr := ConnectRestore{
		ConnectInstanceId: aws.String(instance), Config: e.cfg, Source: "s3://" + e.bucket + "/" + key,
		Element: element, NewName: newName, ConnectSvc: e.connect, S3Svc: e.s3,
	}
	return cr.Restore(ctx)
}

// errorCode is an AWS error's code, for an error whose text could hold what the public log mustn't
func errorCode(err error) string {
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		return apiErr.ErrorCode()
	}
	var unread *smithy.DeserializationError
	if errors.As(err, &unread) {
		return "Connect's answer couldn't be read: " + maskValues(fmt.Sprint(unread.Err))
	}
	return "not an API error"
}

// valueWord is a word that could be a value from an answer: one with a digit, or any of the marks an ARN or a time has
var valueWord = regexp.MustCompile(`\S*[0-9:/@_][^\s]*`)

// maskValues keeps the shape of each valueWord of text alone: 9 for a digit and x for a letter
func maskValues(text string) string {
	return valueWord.ReplaceAllStringFunc(text, func(word string) string {
		return strings.Map(func(r rune) rune {
			switch {
			case unicode.IsDigit(r):
				return '9'
			case unicode.IsLetter(r):
				return 'x'
			}
			return r
		}, word)
	})
}

// seedTablePrefix starts the name of a data table a test made
const seedTablePrefix = seedPrefix + "table "

// deleteTestTables deletes the source instance's data tables whose names start with prefix, the tests' own
func deleteTestTables(ctx context.Context, e *awsEnv, prefix string) error {
	in := aws.String(e.source)
	tables, err := allPages(ctx, connect.NewListDataTablesPaginator(e.connect, &connect.ListDataTablesInput{InstanceId: in,
		MaxResults: aws.Int32(listPage)}), func(o *connect.ListDataTablesOutput) []types.DataTableSummary { return o.DataTableSummaryList })
	if err != nil {
		return err
	}
	var errs []error
	for _, s := range tables {
		if strings.HasPrefix(aws.ToString(s.Name), prefix) {
			_, err := e.connect.DeleteDataTable(ctx, &connect.DeleteDataTableInput{InstanceId: in, DataTableId: s.Id})
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// recordShape is a record's primary values as Connect gives them, for the log
func recordShape(primary []types.PrimaryValueResponse) string {
	if primary == nil {
		return "no primary values (null)"
	}
	parts := []string{fmt.Sprintf("%d primary values", len(primary))}
	for _, p := range primary {
		if p.Value == nil {
			parts = append(parts, fmt.Sprintf("%q is null", aws.ToString(p.AttributeName)))
			continue
		}
		parts = append(parts, fmt.Sprintf("%q is %q", aws.ToString(p.AttributeName), *p.Value))
	}
	return strings.Join(parts, ", ")
}

// checkDataTableRestore makes a data table by restoring it under a new name with its values, backs it up, changes its
// description and a value, and restores it in place: without its values, which must leave the changed one, then with them
func checkDataTableRestore(ctx context.Context, t *testing.T, e *awsEnv) {
	// A role that may not delete one makes none
	_, err := e.connect.DeleteDataTable(ctx, &connect.DeleteDataTableInput{InstanceId: aws.String(e.source), DataTableId: aws.String(notAnItem)})
	skipDenied(t, "deleting a data table", err)
	if err := deleteTestTables(ctx, e, seedTablePrefix); err != nil {
		if featureMissing(err) {
			t.Skipf("the source instance hasn't data tables (%s)", errorCode(err))
		}
		skipDenied(t, "restoring a data table", err)
		t.Fatalf("deleting the data tables a stopped run left: %s", errorCode(err))
	}
	in, name := aws.String(e.source), seedTablePrefix+e.run
	restore := func(source, create string, values bool) error {
		cr := ConnectRestore{ConnectInstanceId: in, Config: e.cfg, Source: source, Element: DataTables, NewName: create,
			ConnectSvc: e.connect, S3Svc: e.s3, RestoreDataTableValues: values}
		return cr.Restore(ctx)
	}
	record := func(site string) []types.PrimaryValueResponse {
		return []types.PrimaryValueResponse{{AttributeName: aws.String("site"), Value: aws.String(site)}}
	}
	text := types.DataTableAttributeValueTypeText
	want := dataTableBackup{
		DataTable: types.DataTable{Id: aws.String("00000000-0000-0000-0000-0000000001a1"), Name: aws.String(name),
			Description: aws.String("made by run " + e.run), TimeZone: aws.String("UTC"), Status: types.DataTableStatusPublished,
			ValueLockLevel: types.DataTableLockLevelValue},
		Attributes: []types.DataTableAttribute{{Name: aws.String("open"), ValueType: text, Validation: &types.Validation{MaxLength: 20}},
			{Name: aws.String("site"), ValueType: text, Primary: true}},
		PrimaryValues: []types.RecordPrimaryValue{},
		Values: []types.DataTableValueSummary{{AttributeName: aws.String("open"), Value: aws.String("no")},
			{AttributeName: aws.String("open"), Value: aws.String("yes"), PrimaryValues: record("north"), RecordId: aws.String("north")},
			{AttributeName: aws.String("open"), Value: aws.String("no"), PrimaryValues: record("south"), RecordId: aws.String("south")}},
	}
	source := filepath.Join(t.TempDir(), "table.json")
	data, err := encodeBackup(want)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, data, 0o600); err != nil {
		t.Fatal(err)
	}
	// Even a create that failed may have made it
	t.Cleanup(func() {
		if err := deleteTestTables(context.Background(), e, name); err != nil {
			t.Errorf("data table %q may be left in the instance: %s", name, errorCode(err))
		}
	})
	if err := restore(source, name, true); err != nil {
		skipDenied(t, "restoring a data table", err)
		t.Fatalf("making the data table: %s", whyRefused(err)) // the logs are public, and a message can hold an ARN
	}

	// The table as Connect has it, once ok says it shows what was last written
	backedUp := func(what string, ok func(dataTableBackup) bool) dataTableBackup {
		t.Helper()
		var last dataTableBackup
		for range 12 {
			tables, err := allPages(ctx, connect.NewListDataTablesPaginator(e.connect, &connect.ListDataTablesInput{InstanceId: in,
				MaxResults: aws.Int32(listPage)}), func(o *connect.ListDataTablesOutput) []types.DataTableSummary { return o.DataTableSummaryList })
			if err != nil {
				t.Fatalf("listing the data tables: %s", errorCode(err))
			}
			for _, s := range tables {
				if aws.ToString(s.Name) != name {
					continue
				}
				base := t.TempDir()
				cb := ConnectBackup{Svc: e.connect, TheWriter: &FileWriter{BasePath: base}, ConnectInstance: types.Instance{Id: in}}
				if err := cb.prepare(e.source); err != nil {
					t.Fatal(err)
				}
				if err := cb.backupDataTable(ctx, s); err != nil {
					skipDenied(t, "backing up a data table", err)
					t.Fatalf("backing up the data table: %s", errorCode(err))
				}
				source = filepath.Join(base, e.source, string(DataTables), safeFileName(name))
				data, err := os.ReadFile(source)
				if err != nil {
					t.Fatal(err)
				}
				var b dataTableBackup
				decode(t, data, &b)
				if ok(b) {
					return b
				}
				last = b
			}
			time.Sleep(5 * time.Second)
		}
		// All of it is this test's own, but for the records' IDs
		for _, r := range last.PrimaryValues {
			t.Logf("record %q: %s", maskValues(aws.ToString(r.RecordId)), recordShape(r.PrimaryValues))
		}
		for _, v := range last.Values {
			t.Logf("value of %q: %q (%s), record %q: %s", aws.ToString(v.AttributeName), aws.ToString(v.Value), v.ValueType,
				maskValues(aws.ToString(v.RecordId)), recordShape(v.PrimaryValues))
		}
		t.Fatalf("the data table doesn't show %s after a minute: %d attributes, %d records and %d values", what,
			len(last.Attributes), len(last.PrimaryValues), len(last.Values))
		return dataTableBackup{}
	}
	defaultOf := func(b dataTableBackup) string {
		for _, v := range b.Values {
			if aws.ToString(v.AttributeName) == "open" && len(v.PrimaryValues) == 0 {
				return aws.ToString(v.Value)
			}
		}
		return ""
	}
	made := backedUp("its values, a default and two records' ones", func(b dataTableBackup) bool {
		keys := 0 // the defaults' record has none
		for _, r := range b.PrimaryValues {
			keys += len(r.PrimaryValues)
		}
		return defaultOf(b) == "no" && keys == 2 && len(b.Values) == 3
	})
	backup := source // each look at the table writes its own file: this one is the backup

	if _, err := e.connect.UpdateDataTableMetadata(ctx, &connect.UpdateDataTableMetadataInput{InstanceId: in, DataTableId: made.Id,
		Name: made.Name, Description: aws.String("changed by run " + e.run), TimeZone: made.TimeZone,
		ValueLockLevel: made.ValueLockLevel}); err != nil {
		skipDenied(t, "changing a data table", err)
		t.Fatalf("changing the data table: %s", errorCode(err))
	}
	change := types.DataTableValue{AttributeName: aws.String("open"), Value: aws.String("changed")}
	for _, v := range made.Values {
		if aws.ToString(v.AttributeName) == "open" && len(v.PrimaryValues) == 0 {
			change.LockVersion = v.LockVersion
		}
	}
	out, err := e.connect.BatchUpdateDataTableValue(ctx, &connect.BatchUpdateDataTableValueInput{InstanceId: in, DataTableId: made.Id,
		Values: []types.DataTableValue{change}})
	if err != nil {
		skipDenied(t, "changing a data table's values", err)
		t.Fatalf("changing a value: %s", errorCode(err))
	}
	if len(out.Failed) > 0 {
		t.Fatalf("changing a value: refused: %s", aws.ToString(out.Failed[0].Message)) // the test's own value
	}
	backedUp("its changes", func(b dataTableBackup) bool {
		return defaultOf(b) == "changed" && aws.ToString(b.Description) == "changed by run "+e.run
	})

	if err := restore(backup, "", false); err != nil {
		t.Fatalf("restoring the data table in place: %s", whyRefused(err))
	}
	restored := func(b dataTableBackup) bool { return aws.ToString(b.Description) == "made by run "+e.run }
	if got := defaultOf(backedUp("its description restored", restored)); got != "changed" {
		t.Errorf("the default is %q after a restore without the values, want it left", got)
	}
	if err := restore(backup, "", true); err != nil {
		t.Fatalf("restoring the data table's values: %s", whyRefused(err))
	}
	backedUp("its value restored", func(b dataTableBackup) bool { return defaultOf(b) == "no" })
}

// testEmailPrefix and testEmailDisplayName mark an email address a test made
const (
	testEmailPrefix      = "restore-"
	testEmailDisplayName = "Made by a restore"
)

// madeByEmailTest reports whether a test made the email address a, going by both marks
func madeByEmailTest(a types.EmailAddressMetadata) bool {
	return strings.HasPrefix(aws.ToString(a.EmailAddress), testEmailPrefix) && aws.ToString(a.DisplayName) == testEmailDisplayName
}

func deleteEmailAddress(ctx context.Context, svc *connect.Client, in, id *string) error {
	_, err := svc.DeleteEmailAddress(ctx, &connect.DeleteEmailAddressInput{InstanceId: in, EmailAddressId: id})
	return err
}

// emailRecorder is Connect, keeping the ID of the email address a restore makes, and whether it asked for one
type emailRecorder struct {
	ConnectAPI
	asked bool
	id    *string
}

func (r *emailRecorder) CreateEmailAddress(ctx context.Context, in *connect.CreateEmailAddressInput, opts ...func(*connect.Options)) (*connect.CreateEmailAddressOutput, error) {
	r.asked = true
	out, err := r.ConnectAPI.CreateEmailAddress(ctx, in, opts...)
	if err == nil {
		r.id = out.EmailAddressId
	}
	return out, err
}

func TestAWSIntegration(t *testing.T) {
	e := newAWSEnv(t)
	ctx := t.Context()

	s, err := seedInstance(ctx, e.connect, e.source)
	if err != nil {
		t.Fatal(err)
	}
	vocabularyErr := s.seedVocabularyIn(ctx, e.connect, aws.String(e.source))
	promptErr := s.seedPromptIn(ctx, e.connect, e.s3, aws.String(e.source), e.bucket, path.Join(e.run, "seed", "prompt.wav"))
	src := e.backup(t, "source", e.source)

	t.Run("backup holds every seeded object", func(t *testing.T) {
		keys := e.keys(t, src)
		want := []string{
			"common/instance.json", "common/attributes.json", "common/user-hierarchy-structures.json",
			"common/lambdas.json", "common/lex-v2-bots.json",
			"common/instance-storage-configs.json", "common/approved-origins.json", "common/security-keys.json",
			"common/integration-associations.json", "common/attached-files-configurations.json",
			// Not common/authentication-profiles.json: Connect turns the feature on per account, and the test
			// account's isn't, so it's skipped there (checked below when it's written)
			"quick-connects/" + safeFileName(seedQuickConnect), "quick-connects/" + safeFileName(seedUserQC),
			"quick-connects/" + safeFileName(seedTransferQC), "flows/" + safeFileName(seedTransferFlow),
			"flows/" + safeFileName(seedPlainFlow), "flows/" + safeFileName(seedQueueFlow),
			"flows-module/" + safeFileName(seedModule),
			"hours-of-operation/" + safeFileName(seedHours), "hours-of-operation/" + safeFileName(seedChildHours),
			"queues/" + safeFileName(seedQueue), "queues/" + safeFileName(seedOddQueue),
			"routing-profiles/" + safeFileName(seedRoutingProfile),
			"routing-profile-queues/" + safeFileName(s.routingProfileID),
			"users/" + safeFileName(seedUser),
			"security-profiles/" + safeFileName(seedSecProfile),
			"agent-statuses/" + safeFileName(seedAgentStatus),
			"predefined-attributes/" + safeFileName(seedPredefined),
			"routing-profile-manual-assignment-queues/" + safeFileName(s.routingProfileID),
		}
		for _, g := range seedGroups {
			want = append(want, "user-hierarchy-groups/"+safeFileName(g))
		}
		// Only the missing keys are logged: the rest name every object, users/ with usernames, in the public log
		for _, k := range want {
			if e.denied[k] {
				continue
			}
			if !slices.Contains(keys, k) {
				t.Errorf("no %s in the backup", k)
			}
		}

		// get stops the test on a missing key, which is reported above
		if key := "security-profiles/" + safeFileName(seedSecProfile); slices.Contains(keys, key) {
			var profile securityProfileBackup
			if err := decodeBackup(e.get(t, src+key), &profile); err != nil {
				t.Errorf("security profile: %v", err)
			}
			for _, p := range seedSecPermissions {
				if !slices.Contains(profile.Permissions, p) {
					t.Errorf("security profile's permissions %q have no %s", profile.Permissions, p)
				}
			}
		}

		// Proficiency routing (https://github.com/sethkor/connect-backup/issues/118): the predefined attribute's values,
		// the user's proficiency, and the routing profile's agent availability timer and manual assignment queue
		if key := "predefined-attributes/" + safeFileName(seedPredefined); slices.Contains(keys, key) {
			var a predefinedAttributeBackup
			if err := decodeBackup(e.get(t, src+key), &a); err != nil {
				t.Errorf("predefined attribute: %v", err)
			} else if a.Values == nil || !slices.Equal(slices.Sorted(slices.Values(a.Values.StringList)),
				slices.Sorted(slices.Values(seedPredefinedValues))) {
				t.Errorf("predefined attribute's values: %+v, want %q", a.Values, seedPredefinedValues)
			}
		}
		if key := "users/" + safeFileName(seedUser); slices.Contains(keys, key) {
			var u userBackup
			if err := decodeBackup(e.get(t, src+key), &u); err != nil {
				t.Errorf("user: %v", err)
			} else if !slices.ContainsFunc(u.Proficiencies, func(p types.UserProficiency) bool {
				return aws.ToString(p.AttributeName) == seedPredefined &&
					aws.ToString(p.AttributeValue) == seedProficiencyValue && aws.ToFloat32(p.Level) == seedProficiencyLevel
			}) {
				t.Errorf("user's proficiencies %+v have no %s %s at level %v", u.Proficiencies, seedPredefined,
					seedProficiencyValue, seedProficiencyLevel)
			}
		}
		if key := "routing-profiles/" + safeFileName(seedRoutingProfile); slices.Contains(keys, key) {
			var p types.RoutingProfile
			if err := decodeBackup(e.get(t, src+key), &p); err != nil {
				t.Errorf("routing profile: %v", err)
			} else if p.AgentAvailabilityTimer != seedAvailabilityTimer {
				t.Errorf("routing profile's agent availability timer is %q, want %q", p.AgentAvailabilityTimer,
					seedAvailabilityTimer)
			}
		}
		if key := "routing-profile-manual-assignment-queues/" + safeFileName(s.routingProfileID); slices.Contains(keys, key) {
			var qs []types.RoutingProfileManualAssignmentQueueConfigSummary
			if err := decodeBackup(e.get(t, src+key), &qs); err != nil {
				t.Errorf("manual assignment queues: %v", err)
			} else if !slices.ContainsFunc(qs, func(q types.RoutingProfileManualAssignmentQueueConfigSummary) bool {
				return aws.ToString(q.QueueName) == seedQueue && q.Channel == seedManualChannel
			}) {
				t.Errorf("routing profile's manual assignment queues have no %q for %s", seedQueue, seedManualChannel)
			}
		}

		// Rules and evaluation forms (https://github.com/sethkor/connect-backup/issues/120): the seeded rule, with its
		// event source, its conditions naming the seeded queue and its action, and the seeded form's active version
		// with its section and question
		switch key := string(Rules) + "/" + safeFileName(seedRule); {
		case s.ruleSkipped != "":
			t.Logf("the rule couldn't be seeded, so it isn't checked: %s", s.ruleSkipped)
		case e.denied[string(Rules)+"/"]:
		case !slices.Contains(keys, key):
			t.Errorf("no %s in the backup", key)
		default:
			var r types.Rule
			if err := decodeBackup(e.get(t, src+key), &r); err != nil {
				t.Errorf("rule: %v", err)
			} else if r.TriggerEventSource == nil || r.TriggerEventSource.EventSourceName != seedRuleEvent ||
				!strings.Contains(aws.ToString(r.Function), s.queueIDs[seedQueue]) || len(r.Actions) != 1 ||
				r.Actions[0].ActionType != types.ActionTypeAssignContactCategory {
				// Only what's checked: the rest holds ARNs and who changed it
				var event types.EventSourceName
				if r.TriggerEventSource != nil {
					event = r.TriggerEventSource.EventSourceName
				}
				t.Errorf("rule: event source %q, %d actions, conditions naming the seeded queue: %v; want %q, one %s action",
					event, len(r.Actions), strings.Contains(aws.ToString(r.Function), s.queueIDs[seedQueue]),
					seedRuleEvent, types.ActionTypeAssignContactCategory)
			}
		}
		switch key := string(EvaluationForms) + "/" + safeFileName(s.evaluationFormID); {
		case s.formSkipped != "":
			t.Logf("the evaluation form couldn't be seeded, so it isn't checked: %s", s.formSkipped)
		case e.denied[string(EvaluationForms)+"/"]:
		case !slices.Contains(keys, key):
			t.Errorf("no %s in the backup", key)
		default:
			var f types.EvaluationForm
			if err := decodeBackup(e.get(t, src+key), &f); err != nil {
				t.Errorf("evaluation form: %v", err)
			} else if aws.ToString(f.Title) != seedEvaluationForm || f.Status != types.EvaluationFormVersionStatusActive ||
				!seededFormItems(f.Items) {
				// Only what's checked: the rest holds ARNs and who changed it
				t.Errorf("evaluation form: title %q, status %q, seeded items %v; want %q, %q, true", aws.ToString(f.Title),
					f.Status, seededFormItems(f.Items), seedEvaluationForm, types.EvaluationFormVersionStatusActive)
			}
		}

		// Every agent status is backed up, the instance's own Available (ROUTABLE) and Offline (OFFLINE) as well as the
		// seeded custom one, each with its Type, which a restore needs to skip the ones it can't create
		statusTypes := map[types.AgentStatusType]int{}
		for _, key := range keys {
			if !strings.HasPrefix(key, "agent-statuses/") {
				continue
			}
			var status types.AgentStatus
			if err := decodeBackup(e.get(t, src+key), &status); err != nil {
				t.Errorf("agent status: %v", err)
				continue
			}
			statusTypes[status.Type]++
			if aws.ToString(status.Name) == seedAgentStatus &&
				(status.Type != types.AgentStatusTypeCustom || aws.ToString(status.Description) != seedDescription ||
					status.State != types.AgentStatusStateEnabled) {
				t.Errorf("agent status %q: type %s, state %s, description %q, want CUSTOM, ENABLED and the seeded one",
					seedAgentStatus, status.Type, status.State, aws.ToString(status.Description))
			}
		}
		for _, kind := range []types.AgentStatusType{types.AgentStatusTypeRoutable, types.AgentStatusTypeOffline} {
			if statusTypes[kind] == 0 {
				t.Errorf("no %s agent status in the backup: %v", kind, statusTypes)
			}
		}

		// Each quick connect holds its destination, and the queue holds all three
		for name, check := range map[string]func(*types.QuickConnectConfig) bool{
			seedQuickConnect: func(c *types.QuickConnectConfig) bool {
				return c.QuickConnectType == types.QuickConnectTypeQueue && c.QueueConfig != nil &&
					aws.ToString(c.QueueConfig.QueueId) == s.queueIDs[seedQueue] && aws.ToString(c.QueueConfig.ContactFlowId) != ""
			},
			seedUserQC: func(c *types.QuickConnectConfig) bool {
				return c.QuickConnectType == types.QuickConnectTypeUser && c.UserConfig != nil &&
					aws.ToString(c.UserConfig.UserId) == s.userID && aws.ToString(c.UserConfig.ContactFlowId) != ""
			},
		} {
			key := "quick-connects/" + safeFileName(name)
			if !slices.Contains(keys, key) {
				continue
			}
			var qc types.QuickConnect
			if err := decodeBackup(e.get(t, src+key), &qc); err != nil {
				t.Errorf("quick connect %q: %v", name, err)
				continue
			}
			if qc.QuickConnectConfig == nil || !check(qc.QuickConnectConfig) {
				t.Errorf("quick connect %q: the backup doesn't hold its seeded destination and flow", name)
			}
		}
		// The hours hold their override and their child hours
		if key := "hours-of-operation/" + safeFileName(seedHours); slices.Contains(keys, key) {
			var hours hoursBackup
			if err := decodeBackup(e.get(t, src+key), &hours); err != nil {
				t.Errorf("hours: %v", err)
			}
			if !slices.ContainsFunc(hours.Overrides, func(o types.HoursOfOperationOverride) bool {
				return aws.ToString(o.Name) == seedOverride && len(o.Config) > 0
			}) {
				t.Errorf("hours %q have no override %q with its config", seedHours, seedOverride)
			}
			if !slices.ContainsFunc(hours.ChildHours, func(c types.HoursOfOperationsIdentifier) bool {
				return aws.ToString(c.Name) == seedChildHours
			}) {
				t.Errorf("hours %q have no child hours %q", seedHours, seedChildHours)
			}
		}
		if key := "queues/" + safeFileName(seedOddQueue); slices.Contains(keys, key) {
			var queue queueBackup
			if err := decodeBackup(e.get(t, src+key), &queue); err != nil {
				t.Errorf("queue: %v", err)
			} else {
				var names []string
				for _, q := range queue.QuickConnects {
					names = append(names, aws.ToString(q.Name))
				}
				for _, n := range []string{seedQuickConnect, seedUserQC, seedTransferQC} {
					if !slices.Contains(names, n) {
						t.Errorf("queue %q's quick connects %q have no %q", seedOddQueue, names, n)
					}
				}
			}
		}

		// The integration config files decode as what restore reads, and the approved origins are the ones Connect
		// lists (the test instances' are made outside this repo, so the backup is compared with Connect's own list)
		for key, into := range map[string]any{
			"common/instance-storage-configs.json":      &[]storageConfigsBackup{},
			"common/security-keys.json":                 &[]types.SecurityKey{},
			"common/integration-associations.json":      &[]integrationAssociationBackup{},
			"common/authentication-profiles.json":       &[]types.AuthenticationProfile{},
			"common/attached-files-configurations.json": &[]types.AttachedFilesConfigurationSummary{},
		} {
			if slices.Contains(keys, key) {
				if err := decodeBackup(e.get(t, src+key), into); err != nil {
					t.Errorf("%s: %v", key, err)
				}
			}
		}
		if key := "common/approved-origins.json"; slices.Contains(keys, key) {
			var origins approvedOrigins
			if err := decodeBackup(e.get(t, src+key), &origins); err != nil {
				t.Errorf("approved origins: %v", err)
			}
			var listed []string
			err := eachPage(ctx, connect.NewListApprovedOriginsPaginator(e.connect, &connect.ListApprovedOriginsInput{
				InstanceId: aws.String(e.source),
			}), func(o *connect.ListApprovedOriginsOutput) { listed = append(listed, o.Origins...) })
			if err != nil {
				t.Fatal(err)
			}
			slices.Sort(listed)
			slices.Sort(origins)
			if !slices.Equal([]string(origins), listed) {
				t.Errorf("%s holds %d origins, Connect lists %d", key, len(origins), len(listed))
			}
		}

		if key := "common/lambdas.json"; slices.Contains(keys, key) {
			var functions lambdaStrings
			if err := decodeBackup(e.get(t, src+key), &functions); err != nil {
				t.Errorf("Lambda functions: %v", err)
			}
			// The ARNs hold the account ID, which the workflow masks; the function's name is enough to say which
			if !slices.Contains(functions, s.functionARN) {
				t.Errorf("%s has %d functions, none of them %s", key, len(functions), seedFunction)
			}
		}

		// The test bot's association is made outside this repo, so the backup is compared with what Connect lists
		if key := "common/lex-v2-bots.json"; slices.Contains(keys, key) {
			var bots []types.LexV2Bot
			if err := decodeBackup(e.get(t, src+key), &bots); err != nil {
				t.Errorf("Lex V2 bots: %v", err)
			}
			var listed []types.LexV2Bot
			err := eachPage(ctx, connect.NewListBotsPaginator(e.connect, &connect.ListBotsInput{
				InstanceId: aws.String(e.source), LexVersion: types.LexVersionV2,
			}), func(o *connect.ListBotsOutput) {
				for _, b := range o.LexBots {
					if b.LexV2Bot != nil {
						listed = append(listed, *b.LexV2Bot)
					}
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			alias := func(b types.LexV2Bot) string { return aws.ToString(b.AliasArn) }
			got, want := slices.Sorted(slices.Values(mapSlice(bots, alias))), slices.Sorted(slices.Values(mapSlice(listed, alias)))
			if len(want) == 0 {
				t.Errorf("the source instance has no Lex V2 bot: the test bot's association, made outside this repo, is missing")
			}
			if !slices.Equal(got, want) {
				t.Errorf("%s has %d bot aliases, Connect lists %d, or they differ", key, len(got), len(want))
			}
		}

		for file, names := range map[string][]string{
			"common/user-hierarchy-structures.json": seedLevels,
		} {
			data := e.get(t, src+file)
			for _, n := range names {
				if !bytes.Contains(data, []byte(n)) {
					t.Errorf("%s doesn't name %q", file, n)
				}
			}
		}
	})

	// Flow and flow module versions and aliases (https://github.com/sethkor/connect-backup/issues/123)
	t.Run("flow versions and aliases backed up", func(t *testing.T) {
		if err := s.unseeded[seedStepFlowVersions]; err != nil || e.denied[string(FlowVersions)+"/"] {
			t.Skipf("the role is denied seeding or backing up flow versions and aliases (seeding: %v)", err)
		}
		var b flowVersionsBackup
		decode(t, e.get(t, src+"flow-versions/"+safeFileName(seedVersionedFlow)), &b)
		if len(b.Aliases) != 1 || aws.ToString(b.Aliases[0].AliasName) != seedFlowAlias ||
			aws.ToInt64(b.Aliases[0].Version) != 1 || aws.ToString(b.Aliases[0].AliasDescription) != seedDescription {
			t.Errorf("aliases: %s, want %s at version 1", dump(reflect.ValueOf(b.Aliases)), seedFlowAlias)
		}
		if len(b.Versions) != 1 || aws.ToInt64(b.Versions[0].Version) != 1 {
			t.Fatalf("versions: %s, want version 1", dump(reflect.ValueOf(b.Versions)))
		}
		if got, want := contentLogic(t, aws.ToString(b.Versions[0].Content)), contentLogic(t, plainFlowContent); !reflect.DeepEqual(got, want) {
			t.Errorf("version 1's logic: %v, want %v", got, want)
		}
		// The flow's own file holds its current content, not the version's
		if got, want := flowLogic(t, e.get(t, src+"flows/"+safeFileName(seedVersionedFlow))), contentLogic(t, latestFlowContent); !reflect.DeepEqual(got, want) {
			t.Errorf("the flow's current logic: %v, want %v", got, want)
		}

		checkVersionNumbersStillNeeded(ctx, t, e.connect, e.source, b.Id)

		// Every version, of this flow alone
		dest := url.URL{Scheme: "s3", Host: e.bucket, Path: "/" + path.Join(e.run, "versions")}
		cb := ConnectBackup{Svc: e.connect, TheWriter: &S3Writer{Destination: dest, Config: e.cfg, S3Client: e.s3},
			ConnectInstance: types.Instance{Id: aws.String(e.source)}, AllVersions: true}
		if err := cb.BackupFlowByName(ctx, seedVersionedFlow); err != nil {
			if isAccessDenied(err) {
				t.Skip("the role is denied listing flow versions, so the backup of every version isn't checked")
			}
			t.Fatal(err)
		}
		var all flowVersionsBackup
		decode(t, e.get(t, path.Join(e.run, "versions", e.source, "flow-versions", safeFileName(seedVersionedFlow))), &all)
		if len(all.Versions) < 1 || aws.ToInt64(all.Versions[0].Version) != 1 {
			t.Errorf("a backup of every version holds %d versions, want version 1 at least", len(all.Versions))
		}
	})
	t.Run("flow module versions and aliases backed up", func(t *testing.T) {
		if err := s.unseeded[seedStepModuleVersions]; err != nil || e.denied[string(FlowModuleVersions)+"/"] {
			t.Skipf("the role is denied seeding or backing up flow module versions and aliases (seeding: %v)", err)
		}
		var b flowModuleVersionsBackup
		decode(t, e.get(t, src+"flow-module-versions/"+safeFileName(seedModule)), &b)
		if len(b.Aliases) != 1 || aws.ToString(b.Aliases[0].AliasName) != seedFlowAlias || aws.ToInt64(b.Aliases[0].Version) != 1 {
			t.Errorf("aliases: %s, want %s at version 1", dump(reflect.ValueOf(b.Aliases)), seedFlowAlias)
		}
		if len(b.Versions) != 1 || aws.ToInt64(b.Versions[0].Version) != 1 {
			t.Fatalf("versions: %s, want version 1", dump(reflect.ValueOf(b.Versions)))
		}
		if got, want := contentLogic(t, aws.ToString(b.Versions[0].Content)), contentLogic(t, moduleContent); !reflect.DeepEqual(got, want) {
			t.Errorf("version 1's logic: %v, want %v", got, want)
		}
	})

	// Task templates and views (https://github.com/sethkor/connect-backup/issues/119)
	t.Run("task templates and views backed up", func(t *testing.T) {
		keys := e.keys(t, src)
		checked := 0
		if err := s.unseeded[seedStepTaskTemplate]; err != nil {
			t.Logf("the role is denied seeding the task templates, so their checks are skipped: %v", err)
		} else if e.denied[string(TaskTemplates)+"/"] {
			t.Log("the role is denied backing up task templates, so their checks are skipped")
		} else {
			for name, active := range map[string]bool{seedTaskTemplate: true, seedInactiveTaskTemplate: false} {
				key := "task-templates/" + safeFileName(name)
				if !slices.Contains(keys, key) {
					t.Errorf("no %s in the backup", key)
					continue
				}
				checked++
				var tt taskTemplateBackup
				if err := decodeBackup(e.get(t, src+key), &tt); err != nil {
					t.Errorf("task template %q: %v", name, err)
					continue
				}
				if !active {
					if tt.Status != types.TaskTemplateStatusInactive {
						t.Errorf("task template %q: status %s, want INACTIVE", name, tt.Status)
					}
					continue
				}
				hasField := slices.ContainsFunc(tt.Fields, func(f types.TaskTemplateField) bool {
					return f.Id != nil && aws.ToString(f.Id.Name) == seedTaskField && f.Type == types.TaskTemplateFieldTypeText
				})
				if aws.ToString(tt.ContactFlowId) != s.flowIDs[seedPlainFlow] ||
					tt.Status != types.TaskTemplateStatusActive || !hasField {
					t.Errorf("task template %q: flow %q, status %s, fields %+v; want the plain flow's ID, ACTIVE and a "+
						"%s text field", name, aws.ToString(tt.ContactFlowId), tt.Status, tt.Fields, seedTaskField)
				}
			}
		}
		if err := s.unseeded[seedStepViews]; err != nil {
			t.Logf("the role is denied seeding the views, so their checks are skipped: %v", err)
		} else if e.denied[string(Views)+"/"] {
			t.Log("the role is denied backing up views, so their checks are skipped")
		} else {
			for _, want := range []struct {
				name      string
				status    types.ViewStatus
				content   *types.ViewInputContent
				published *types.ViewInputContent // under Published
			}{
				{seedView, types.ViewStatusPublished, seedViewContent, nil},
				{seedSavedView, types.ViewStatusSaved, seedViewContent, nil},
				{seedEditedView, types.ViewStatusSaved, seedEditedContent, seedViewContent},
			} {
				key := "views/" + safeFileName(want.name)
				if !slices.Contains(keys, key) {
					t.Errorf("no %s in the backup", key)
					continue
				}
				checked++
				var v viewBackup
				if err := decodeBackup(e.get(t, src+key), &v); err != nil {
					t.Errorf("view %q: %v", want.name, err)
					continue
				}
				if v.Status != want.status || !sameViewContent(v.Content, want.content) || v.Versions == nil {
					t.Errorf("view %q: status %s, content %+v, versions %+v; want %s, the seeded content and its "+
						"versions", want.name, v.Status, v.Content, v.Versions, want.status)
				}
				if want.published == nil && v.Published != nil {
					t.Errorf("view %q has Published (%+v), want none", want.name, v.Published.Content)
				}
				if want.published != nil && (v.Published == nil || !sameViewContent(v.Published.Content, want.published)) {
					t.Errorf("view %q's published content: %+v, want the seeded one", want.name, v.Published)
				}
				if want.name == seedView && len(v.Versions) == 0 {
					t.Errorf("view %q has no versions, want the seeded one", want.name)
				}
			}
		}
		if checked == 0 {
			t.Skip("neither task templates nor views could be seeded and backed up")
		}
	})

	// Traffic distribution groups aren't seeded: they need an instance with a replica (Global Resiliency), which the test
	// instances aren't. Any the source has are checked against Connect.
	t.Run("traffic distribution groups backed up", func(t *testing.T) {
		if e.denied[string(TrafficDistributionGroups)+"/"] {
			t.Skip("the role is denied backing up traffic distribution groups")
		}
		var groups []types.TrafficDistributionGroupSummary
		err := eachPage(ctx, connect.NewListTrafficDistributionGroupsPaginator(e.connect,
			&connect.ListTrafficDistributionGroupsInput{InstanceId: aws.String(e.source)}),
			func(o *connect.ListTrafficDistributionGroupsOutput) {
				for _, g := range o.TrafficDistributionGroupSummaryList {
					if g.Status == types.TrafficDistributionGroupStatusActive {
						groups = append(groups, g)
					}
				}
			})
		refused := err != nil && (notAvailable(err) || isAccessDenied(err))
		if err != nil && !refused {
			t.Fatal(err)
		}
		if files := e.keys(t, src+string(TrafficDistributionGroups)+"/"); len(files) != len(groups) {
			t.Errorf("%d traffic distribution group files in the backup, want one for each of the instance's %d active ones",
				len(files), len(groups))
		}
		if refused {
			// Not the message: an IAM denial's names the account and role, and these logs are public
			var apiErr smithy.APIError
			errors.As(err, &apiErr)
			t.Skipf("the list is refused (%s; IAM's wording: %t), so only that the backup goes on and has no groups is checked",
				apiErr.ErrorCode(), strings.Contains(apiErr.ErrorMessage(), "is not authorized to perform"))
		}
		if len(groups) == 0 {
			t.Skip("the source instance has no traffic distribution groups: only that its backup has none is checked")
		}
		for _, g := range groups {
			var got trafficDistributionGroupBackup
			if err := decodeBackup(e.get(t, src+string(TrafficDistributionGroups)+"/"+safeFileName(aws.ToString(g.Id))), &got); err != nil {
				t.Errorf("traffic distribution group %q: %v", aws.ToString(g.Name), err)
				continue
			}
			if got.TrafficDistributionGroup == nil || aws.ToString(got.TrafficDistributionGroup.Id) != aws.ToString(g.Id) ||
				got.TrafficDistribution == nil || got.TrafficDistribution.TelephonyConfig == nil || got.Users == nil {
				t.Errorf("traffic distribution group %q: the file doesn't hold it, its distribution and its users", aws.ToString(g.Name))
			}
		}
	})

	// Data tables, custom metrics, notifications, workspaces, test cases and extraction definitions
	// (https://github.com/sethkor/connect-backup/issues/127) aren't seeded (the restore checks make their own). Any the source
	// has are checked against Connect.
	source := ConnectBackup{Svc: e.connect, ConnectInstance: types.Instance{Id: aws.String(e.source)}}
	t.Run("data tables backed up", func(t *testing.T) {
		tables, err := allPages(ctx, connect.NewListDataTablesPaginator(e.connect, &connect.ListDataTablesInput{
			InstanceId: aws.String(e.source), MaxResults: aws.Int32(listPage),
		}),
			func(o *connect.ListDataTablesOutput) []types.DataTableSummary { return o.DataTableSummaryList })
		checkUnseeded(t, e, src, DataTables, tables, err, func(s types.DataTableSummary) string { return aws.ToString(s.Name) },
			func(s types.DataTableSummary, b dataTableBackup) bool {
				return aws.ToString(b.Id) == aws.ToString(s.Id) && b.Attributes != nil && b.PrimaryValues != nil && b.Values != nil
			})
	})
	// Makes a table of its own, which nothing uses and no contact reaches, and deletes it
	t.Run("data table made, then restored in place", func(t *testing.T) { checkDataTableRestore(ctx, t, e) })
	t.Run("custom metrics backed up", func(t *testing.T) {
		metrics, err := allPages(ctx, connect.NewListMetricsPaginator(e.connect, &connect.ListMetricsInput{
			InstanceId: aws.String(e.source), Type: types.MetricTypeCustomerManaged, MaxResults: aws.Int32(listPage),
		}), func(o *connect.ListMetricsOutput) []types.MetricSummary { return o.MetricSummaryList })
		checkUnseeded(t, e, src, Metrics, metrics, err, func(s types.MetricSummary) string { return aws.ToString(s.Id) },
			func(s types.MetricSummary, b metricBackup) bool {
				return aws.ToString(b.Id) == aws.ToString(s.Id) && b.MetricCalculation != nil && b.Type == types.MetricTypeCustomerManaged
			})
	})
	t.Run("notifications backed up", func(t *testing.T) {
		notifications, err := source.listNotifications(ctx)
		checkUnseeded(t, e, src, Notifications, notifications, err, func(n types.Notification) string { return aws.ToString(n.Id) },
			func(n, b types.Notification) bool {
				return aws.ToString(b.Id) == aws.ToString(n.Id) && len(b.Content) > 0 && len(b.Recipients) > 0
			})
	})

	t.Run("workspaces backed up", func(t *testing.T) {
		workspaces, err := allPages(ctx, connect.NewListWorkspacesPaginator(workspaceReader{e.connect}, &connect.ListWorkspacesInput{
			InstanceId: aws.String(e.source), MaxResults: aws.Int32(listPage),
		}), func(o *connect.ListWorkspacesOutput) []types.WorkspaceSummary { return o.WorkspaceSummaryList })
		checkUnseeded(t, e, src, Workspaces, workspaces, err, func(s types.WorkspaceSummary) string { return aws.ToString(s.Name) },
			func(s types.WorkspaceSummary, b workspaceBackup) bool {
				return aws.ToString(b.Id) == aws.ToString(s.Id) && b.Pages != nil && b.Associations != nil && b.Media != nil
			})
	})
	t.Run("test cases backed up", func(t *testing.T) {
		cases, err := allPages(ctx, connect.NewListTestCasesPaginator(e.connect, &connect.ListTestCasesInput{
			InstanceId: aws.String(e.source), MaxResults: aws.Int32(listPage),
		}), func(o *connect.ListTestCasesOutput) []types.TestCaseSummary { return o.TestCaseSummaryList })
		checkUnseeded(t, e, src, TestCases, cases, err, func(s types.TestCaseSummary) string { return aws.ToString(s.Id) },
			func(s types.TestCaseSummary, b testCaseBackup) bool {
				return aws.ToString(b.Id) == aws.ToString(s.Id) && aws.ToString(b.Content) != ""
			})
	})
	t.Run("extraction definitions backed up", func(t *testing.T) {
		definitions, err := allPages(ctx, connect.NewListExtractionDefinitionsPaginator(e.connect, &connect.ListExtractionDefinitionsInput{
			InstanceId: aws.String(e.source), MaxResults: aws.Int32(listPage),
		}), func(o *connect.ListExtractionDefinitionsOutput) []types.ExtractionDefinitionSummary {
			return o.ExtractionDefinitionSummaryList
		})
		checkUnseeded(t, e, src, ExtractionDefinitions, definitions, err,
			func(s types.ExtractionDefinitionSummary) string { return aws.ToString(s.Name) },
			func(s types.ExtractionDefinitionSummary, b types.ExtractionDefinition) bool {
				return aws.ToString(b.ExtractionDefinitionId) == aws.ToString(s.ExtractionDefinitionId) && b.ExtractionConfiguration != nil
			})
	})

	newerTypesRestored(t, e, s.flowIDs[seedPlainFlow])

	// Vocabularies (https://github.com/sethkor/connect-backup/issues/121): the seeded one, with its content, and its
	// language's default
	t.Run("vocabulary backed up", func(t *testing.T) {
		switch {
		case vocabularyErr != nil:
			t.Fatal(vocabularyErr)
		case s.vocabularySkipped != "":
			t.Skipf("the vocabulary couldn't be seeded: %s", s.vocabularySkipped)
		case s.vocabularyState != types.VocabularyStateActive:
			t.Skipf("the seeded vocabulary is %s, not ACTIVE yet: a later run checks it", s.vocabularyState)
		case e.denied[string(Vocabularies)+"/"]:
			t.Skip("the role is denied backing up vocabularies")
		}
		var v types.Vocabulary
		if err := decodeBackup(e.get(t, src+"vocabularies/"+safeFileName(seedVocabulary)), &v); err != nil {
			t.Fatal(err)
		}
		if aws.ToString(v.Id) != s.vocabularyID || v.LanguageCode != seedVocabularyLanguage ||
			strings.TrimRight(aws.ToString(v.Content), "\n") != strings.TrimRight(seedVocabularyContent, "\n") {
			t.Errorf("vocabulary %q: language %s, content %q; want the seeded one's ID, %s and %q", seedVocabulary,
				v.LanguageCode, aws.ToString(v.Content), seedVocabularyLanguage, seedVocabularyContent)
		}

		if s.defaultVocabularySkipped != "" {
			t.Skipf("the vocabulary is backed up; the default couldn't be set, so it isn't checked: %s",
				s.defaultVocabularySkipped)
		}
		if e.denied["common/"+string(DefaultVocabularies)+".json"] {
			t.Skip("the vocabulary is backed up; the role is denied listing the defaults, so they aren't checked")
		}
		var defaults []types.DefaultVocabulary
		if err := decodeBackup(e.get(t, src+"common/"+string(DefaultVocabularies)+".json"), &defaults); err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(defaults, func(d types.DefaultVocabulary) bool {
			return d.LanguageCode == seedVocabularyLanguage && aws.ToString(d.VocabularyId) == s.vocabularyID &&
				aws.ToString(d.VocabularyName) == seedVocabulary
		}) {
			t.Errorf("%d default vocabularies, none of them %q for %s", len(defaults), seedVocabulary, seedVocabularyLanguage)
		}
	})

	t.Run("vocabulary and default restored in place", func(t *testing.T) {
		if vocabularyErr != nil || s.vocabularySkipped != "" || s.vocabularyState != types.VocabularyStateActive ||
			s.defaultVocabularySkipped != "" || e.denied[string(Vocabularies)+"/"] ||
			e.denied["common/"+string(DefaultVocabularies)+".json"] {
			t.Skip("the vocabulary and its language's default weren't both seeded and backed up")
		}
		in := aws.String(e.source)
		e.restore(t, e.source, Vocabularies, src+string(Vocabularies)+"/"+safeFileName(seedVocabulary), "")
		// With no vocabulary, the language has no default: the restore sets it again
		if skipped := clearDefaultVocabulary(t, e, in); skipped != "" {
			t.Skipf("the default can't be cleared, so its restore isn't checked: %s", skipped)
		}
		e.restore(t, e.source, DefaultVocabularies, src+"common/"+string(DefaultVocabularies)+".json", "")
		if err := waitDefaultVocabulary(ctx, e.connect, in, s.vocabularyID); err != nil {
			t.Errorf("after the restore: %v", err)
		}
	})

	// Email addresses aren't seeded: making one needs a domain set up in the instance, outside this repo. Any it has are
	// checked against Connect. The log names an address by its ID only.
	t.Run("email addresses backed up", func(t *testing.T) {
		if e.denied[string(EmailAddresses)+"/"] {
			t.Skip("the role is denied backing up email addresses")
		}
		addresses, err := searchEmailAddresses(ctx, e.connect, aws.String(e.source))
		if err != nil {
			t.Fatal(err)
		}
		files := e.keys(t, src+string(EmailAddresses)+"/")
		if len(files) != len(addresses) {
			t.Errorf("%d email address files in the backup, want one for each of the %d in the instance", len(files),
				len(addresses))
		}
		if len(addresses) == 0 {
			t.Skip("the source instance has no email addresses: only that its backup has none is checked")
		}
		for _, a := range addresses {
			var got emailAddressBackup
			decode(t, e.get(t, src+string(EmailAddresses)+"/"+safeFileName(aws.ToString(a.EmailAddress))), &got)
			if aws.ToString(got.EmailAddressId) != aws.ToString(a.EmailAddressId) ||
				aws.ToString(got.EmailAddress) != aws.ToString(a.EmailAddress) ||
				aws.ToString(got.DisplayName) != aws.ToString(a.DisplayName) ||
				!reflect.DeepEqual(aliasIDs(got.AliasConfigurations), aliasIDs(a.AliasConfigurations)) {
				t.Errorf("email address %s: the file doesn't hold it as Connect lists it", aws.ToString(a.EmailAddressId))
			}
		}

		if e.denied[deniedQueueEmail] {
			t.Skip("the addresses are backed up; the role is denied listing a queue's, so those aren't checked")
		}
		var q queueBackup
		decode(t, e.get(t, src+"queues/"+safeFileName(seedQueue)), &q)
		if q.EmailAddresses == nil {
			t.Error("the queue's file has no EmailAddresses")
		}
	})

	// The test makes its own address, on the domain of one the instance has, and restores that one in place: the
	// instance's own is never changed, as nothing would put it back after a run stopped midway. The log names neither, only
	// the new one's ID, so an error, which could hold more, is reduced to Connect's error code.
	t.Run("email address made, then restored in place", func(t *testing.T) {
		if e.denied[string(EmailAddresses)+"/"] {
			t.Skip("the role is denied backing up email addresses")
		}
		in := aws.String(e.source)
		addresses, err := searchEmailAddresses(ctx, e.connect, in)
		if err != nil {
			t.Fatalf("searching the email addresses: %s", errorCode(err))
		}
		domain := ""
		for _, a := range addresses {
			if madeByEmailTest(a) {
				if err := deleteEmailAddress(ctx, e.connect, in, a.EmailAddressId); err != nil {
					t.Errorf("deleting email address %s, left by a stopped run: %s", aws.ToString(a.EmailAddressId), errorCode(err))
				}
				continue
			}
			_, domain, _ = strings.Cut(aws.ToString(a.EmailAddress), "@")
		}
		if domain == "" {
			t.Skip("the source instance has no email address of its own, and making one needs an email domain")
		}
		// In lower case, as an address is compared with the one Connect lists
		address := testEmailPrefix + strings.ToLower(e.run) + "@" + domain
		want := emailAddressBackup{EmailAddress: aws.String(address), DisplayName: aws.String(testEmailDisplayName),
			Description: aws.String("made by run " + e.run), EmailAddressId: aws.String("00000000-0000-0000-0000-0000000000e2")}
		source := filepath.Join(t.TempDir(), "address.json")
		svc := &emailRecorder{ConnectAPI: e.connect}
		restore := func(create string) error {
			data, err := encodeBackup(want)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(source, data, 0o600); err != nil {
				t.Fatal(err)
			}
			cr := ConnectRestore{ConnectInstanceId: in, Config: e.cfg, Source: source, Element: EmailAddresses, NewName: create,
				ConnectSvc: svc, S3Svc: e.s3}
			return cr.Restore(ctx)
		}
		// Even a create that failed may have made it: one that timed out, say
		t.Cleanup(func() {
			ctx := context.Background()
			id := svc.id
			if id == nil && svc.asked {
				listed, err := searchEmailAddresses(ctx, e.connect, in)
				if err != nil {
					t.Errorf("looking for an address the failed create made: %s", errorCode(err))
				}
				for _, a := range listed {
					if aws.ToString(a.EmailAddress) == address {
						id = a.EmailAddressId
					}
				}
			}
			if id == nil {
				if svc.asked {
					t.Log("the create failed and no address is listed: if one shows up later, the next run deletes it")
				}
				return
			}
			if err := deleteEmailAddress(ctx, e.connect, in, id); err != nil {
				t.Errorf("email address %s is left in the instance: %s", aws.ToString(id), errorCode(err))
			}
		})

		err = restore(address)
		var denied *types.AccessDeniedException
		if errors.As(err, &denied) {
			t.Skip("the role is denied connect:CreateEmailAddress, or a call Connect makes for it (docs/iam-policy.md)")
		}
		if err != nil {
			t.Fatalf("making an email address failed: %s", errorCode(err))
		}
		if svc.id == nil {
			t.Fatal("Connect gave no ID for the email address made")
		}
		id := aws.ToString(svc.id)
		asWanted := func(when string) *connect.DescribeEmailAddressOutput {
			got, err := e.connect.DescribeEmailAddress(ctx, &connect.DescribeEmailAddressInput{InstanceId: in, EmailAddressId: svc.id})
			if err != nil {
				t.Fatalf("describing email address %s: %s", id, errorCode(err))
			}
			if aws.ToString(got.EmailAddress) != address || aws.ToString(got.Description) != *want.Description ||
				aws.ToString(got.DisplayName) != *want.DisplayName {
				t.Errorf("email address %s doesn't have the backup's address, description and display name %s", id, when)
			}
			return got
		}
		made := asWanted("once made")

		// The in-place restore finds the address in Connect's list, which can take a while to have it
		listed := false
		for range 12 {
			now, err := searchEmailAddresses(ctx, e.connect, in)
			if err != nil {
				t.Fatalf("searching the email addresses: %s", errorCode(err))
			}
			if listed = slices.ContainsFunc(now, func(a types.EmailAddressMetadata) bool {
				return aws.ToString(a.EmailAddressId) == id
			}); listed {
				break
			}
			time.Sleep(5 * time.Second)
		}
		if !listed {
			t.Fatalf("email address %s still isn't listed after a minute", id)
		}
		want.EmailAddressId, want.EmailAddressArn = made.EmailAddressId, made.EmailAddressArn
		_, err = e.connect.UpdateEmailAddressMetadata(ctx, &connect.UpdateEmailAddressMetadataInput{InstanceId: in,
			EmailAddressId: svc.id, Description: aws.String("changed by run " + e.run), DisplayName: want.DisplayName})
		if errors.As(err, &denied) {
			t.Skip("the address was made as backed up; the role is denied connect:UpdateEmailAddressMetadata")
		}
		if err != nil {
			t.Fatalf("changing email address %s: %s", id, errorCode(err))
		}
		// Without this, a change that never took would pass as restored
		changed := false
		for range 12 {
			got, err := e.connect.DescribeEmailAddress(ctx, &connect.DescribeEmailAddressInput{InstanceId: in, EmailAddressId: svc.id})
			if err != nil {
				t.Fatalf("describing email address %s: %s", id, errorCode(err))
			}
			if changed = aws.ToString(got.Description) == "changed by run "+e.run; changed {
				break
			}
			time.Sleep(5 * time.Second)
		}
		if !changed {
			t.Fatalf("email address %s doesn't show its changed description after a minute", id)
		}
		if err := restore(""); err != nil {
			t.Fatalf("restoring email address %s in place failed: %s", id, errorCode(err))
		}
		asWanted("after the restore in place")
	})

	// Connect's answer for a domain the instance hasn't set up isn't documented: seen by hand, it's an invalid request,
	// which is what restore takes as an address it couldn't make and a whole-backup restore goes on without. The domain
	// is one nobody can own.
	t.Run("email address not made without its domain", func(t *testing.T) {
		in := aws.String(e.source)
		address := testEmailPrefix + strings.ToLower(e.run) + "@connect-backup.example.com"
		// The display name lets the next run's check above delete one that's left
		data, err := encodeBackup(emailAddressBackup{EmailAddress: aws.String(address), DisplayName: aws.String(testEmailDisplayName),
			EmailAddressId: aws.String("00000000-0000-0000-0000-0000000000e1")})
		if err != nil {
			t.Fatal(err)
		}
		source := filepath.Join(t.TempDir(), "address.json")
		if err := os.WriteFile(source, data, 0o600); err != nil {
			t.Fatal(err)
		}
		svc := &emailRecorder{ConnectAPI: e.connect}
		cr := ConnectRestore{ConnectInstanceId: in, Config: e.cfg, Source: source, Element: EmailAddresses, NewName: address,
			ConnectSvc: svc, S3Svc: e.s3}
		err = cr.Restore(ctx)
		if svc.id != nil {
			t.Error("Connect made an address on a domain the instance hasn't set up")
			if err := deleteEmailAddress(context.Background(), e.connect, in, svc.id); err != nil {
				t.Errorf("email address %s is left in the instance: %s", aws.ToString(svc.id), errorCode(err))
			}
			return
		}
		if err == nil {
			t.Fatal("the restore reported no error, but Connect gave no ID for an address made")
		}
		var denied *types.AccessDeniedException
		if errors.As(err, &denied) {
			t.Skip("the role is denied connect:CreateEmailAddress, or a call Connect makes for it (docs/iam-policy.md)")
		}
		var apiErr smithy.APIError
		if !errors.Is(err, errEmailAddressNotMade) || !errors.As(err, &apiErr) {
			t.Fatalf("restore --create failed with %s, want an invalid request", errorCode(err))
		}
		t.Logf("Connect refuses it with %s", apiErr.ErrorCode())
	})

	// Phone numbers are never claimed or released here: a test number is claimed to the source outside this repo, for
	// a while, and CB_AWS_TEST_PHONE_NUMBER=1 says it is. The log names a number by its ID only, never the number.
	t.Run("phone numbers backed up with their flows", func(t *testing.T) {
		var numbers []types.ListPhoneNumbersSummary
		err := eachPage(ctx, connect.NewListPhoneNumbersV2Paginator(e.connect,
			&connect.ListPhoneNumbersV2Input{InstanceId: aws.String(e.source)}),
			func(o *connect.ListPhoneNumbersV2Output) { numbers = append(numbers, o.ListPhoneNumbersSummaryList...) })
		if err != nil {
			t.Fatal(err)
		}
		var files []string
		for _, k := range e.keys(t, src) {
			if strings.HasPrefix(k, string(PhoneNumbers)+"/") {
				files = append(files, k)
			}
		}

		if os.Getenv("CB_AWS_TEST_PHONE_NUMBER") != "1" {
			if len(numbers) > 0 {
				t.Skipf("CB_AWS_TEST_PHONE_NUMBER isn't 1: the %d claimed numbers aren't checked", len(numbers))
			}
			// An instance with no numbers backs up (the backup above succeeded) with no phone number files
			if len(files) != 0 {
				t.Fatalf("%d phone number files in the backup of an instance with none", len(files))
			}
			t.Skip("CB_AWS_TEST_PHONE_NUMBER isn't 1: only the backup of an instance with no numbers is checked")
		}
		if len(numbers) == 0 {
			t.Fatal("CB_AWS_TEST_PHONE_NUMBER is 1, but the source instance has no claimed phone number")
		}
		if len(files) != len(numbers) {
			t.Errorf("%d phone number files in the backup, want one for each of the %d claimed", len(files), len(numbers))
		}

		// Each number's flow, as Connect has it now, keyed as ListFlowAssociations gives it (the number's ID or ARN)
		flows := map[string]string{}
		err = eachPage(ctx, connect.NewListFlowAssociationsPaginator(e.connect, &connect.ListFlowAssociationsInput{
			InstanceId: aws.String(e.source), ResourceType: types.ListFlowAssociationResourceTypeVoicePhoneNumber,
		}), func(o *connect.ListFlowAssociationsOutput) {
			for _, a := range o.FlowAssociationSummaryList {
				flows[aws.ToString(a.ResourceId)] = aws.ToString(a.FlowId)
			}
		})
		if err != nil {
			t.Fatal(err)
		}

		for _, n := range numbers {
			id := aws.ToString(n.PhoneNumberId)
			key := string(PhoneNumbers) + "/" + safeFileName(aws.ToString(n.PhoneNumber))
			if !slices.Contains(files, key) {
				t.Errorf("no file for phone number %s", id)
				continue
			}
			var got phoneNumberBackup
			if err := decodeBackup(e.get(t, src+key), &got); err != nil {
				t.Errorf("phone number %s: %v", id, err)
				continue
			}
			if got.PhoneNumber == nil || aws.ToString(got.PhoneNumber.PhoneNumberId) != id ||
				aws.ToString(got.PhoneNumber.PhoneNumber) != aws.ToString(n.PhoneNumber) {
				t.Errorf("phone number %s: the file doesn't hold the number", id)
			}
			flow, routed := flows[id]
			if !routed {
				flow, routed = flows[aws.ToString(n.PhoneNumberArn)]
			}
			switch {
			case !routed && got.FlowAssociation != nil:
				t.Errorf("phone number %s: the file has a flow, Connect has none", id)
			case routed && got.FlowAssociation == nil:
				t.Errorf("phone number %s: the file has no flow, Connect routes it to %s", id, flow)
			case routed && (aws.ToString(got.FlowAssociation.FlowId) != flow || got.FlowAssociation.FlowName == nil):
				t.Errorf("phone number %s: the file's flow is %q named %q, want %s with its name", id,
					aws.ToString(got.FlowAssociation.FlowId), aws.ToString(got.FlowAssociation.FlowName), flow)
			}
		}
	})

	// Restore never claims a number, so this runs only with the test number claimed (CB_AWS_TEST_PHONE_NUMBER=1): its
	// description, if it has one, is changed and, when it's routed to a flow, it's routed to another seeded flow, then
	// it's restored in place
	t.Run("phone number restored in place", func(t *testing.T) {
		if os.Getenv("CB_AWS_TEST_PHONE_NUMBER") != "1" {
			t.Skip("CB_AWS_TEST_PHONE_NUMBER isn't 1: no claimed number to restore")
		}
		var key string
		for _, k := range e.keys(t, src) {
			if strings.HasPrefix(k, string(PhoneNumbers)+"/") {
				key = src + k
				break
			}
		}
		if key == "" {
			t.Fatal("no phone number file in the backup")
		}
		var want phoneNumberBackup
		if err := decodeBackup(e.get(t, key), &want); err != nil {
			t.Fatal(err)
		}
		if want.PhoneNumber == nil {
			t.Fatal("no phone number in the backed-up file")
		}
		in, id := aws.String(e.source), want.PhoneNumber.PhoneNumberId
		var flow *string
		if want.FlowAssociation != nil {
			flow = flowID(want.FlowAssociation.FlowId)
		}
		// Put the backed-up description and flow back if the restore fails
		t.Cleanup(func() {
			if d := want.PhoneNumber.PhoneNumberDescription; d != nil {
				if _, err := e.connect.UpdatePhoneNumberMetadata(ctx, &connect.UpdatePhoneNumberMetadataInput{
					PhoneNumberId: id, PhoneNumberDescription: d}); err != nil {
					t.Errorf("put phone number %s's description back: %v", aws.ToString(id), err)
				}
			}
			if flow != nil {
				if _, err := e.connect.AssociatePhoneNumberContactFlow(ctx, &connect.AssociatePhoneNumberContactFlowInput{
					InstanceId: in, PhoneNumberId: id, ContactFlowId: flow}); err != nil {
					t.Errorf("route phone number %s back to its flow: %v", aws.ToString(id), err)
				}
			}
		})

		// A backup with no description leaves it alone, so it's changed only when there's one to put back
		if want.PhoneNumber.PhoneNumberDescription != nil {
			if _, err := e.connect.UpdatePhoneNumberMetadata(ctx, &connect.UpdatePhoneNumberMetadataInput{
				PhoneNumberId: id, PhoneNumberDescription: aws.String("changed by run " + e.run)}); err != nil {
				t.Fatal(err)
			}
		}
		if flow != nil {
			other := s.flowIDs[seedPlainFlow]
			if other == aws.ToString(flow) {
				other = s.flowIDs[seedQueueFlow]
			}
			if _, err := e.connect.AssociatePhoneNumberContactFlow(ctx, &connect.AssociatePhoneNumberContactFlowInput{
				InstanceId: in, PhoneNumberId: id, ContactFlowId: aws.String(other)}); err != nil {
				t.Fatal(err)
			}
		}

		e.restore(t, e.source, PhoneNumbers, key, "")

		got, err := e.connect.DescribePhoneNumber(ctx, &connect.DescribePhoneNumberInput{PhoneNumberId: id})
		if err != nil {
			t.Fatal(err)
		}
		if d := want.PhoneNumber.PhoneNumberDescription; d != nil && (got.ClaimedPhoneNumberSummary == nil ||
			aws.ToString(got.ClaimedPhoneNumberSummary.PhoneNumberDescription) != *d) {
			t.Errorf("phone number %s's description isn't the backed-up one after the restore", aws.ToString(id))
		}
		if flow != nil {
			var now string
			err := eachPage(ctx, connect.NewListFlowAssociationsPaginator(e.connect, &connect.ListFlowAssociationsInput{
				InstanceId: in, ResourceType: types.ListFlowAssociationResourceTypeVoicePhoneNumber,
			}), func(o *connect.ListFlowAssociationsOutput) {
				for _, a := range o.FlowAssociationSummaryList {
					if r := aws.ToString(a.ResourceId); r == aws.ToString(id) || r == aws.ToString(want.PhoneNumber.PhoneNumberArn) {
						now = aws.ToString(flowID(a.FlowId))
					}
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			if now != aws.ToString(flow) {
				t.Errorf("phone number %s routed to %s after the restore, want %s", aws.ToString(id), now, aws.ToString(flow))
			}
		}
	})

	// The seeded prompt (https://github.com/sethkor/connect-backup/issues/140) is backed up with the description and the
	// very audio the seeder uploaded
	t.Run("seeded prompt backed up with its audio", func(t *testing.T) {
		if promptErr != nil {
			t.Fatal(promptErr)
		}
		if s.promptSkipped != "" {
			t.Skipf("the prompt couldn't be seeded: %s", s.promptSkipped)
		}
		var p types.Prompt
		if err := decodeBackup(e.get(t, src+"prompts/"+safeFileName(seedPrompt)), &p); err != nil {
			t.Fatal(err)
		}
		if got := aws.ToString(p.Description); got != seedPromptDescription {
			t.Errorf("description %q, want %q", got, seedPromptDescription)
		}
		if got, want := e.get(t, src+"prompts/"+safeName(seedPrompt, ".wav")), seedPromptAudio(); !bytes.Equal(got, want) {
			t.Errorf("the backed-up audio is %d bytes, not the %d uploaded", len(got), len(want))
		}
	})

	// Every prompt of the instance, its own included (a new instance comes with Connect's default prompts)
	t.Run("prompts backed up with their audio", func(t *testing.T) {
		keys := e.keys(t, src)
		var prompts []types.PromptSummary
		err := eachPage(ctx, connect.NewListPromptsPaginator(e.connect, &connect.ListPromptsInput{InstanceId: aws.String(e.source)}),
			func(o *connect.ListPromptsOutput) { prompts = append(prompts, o.PromptSummaryList...) })
		if err != nil {
			t.Fatal(err)
		}
		if len(prompts) == 0 {
			t.Skip("the source instance has no prompts")
		}
		for _, p := range prompts {
			name := aws.ToString(p.Name)
			file := "prompts/" + safeFileName(name)
			if !slices.Contains(keys, file) {
				t.Errorf("no %s in the backup", file)
				continue
			}
			var got types.Prompt
			if err := decodeBackup(e.get(t, src+file), &got); err != nil {
				t.Fatalf("%s: %v", file, err)
			}
			want, err := e.connect.DescribePrompt(ctx, &connect.DescribePromptInput{InstanceId: aws.String(e.source), PromptId: p.Id})
			if err != nil {
				t.Fatal(err)
			}
			if aws.ToString(got.Description) != aws.ToString(want.Prompt.Description) || aws.ToString(got.PromptId) != aws.ToString(p.Id) {
				t.Errorf("%s holds %q, %q; Connect has %q, %q", file, aws.ToString(got.PromptId),
					aws.ToString(got.Description), aws.ToString(p.Id), aws.ToString(want.Prompt.Description))
			}
			audio := strings.TrimSuffix(file, jsonExtn) + "."
			i := slices.IndexFunc(keys, func(k string) bool {
				return strings.HasPrefix(k, audio) && audioExtn.MatchString(k[len(audio)-1:]) && !strings.HasSuffix(k, jsonExtn)
			})
			if i < 0 {
				t.Errorf("no audio for prompt %q in the backup", name)
				continue
			}
			if data := e.get(t, src+keys[i]); len(data) == 0 {
				t.Errorf("%s is empty", keys[i])
			}
		}
	})

	// A prompt is restored as a copy, its audio given to Connect from the backup in S3, then deleted (and the seeder
	// deletes any copy a run that died left); restoring a prompt in place over itself writes nothing
	t.Run("prompt restored with its audio", func(t *testing.T) {
		var prompts []types.PromptSummary
		err := eachPage(ctx, connect.NewListPromptsPaginator(e.connect, &connect.ListPromptsInput{InstanceId: aws.String(e.source)}),
			func(o *connect.ListPromptsOutput) { prompts = append(prompts, o.PromptSummaryList...) })
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(prompts, func(p types.PromptSummary) bool {
			return !strings.HasPrefix(aws.ToString(p.Name), seedPromptCopy)
		})
		if i < 0 {
			t.Skip("the source instance has no prompts")
		}
		name := aws.ToString(prompts[i].Name)
		file := src + "prompts/" + safeFileName(name)
		keys := e.keys(t, src)
		audio := slices.IndexFunc(keys, func(k string) bool {
			stem := strings.TrimSuffix("prompts/"+safeFileName(name), jsonExtn)
			rest, ok := strings.CutPrefix(k, stem)
			return ok && rest != jsonExtn && audioExtn.MatchString(rest)
		})
		if audio < 0 {
			t.Fatalf("no audio for prompt %q in the backup", name)
		}
		backedUp := e.get(t, src+keys[audio])

		var out bytes.Buffer
		cr := ConnectRestore{ConnectInstanceId: aws.String(e.source), Config: e.cfg, Source: "s3://" + e.bucket + "/" + file,
			Element: Prompts, ConnectSvc: e.connect, S3Svc: e.s3, DryRun: true, Out: &out}
		if err := cr.Restore(ctx); err != nil {
			t.Fatalf("dry-run restore of %q over itself: %v", name, err)
		}
		if strings.Contains(out.String(), "would call UpdatePrompt") {
			t.Errorf("restoring %q over itself would write it:\n%s", name, out.String())
		}

		copyName := seedPromptCopy + e.run
		cr = ConnectRestore{ConnectInstanceId: aws.String(e.source), Config: e.cfg, Source: "s3://" + e.bucket + "/" + file,
			Element: Prompts, NewName: copyName, ConnectSvc: e.connect, S3Svc: e.s3}
		if err := cr.Restore(ctx); err != nil {
			t.Fatalf("restore %q as %q: %v", name, copyName, err)
		}
		var copyID *string
		err = eachPage(ctx, connect.NewListPromptsPaginator(e.connect, &connect.ListPromptsInput{InstanceId: aws.String(e.source)}),
			func(o *connect.ListPromptsOutput) {
				for _, p := range o.PromptSummaryList {
					if aws.ToString(p.Name) == copyName {
						copyID = p.Id
					}
				}
			})
		if err != nil || copyID == nil {
			t.Fatalf("no prompt %q after the restore (%v)", copyName, err)
		}
		t.Cleanup(func() {
			if _, err := e.connect.DeletePrompt(context.Background(), &connect.DeletePromptInput{
				InstanceId: aws.String(e.source), PromptId: copyID}); err != nil {
				t.Errorf("delete %q: %v", copyName, err)
			}
		})
		file2, err := e.connect.GetPromptFile(ctx, &connect.GetPromptFileInput{InstanceId: aws.String(e.source), PromptId: copyID})
		if err != nil {
			t.Fatal(err)
		}
		got, err := downloadPromptAudio(ctx, aws.ToString(file2.PromptPresignedUrl))
		if err != nil {
			t.Fatalf("download %q's audio: %v", copyName, err)
		}
		if !bytes.Equal(got.data, backedUp) {
			t.Errorf("%q's audio is %d bytes, not the backup's %d", copyName, len(got.data), len(backedUp))
		}
	})

	t.Run("routing profile restored in place", func(t *testing.T) {
		in, rp := aws.String(e.source), aws.String(s.routingProfileID)
		if _, err := e.connect.UpdateRoutingProfileName(ctx, &connect.UpdateRoutingProfileNameInput{
			InstanceId: in, RoutingProfileId: rp, Name: aws.String(seedRoutingProfile),
			Description: aws.String("changed by run " + e.run),
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.connect.DisassociateRoutingProfileQueues(ctx, &connect.DisassociateRoutingProfileQueuesInput{
			InstanceId: in, RoutingProfileId: rp,
			QueueReferences: []types.RoutingProfileQueueReference{
				{QueueId: aws.String(s.queueIDs[seedOddQueue]), Channel: types.ChannelVoice},
			},
			ManualAssignmentQueueReferences: []types.RoutingProfileQueueReference{
				{QueueId: aws.String(s.queueIDs[seedQueue]), Channel: seedManualChannel},
			},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.connect.UpdateRoutingProfileAgentAvailabilityTimer(ctx,
			&connect.UpdateRoutingProfileAgentAvailabilityTimerInput{InstanceId: in, RoutingProfileId: rp,
				AgentAvailabilityTimer: types.AgentAvailabilityTimerTimeSinceLastActivity}); err != nil {
			t.Fatal(err)
		}

		hasManual := func() bool {
			t.Helper()
			found := false
			err := eachPage(ctx, connect.NewListRoutingProfileManualAssignmentQueuesPaginator(e.connect,
				&connect.ListRoutingProfileManualAssignmentQueuesInput{InstanceId: in, RoutingProfileId: rp},
			), func(o *connect.ListRoutingProfileManualAssignmentQueuesOutput) {
				for _, q := range o.RoutingProfileManualAssignmentQueueConfigSummaryList {
					found = found || (aws.ToString(q.QueueId) == s.queueIDs[seedQueue] && q.Channel == seedManualChannel)
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			return found
		}
		// The list can lag the disassociation; a restore that still saw the queue wouldn't put it back
		for i := 0; hasManual(); i++ {
			if i == 6 {
				t.Fatalf("manual assignment queue %q still listed 30 s after it was disassociated", seedQueue)
			}
			time.Sleep(5 * time.Second)
		}

		e.restore(t, e.source, RoutingProfiles, src+"routing-profiles/"+safeFileName(seedRoutingProfile), "")

		got, err := e.connect.DescribeRoutingProfile(ctx, &connect.DescribeRoutingProfileInput{InstanceId: in, RoutingProfileId: rp})
		if err != nil {
			t.Fatal(err)
		}
		if d := aws.ToString(got.RoutingProfile.Description); d != seedDescription {
			t.Errorf("description %q after the restore, want %q", d, seedDescription)
		}
		if timer := got.RoutingProfile.AgentAvailabilityTimer; timer != seedAvailabilityTimer {
			t.Errorf("agent availability timer %q after the restore, want %q", timer, seedAvailabilityTimer)
		}
		if !hasManual() {
			t.Errorf("manual assignment queue %q for %s not back after the restore", seedQueue, seedManualChannel)
		}
		var queues []string
		err = eachPage(ctx, connect.NewListRoutingProfileQueuesPaginator(e.connect, &connect.ListRoutingProfileQueuesInput{
			InstanceId: in, RoutingProfileId: rp,
		}), func(o *connect.ListRoutingProfileQueuesOutput) {
			for _, q := range o.RoutingProfileQueueConfigSummaryList {
				queues = append(queues, aws.ToString(q.QueueName))
			}
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, q := range []string{seedQueue, seedOddQueue} {
			if !slices.Contains(queues, q) {
				t.Errorf("queue %q not in the profile after the restore: %q", q, queues)
			}
		}
	})

	t.Run("queue restored in place", func(t *testing.T) {
		in, q := aws.String(e.source), aws.String(s.queueIDs[seedOddQueue])
		key := src + "queues/" + safeFileName(seedOddQueue)
		var want queueBackup
		if err := decodeBackup(e.get(t, key), &want); err != nil {
			t.Fatal(err)
		}
		if want.Queue == nil {
			t.Fatalf("no queue in %s", key)
		}

		// Change every field restore puts back (the hours to the seeded child hours, and an outbound caller ID name,
		// which restore must clear when the backup has none), and take a quick connect off
		otherHours, err := findOrCreateHours(ctx, e.connect, in, seedChildHours)
		if err != nil {
			t.Fatal(err)
		}
		if otherHours == aws.ToString(want.Queue.HoursOfOperationId) {
			otherHours = s.hoursID
		}
		maxContacts := int32(3)
		if m := want.Queue.MaxContacts; m != nil && *m == maxContacts {
			maxContacts++
		}
		status := types.QueueStatusDisabled
		if want.Queue.Status == status {
			status = types.QueueStatusEnabled
		}
		// If this fails, the next run's seeder puts the queue back (resetQueue)
		for _, change := range []func() error{
			func() error {
				_, err := e.connect.UpdateQueueName(ctx, &connect.UpdateQueueNameInput{InstanceId: in, QueueId: q,
					Name: aws.String(seedOddQueue), Description: aws.String("changed by run " + e.run)})
				return err
			},
			func() error {
				_, err := e.connect.UpdateQueueHoursOfOperation(ctx, &connect.UpdateQueueHoursOfOperationInput{
					InstanceId: in, QueueId: q, HoursOfOperationId: aws.String(otherHours)})
				return err
			},
			func() error {
				_, err := e.connect.UpdateQueueOutboundCallerConfig(ctx, &connect.UpdateQueueOutboundCallerConfigInput{
					InstanceId: in, QueueId: q,
					OutboundCallerConfig: &types.OutboundCallerConfig{OutboundCallerIdName: aws.String("changed by run " + e.run)}})
				return err
			},
			func() error {
				_, err := e.connect.UpdateQueueMaxContacts(ctx, &connect.UpdateQueueMaxContactsInput{InstanceId: in,
					QueueId: q, MaxContacts: aws.Int32(maxContacts)})
				return err
			},
			func() error {
				_, err := e.connect.UpdateQueueStatus(ctx, &connect.UpdateQueueStatusInput{InstanceId: in, QueueId: q,
					Status: status})
				return err
			},
			func() error {
				_, err := e.connect.DisassociateQueueQuickConnects(ctx, &connect.DisassociateQueueQuickConnectsInput{
					InstanceId: in, QueueId: q, QuickConnectIds: []string{s.quickConnectIDs[seedUserQC]}})
				return err
			},
		} {
			if err := change(); err != nil {
				t.Fatal(err)
			}
		}

		e.restore(t, e.source, Queues, key, "")

		got, err := e.connect.DescribeQueue(ctx, &connect.DescribeQueueInput{InstanceId: in, QueueId: q})
		if err != nil {
			t.Fatal(err)
		}
		g, w := got.Queue, want.Queue
		for _, f := range []struct {
			name      string
			got, want any
		}{
			{"name", aws.ToString(g.Name), aws.ToString(w.Name)},
			{"description", aws.ToString(g.Description), aws.ToString(w.Description)},
			{"hours", aws.ToString(g.HoursOfOperationId), aws.ToString(w.HoursOfOperationId)},
			{"max contacts", aws.ToInt32(g.MaxContacts), aws.ToInt32(w.MaxContacts)},
			{"status", g.Status, w.Status},
			{"outbound caller config", callerConfig(g.OutboundCallerConfig), callerConfig(w.OutboundCallerConfig)},
		} {
			if !reflect.DeepEqual(f.got, f.want) {
				t.Errorf("%s %v after the restore, want %v", f.name, f.got, f.want)
			}
		}
		var ids []string
		err = eachPage(ctx, connect.NewListQueueQuickConnectsPaginator(e.connect, &connect.ListQueueQuickConnectsInput{
			InstanceId: in, QueueId: q,
		}), func(o *connect.ListQueueQuickConnectsOutput) {
			ids = append(ids, quickConnectIDs(o.QuickConnectSummaryList)...)
		})
		if err != nil {
			t.Fatal(err)
		}
		wantIDs := quickConnectIDs(want.QuickConnects)
		if !reflect.DeepEqual(slices.Sorted(slices.Values(ids)), slices.Sorted(slices.Values(wantIDs))) {
			t.Errorf("quick connects %q after the restore, want %q", ids, wantIDs)
		}
	})

	t.Run("quick connect restored in place", func(t *testing.T) {
		in := aws.String(e.source)
		key := src + "quick-connects/" + safeFileName(seedQuickConnect)
		var want types.QuickConnect
		if err := decodeBackup(e.get(t, key), &want); err != nil {
			t.Fatal(err)
		}
		if want.QuickConnectConfig == nil || want.QuickConnectConfig.QueueConfig == nil {
			t.Fatalf("no queue config in %s", key)
		}
		id := want.QuickConnectId
		// The seeder leaves a quick connect it finds as it is, so a failed restore's changes are put back here
		t.Cleanup(func() {
			if _, err := e.connect.UpdateQuickConnectName(ctx, &connect.UpdateQuickConnectNameInput{InstanceId: in,
				QuickConnectId: id, Name: want.Name, Description: want.Description}); err != nil {
				t.Errorf("put the quick connect's name back: %v", err)
			}
			if _, err := e.connect.UpdateQuickConnectConfig(ctx, &connect.UpdateQuickConnectConfigInput{InstanceId: in,
				QuickConnectId: id, QuickConnectConfig: want.QuickConnectConfig}); err != nil {
				t.Errorf("put the quick connect's config back: %v", err)
			}
		})

		// Point it at the other queue and change its description
		changed := *want.QuickConnectConfig
		queueConfig := *changed.QueueConfig
		queueConfig.QueueId = aws.String(s.queueIDs[seedOddQueue])
		changed.QueueConfig = &queueConfig
		if _, err := e.connect.UpdateQuickConnectName(ctx, &connect.UpdateQuickConnectNameInput{InstanceId: in,
			QuickConnectId: id, Name: want.Name, Description: aws.String("changed by run " + e.run)}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.connect.UpdateQuickConnectConfig(ctx, &connect.UpdateQuickConnectConfigInput{InstanceId: in,
			QuickConnectId: id, QuickConnectConfig: &changed}); err != nil {
			t.Fatal(err)
		}

		e.restore(t, e.source, QuickConnects, key, "")

		got, err := e.connect.DescribeQuickConnect(ctx, &connect.DescribeQuickConnectInput{InstanceId: in, QuickConnectId: id})
		if err != nil {
			t.Fatal(err)
		}
		g := got.QuickConnect
		if g == nil || g.QuickConnectConfig == nil || g.QuickConnectConfig.QueueConfig == nil {
			t.Fatalf("no queue config described after the restore: %+v", g)
		}
		for _, f := range []struct{ name, got, want string }{
			{"name", aws.ToString(g.Name), aws.ToString(want.Name)},
			{"description", aws.ToString(g.Description), aws.ToString(want.Description)},
			{"type", string(g.QuickConnectConfig.QuickConnectType), string(want.QuickConnectConfig.QuickConnectType)},
			{"queue", aws.ToString(g.QuickConnectConfig.QueueConfig.QueueId), aws.ToString(want.QuickConnectConfig.QueueConfig.QueueId)},
			{"flow", aws.ToString(g.QuickConnectConfig.QueueConfig.ContactFlowId),
				aws.ToString(want.QuickConnectConfig.QueueConfig.ContactFlowId)},
		} {
			if f.got != f.want {
				t.Errorf("%s %q after the restore, want %q", f.name, f.got, f.want)
			}
		}
	})

	t.Run("flow module restored in place", func(t *testing.T) {
		key := src + "flows-module/" + safeFileName(seedModule)
		var want types.ContactFlowModule
		if err := decodeBackup(e.get(t, key), &want); err != nil {
			t.Fatal(err)
		}
		in, mod := aws.String(e.source), want.Id
		if _, err := e.connect.UpdateContactFlowModuleMetadata(ctx, &connect.UpdateContactFlowModuleMetadataInput{
			InstanceId: in, ContactFlowModuleId: mod, Description: aws.String("changed by run " + e.run),
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.connect.UpdateContactFlowModuleContent(ctx, &connect.UpdateContactFlowModuleContentInput{
			InstanceId: in, ContactFlowModuleId: mod, Content: aws.String(changedModuleContent),
		}); err != nil {
			t.Fatal(err)
		}

		e.restore(t, e.source, FlowModules, key, "")

		got, err := e.connect.DescribeContactFlowModule(ctx, &connect.DescribeContactFlowModuleInput{
			InstanceId: in, ContactFlowModuleId: mod,
		})
		if err != nil {
			t.Fatal(err)
		}
		g := got.ContactFlowModule
		for _, f := range []struct {
			name      string
			got, want any
		}{
			{"name", aws.ToString(g.Name), aws.ToString(want.Name)},
			{"description", aws.ToString(g.Description), aws.ToString(want.Description)},
			{"state", g.State, want.State},
			{"content", contentLogic(t, aws.ToString(g.Content)), contentLogic(t, aws.ToString(want.Content))},
		} {
			if !reflect.DeepEqual(f.got, f.want) {
				t.Errorf("%s %v after the restore, want %v", f.name, f.got, f.want)
			}
		}
	})

	// A module archived in the instance: a list leaves it out unless it's asked for archived ones, and Connect refuses any
	// change to it until it's active. Its backup may be archived or not.
	t.Run("archived flow module restored in place", func(t *testing.T) {
		name := "cbit-archived-module"
		in := aws.String(e.source)
		if err := deleteModule(ctx, e.connect, in, name); err != nil {
			t.Fatal(err)
		}
		e.restore(t, e.source, FlowModules, src+"flows-module/"+safeFileName(seedModule), name)
		t.Cleanup(func() {
			if err := deleteModule(context.Background(), e.connect, in, name); err != nil {
				t.Errorf("delete %s: %v", name, err)
			}
		})
		// As a backup lists them
		find := func() (id *string) {
			if err := eachPage(ctx, listModules(e.connect, in), func(o *connect.ListContactFlowModulesOutput) {
				for _, m := range o.ContactFlowModulesSummaryList {
					if aws.ToString(m.Name) == name {
						id = m.Id
					}
				}
			}); err != nil || id == nil {
				t.Fatalf("list %s: %v, %v", name, aws.ToString(id), err)
			}
			return id
		}
		id := find()
		archive := func() {
			if _, err := e.connect.UpdateContactFlowModuleMetadata(ctx, &connect.UpdateContactFlowModuleMetadataInput{
				InstanceId: in, ContactFlowModuleId: id, State: types.ContactFlowModuleStateArchived,
			}); err != nil {
				t.Fatal(err)
			}
		}
		archive()
		find()
		// An archived one's file in a backup is named for it, so its name mustn't be another's too
		var duplicate *types.DuplicateResourceException
		if out, err := e.connect.CreateContactFlowModule(ctx, &connect.CreateContactFlowModuleInput{
			InstanceId: in, Name: aws.String(name), Content: aws.String(moduleContent)}); !errors.As(err, &duplicate) {
			t.Errorf("make a module of the archived one's name: %v, want it refused as a duplicate", err)
			if err == nil {
				if _, err := e.connect.DeleteContactFlowModule(ctx, &connect.DeleteContactFlowModuleInput{InstanceId: in, ContactFlowModuleId: out.Id}); err != nil {
					t.Error(err)
				}
			}
		}
		// What a backup reads of it besides
		if err := eachPage(ctx, connect.NewListContactFlowModuleAliasesPaginator(e.connect, &connect.ListContactFlowModuleAliasesInput{
			InstanceId: in, ContactFlowModuleId: id}), func(*connect.ListContactFlowModuleAliasesOutput) {}); err != nil {
			t.Errorf("list the archived module's aliases: %v", err)
		}
		if err := eachPage(ctx, connect.NewListContactFlowModuleVersionsPaginator(versionLister{e.connect}, &connect.ListContactFlowModuleVersionsInput{
			InstanceId: in, ContactFlowModuleId: id}), func(*connect.ListContactFlowModuleVersionsOutput) {}); err != nil {
			t.Errorf("list the archived module's versions: %v", err)
		}
		describe := func() *types.ContactFlowModule {
			out, err := e.connect.DescribeContactFlowModule(ctx, &connect.DescribeContactFlowModuleInput{InstanceId: in, ContactFlowModuleId: id})
			if err != nil {
				t.Fatal(err)
			}
			return out.ContactFlowModule
		}
		t.Logf("Connect describes its state as %q", describe().State)
		for _, state := range []types.ContactFlowModuleState{types.ContactFlowModuleStateArchived, types.ContactFlowModuleStateActive} {
			want := *describe()
			want.State = state
			want.Content = aws.String(changedModuleContent)
			want.Description = aws.String("backed up " + string(state))
			want.Tags = map[string]string{"cbit-archived": string(state)}
			fw := &FileWriter{BasePath: t.TempDir()}
			if err := fw.init(e.source); err != nil {
				t.Fatal(err)
			}
			if err := fw.write(want); err != nil {
				t.Fatal(err)
			}
			cr := ConnectRestore{ConnectInstanceId: in, Config: e.cfg, Element: FlowModules, ConnectSvc: e.connect, S3Svc: e.s3,
				Source: filepath.Join(fw.path, string(FlowModules), safeFileName(name))}
			if err := cr.Restore(ctx); err != nil {
				t.Errorf("restore, %s in the backup: %v", state, err)
				continue
			}
			got := describe()
			if stateArchived(got.State) != stateArchived(state) || aws.ToString(got.Description) != *want.Description || got.Tags["cbit-archived"] != string(state) ||
				!reflect.DeepEqual(contentLogic(t, aws.ToString(got.Content)), contentLogic(t, changedModuleContent)) {
				t.Errorf("%s in the backup: state %s, description %q, tags %v and content %s after the restore", state, got.State,
					aws.ToString(got.Description), got.Tags, aws.ToString(got.Content))
			}
		}
	})

	// An archived flow: only a search finds it, and Connect refuses any change to it until it's active
	t.Run("archived flow listed, and restored in place", func(t *testing.T) {
		name, in := "cbit-archived-flow", aws.String(e.source)
		// As a backup lists them. A search may take a while to see a change.
		find := func(archived bool) string {
			for try := 0; ; try++ {
				var id string
				if err := eachPage(ctx, listFlows(e.connect, in), func(o *connect.ListContactFlowsOutput) {
					for _, f := range o.ContactFlowSummaryList {
						if aws.ToString(f.Name) == name && stateArchived(f.ContactFlowState) == archived {
							id = aws.ToString(f.Id)
						}
					}
				}); err != nil {
					t.Fatal(err)
				}
				if id != "" || try == 12 {
					t.Logf("archived %v: found %v after %d waits of 5 seconds", archived, id != "", try)
					return id
				}
				time.Sleep(5 * time.Second)
			}
		}
		remove := func(ctx context.Context, id string) error {
			_, err := e.connect.DeleteContactFlow(ctx, &connect.DeleteContactFlowInput{InstanceId: in, ContactFlowId: aws.String(id)})
			if notFound(err) { // a search may still have a deleted one
				return nil
			}
			return err
		}
		// A run that was stopped may have left one, archived or not
		if err := eachPage(ctx, listFlows(e.connect, in), func(o *connect.ListContactFlowsOutput) {
			for _, f := range o.ContactFlowSummaryList {
				if aws.ToString(f.Name) == name {
					if err := remove(ctx, aws.ToString(f.Id)); err != nil {
						t.Error(err)
					}
				}
			}
		}); err != nil {
			t.Fatal(err)
		}
		e.restore(t, e.source, Flows, src+"flows/"+safeFileName(seedPlainFlow), name)
		id := find(false)
		if id == "" {
			t.Fatalf("%s isn't listed", name)
		}
		t.Cleanup(func() {
			if err := remove(context.Background(), id); err != nil {
				t.Errorf("delete %s: %v", name, err)
			}
		})
		describe := func() types.ContactFlow {
			out, err := e.connect.DescribeContactFlow(ctx, &connect.DescribeContactFlowInput{InstanceId: in, ContactFlowId: aws.String(id)})
			if err != nil {
				t.Fatal(err)
			}
			return *out.ContactFlow
		}
		want := describe()
		if _, err := e.connect.UpdateContactFlowMetadata(ctx, &connect.UpdateContactFlowMetadataInput{
			InstanceId: in, ContactFlowId: aws.String(id), ContactFlowState: types.ContactFlowStateArchived,
		}); err != nil {
			t.Fatal(err)
		}
		if got := find(true); got != id {
			t.Errorf("the archived flow in the list a backup reads: %q, want %q", got, id)
		}
		t.Logf("Connect describes its state as %q", describe().State)
		if err := eachPage(ctx, connect.NewListContactFlowAliasesPaginator(e.connect, &connect.ListContactFlowAliasesInput{
			InstanceId: in, ContactFlowId: aws.String(id)}), func(*connect.ListContactFlowAliasesOutput) {}); err != nil {
			t.Errorf("list the archived flow's aliases: %v", err)
		}
		if err := eachPage(ctx, connect.NewListContactFlowVersionsPaginator(versionLister{e.connect}, &connect.ListContactFlowVersionsInput{
			InstanceId: in, ContactFlowId: aws.String(id)}), func(*connect.ListContactFlowVersionsOutput) {}); err != nil {
			t.Errorf("list the archived flow's versions: %v", err)
		}
		// An archived one's file in a backup is named for it, so its name mustn't be another's too
		var duplicate *types.DuplicateResourceException
		if out, err := e.connect.CreateContactFlow(ctx, &connect.CreateContactFlowInput{
			InstanceId: in, Name: aws.String(name), Content: want.Content, Type: want.Type}); !errors.As(err, &duplicate) {
			t.Errorf("make a flow of the archived one's name: %v, want it refused as a duplicate", err)
			if err == nil {
				if err := remove(ctx, aws.ToString(out.ContactFlowId)); err != nil {
					t.Error(err)
				}
			}
		}
		want.Tags = map[string]string{"cbit-archived": "yes"}
		fw := &FileWriter{BasePath: t.TempDir()}
		if err := fw.init(e.source); err != nil {
			t.Fatal(err)
		}
		if err := fw.write(want); err != nil {
			t.Fatal(err)
		}
		cr := ConnectRestore{ConnectInstanceId: in, Config: e.cfg, Element: Flows, ConnectSvc: e.connect, S3Svc: e.s3,
			Source: filepath.Join(fw.path, string(Flows), safeFileName(name))}
		if err := cr.Restore(ctx); err != nil {
			t.Fatalf("restore the archived flow: %v", err)
		}
		if got := describe(); !stateArchived(got.State) || got.Tags["cbit-archived"] != "yes" ||
			!reflect.DeepEqual(contentLogic(t, aws.ToString(got.Content)), contentLogic(t, aws.ToString(want.Content))) {
			t.Errorf("after the restore: state %s, tags %v, content %s", got.State, got.Tags, aws.ToString(got.Content))
		}
	})

	t.Run("user restored in place", func(t *testing.T) {
		in, user := aws.String(e.source), aws.String(s.userID)
		if _, err := e.connect.UpdateUserIdentityInfo(ctx, &connect.UpdateUserIdentityInfoInput{
			InstanceId: in, UserId: user,
			IdentityInfo: &types.UserIdentityInfo{FirstName: aws.String("Changed"), LastName: aws.String("Agent")},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.connect.UpdateUserProficiencies(ctx, &connect.UpdateUserProficienciesInput{
			InstanceId: in, UserId: user, UserProficiencies: []types.UserProficiency{{
				AttributeName: aws.String(seedPredefined), AttributeValue: aws.String(seedProficiencyValue),
				Level: aws.Float32(seedProficiencyLevel + 1),
			}},
		}); err != nil {
			t.Fatal(err)
		}

		// Per-channel settings and the hierarchy group (https://github.com/sethkor/connect-backup/issues/265)
		userConfig := func() types.User {
			got, err := e.connect.DescribeUser(ctx, &connect.DescribeUserInput{InstanceId: in, UserId: user})
			if err != nil {
				t.Fatal(err)
			}
			return *got.User
		}
		before := userConfig()
		if _, err := e.connect.UpdateUserConfig(ctx, &connect.UpdateUserConfigInput{InstanceId: in, UserId: user,
			// Tasks have no limit, a time of 0, in the backup
			AfterContactWorkConfigs: []types.AfterContactWorkConfigPerChannel{
				{Channel: types.ChannelChat, AfterContactWorkConfig: &types.AfterContactWorkConfig{AfterContactWorkTimeLimit: 50}},
				{Channel: types.ChannelTask, AfterContactWorkConfig: &types.AfterContactWorkConfig{AfterContactWorkTimeLimit: 20}},
			},
			AutoAcceptConfigs: []types.AutoAcceptConfig{{Channel: types.ChannelTask, AutoAccept: true}},
			PersistentConnectionConfigs: []types.PersistentConnectionConfig{{Channel: types.ChannelVoice,
				PersistentConnection: aws.Bool(false)}},
			VoiceEnhancementConfigs: []types.VoiceEnhancementConfig{{Channel: types.ChannelVoice,
				VoiceEnhancementMode: types.VoiceEnhancementModeNoiseSuppression}},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.connect.UpdateUserHierarchy(ctx, &connect.UpdateUserHierarchyInput{InstanceId: in, UserId: user}); err != nil {
			t.Fatal(err)
		}

		e.restore(t, e.source, Users, src+"users/"+safeFileName(seedUser), "")

		// By channel, as Connect promises no order
		channelSettings := func(u types.User) map[string]any {
			m := map[string]any{}
			for _, c := range u.AfterContactWorkConfigs {
				m["after contact work, "+string(c.Channel)] = c
			}
			for _, c := range u.AutoAcceptConfigs {
				m["auto-accept, "+string(c.Channel)] = c
			}
			for _, c := range u.PersistentConnectionConfigs {
				m["persistent connection, "+string(c.Channel)] = c
			}
			for _, c := range u.PhoneNumberConfigs {
				m["phone, "+string(c.Channel)] = c
			}
			for _, c := range voiceEnhancement(u) {
				m["voice enhancement, "+string(c.Channel)] = c
			}
			return m
		}
		sameSettings := func(what string, got types.User) {
			t.Helper()
			if !reflect.DeepEqual(channelSettings(got), channelSettings(before)) {
				t.Errorf("%s has not the backup's per-channel settings", what)
			}
			if aws.ToString(got.HierarchyGroupId) != aws.ToString(before.HierarchyGroupId) {
				t.Errorf("%s isn't in the backup's hierarchy group", what)
			}
		}
		sameSettings("the restored user", userConfig())

		// A copy, which Connect makes only without a password, as the instance's identity is SAML
		// (https://github.com/sethkor/connect-backup/issues/266). The seeder deletes one a stopped run left.
		findCopy := func() string {
			id := ""
			err := eachPage(ctx, connect.NewListUsersPaginator(e.connect, &connect.ListUsersInput{InstanceId: in}),
				func(o *connect.ListUsersOutput) {
					for _, u := range o.UserSummaryList {
						if aws.ToString(u.Username) == seedUserCopy {
							id = aws.ToString(u.Id)
						}
					}
				})
			if err != nil {
				t.Error(err)
			}
			return id
		}
		defer func() { // whatever the restore came to
			if id := findCopy(); id != "" {
				if _, err := e.connect.DeleteUser(ctx, &connect.DeleteUserInput{InstanceId: in, UserId: aws.String(id)}); err != nil {
					t.Errorf("delete the user's copy: %v", err)
				}
			}
		}()
		e.restore(t, e.source, Users, src+"users/"+safeFileName(seedUser), seedUserCopy)
		made, err := e.connect.DescribeUser(ctx, &connect.DescribeUserInput{InstanceId: in, UserId: aws.String(findCopy())})
		if err != nil {
			t.Fatal(err)
		}
		sameSettings("the user's copy", *made.User)

		var level float32
		err = eachPage(ctx, connect.NewListUserProficienciesPaginator(e.connect, &connect.ListUserProficienciesInput{
			InstanceId: in, UserId: user,
		}), func(o *connect.ListUserProficienciesOutput) {
			for _, p := range o.UserProficiencyList {
				if aws.ToString(p.AttributeName) == seedPredefined && aws.ToString(p.AttributeValue) == seedProficiencyValue {
					level = aws.ToFloat32(p.Level)
				}
			}
		})
		if err != nil {
			t.Fatal(err)
		}
		if level != seedProficiencyLevel {
			t.Errorf("proficiency level %v after the restore, want %v", level, seedProficiencyLevel)
		}

		got, err := e.connect.DescribeUser(ctx, &connect.DescribeUserInput{InstanceId: in, UserId: user})
		if err != nil {
			t.Fatal(err)
		}
		if n := aws.ToString(got.User.IdentityInfo.FirstName); n != seedUserFirstName {
			t.Errorf("first name %q after the restore, want %q", n, seedUserFirstName)
		}
	})

	// Rules and evaluation forms (https://github.com/sethkor/connect-backup/issues/120): the seeded rule, saved as a
	// draft, is published again; the seeded form, given a new active version with another description, gets the
	// backed-up one back as a newer version
	t.Run("rule restored in place", func(t *testing.T) {
		if s.ruleSkipped != "" || e.denied[string(Rules)+"/"] {
			t.Skip("the rule wasn't seeded or backed up (logged above)")
		}
		in, id := aws.String(e.source), aws.String(s.ruleID)
		_, err := e.connect.UpdateRule(ctx, &connect.UpdateRuleInput{
			InstanceId: in, RuleId: id, Name: aws.String(seedRule), Function: aws.String(seedRuleFunction(s.queueIDs[seedQueue])),
			Actions: []types.RuleAction{{ActionType: types.ActionTypeAssignContactCategory,
				AssignContactCategoryAction: &types.AssignContactCategoryActionDefinition{}}},
			PublishStatus: types.RulePublishStatusDraft,
		})
		if err != nil {
			t.Fatal(err)
		}

		e.restore(t, e.source, Rules, src+string(Rules)+"/"+safeFileName(seedRule), "")

		got, err := e.connect.DescribeRule(ctx, &connect.DescribeRuleInput{InstanceId: in, RuleId: id})
		if err != nil {
			t.Fatal(err)
		}
		if got.Rule.PublishStatus != types.RulePublishStatusPublished ||
			!strings.Contains(aws.ToString(got.Rule.Function), s.queueIDs[seedQueue]) {
			t.Errorf("rule after the restore: %q, conditions naming the seeded queue: %v; want %q, true",
				got.Rule.PublishStatus, strings.Contains(aws.ToString(got.Rule.Function), s.queueIDs[seedQueue]),
				types.RulePublishStatusPublished)
		}
	})

	t.Run("evaluation form restored in place", func(t *testing.T) {
		if s.formSkipped != "" || e.denied[string(EvaluationForms)+"/"] {
			t.Skip("the evaluation form wasn't seeded or backed up (logged above)")
		}
		in, id := aws.String(e.source), aws.String(s.evaluationFormID)
		latest, err := e.connect.DescribeEvaluationForm(ctx, &connect.DescribeEvaluationFormInput{
			InstanceId: in, EvaluationFormId: id,
		})
		if err != nil {
			t.Fatal(err)
		}
		changed, err := e.connect.UpdateEvaluationForm(ctx, &connect.UpdateEvaluationFormInput{
			InstanceId: in, EvaluationFormId: id, EvaluationFormVersion: latest.EvaluationForm.EvaluationFormVersion,
			CreateNewVersion: aws.Bool(latest.EvaluationForm.Locked), Title: aws.String(seedEvaluationForm),
			Description: aws.String("changed by run " + e.run), Items: seedFormItems(),
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.connect.ActivateEvaluationForm(ctx, &connect.ActivateEvaluationFormInput{
			InstanceId: in, EvaluationFormId: id, EvaluationFormVersion: changed.EvaluationFormVersion,
		}); err != nil {
			t.Fatal(err)
		}

		e.restore(t, e.source, EvaluationForms, src+string(EvaluationForms)+"/"+safeFileName(s.evaluationFormID), "")

		var active *int32
		err = eachPage(ctx, connect.NewListEvaluationFormsPaginator(e.connect, &connect.ListEvaluationFormsInput{InstanceId: in}),
			func(o *connect.ListEvaluationFormsOutput) {
				for _, f := range o.EvaluationFormSummaryList {
					if aws.ToString(f.EvaluationFormId) == s.evaluationFormID {
						active = f.ActiveVersion
					}
				}
			})
		if err != nil {
			t.Fatal(err)
		}
		if active == nil || *active <= changed.EvaluationFormVersion {
			t.Fatalf("active version %v after the restore, want one newer than the changed version %d", active,
				changed.EvaluationFormVersion)
		}
		got, err := e.connect.DescribeEvaluationForm(ctx, &connect.DescribeEvaluationFormInput{
			InstanceId: in, EvaluationFormId: id, EvaluationFormVersion: active,
		})
		if err != nil {
			t.Fatal(err)
		}
		if d := aws.ToString(got.EvaluationForm.Description); d != seedDescription || !seededFormItems(got.EvaluationForm.Items) {
			t.Errorf("active version's description %q and seeded items %v, want %q and true", d,
				seededFormItems(got.EvaluationForm.Items), seedDescription)
		}
	})

	// What the API reference leaves open: whether AsDraft gives an ordinary draft, one that can still be activated,
	// and whether Connect takes a weight of 0 sent as such (evaluation_form_scores.go; that it's sent is the unit
	// tests' to check, since the SDK reads a missing weight as 0 too)
	for _, mode := range []types.EvaluationFormScoringMode{
		types.EvaluationFormScoringModeQuestionOnly, types.EvaluationFormScoringModeSectionOnly,
	} {
		t.Run("scored draft evaluation form restored, "+string(mode), func(t *testing.T) {
			if s.formSkipped != "" || e.denied[string(EvaluationForms)+"/"] {
				t.Skip("the evaluation form wasn't seeded or backed up (logged above)")
			}
			in := aws.String(e.source)
			var form types.EvaluationForm
			decode(t, e.get(t, src+string(EvaluationForms)+"/"+safeFileName(s.evaluationFormID)), &form)
			form.Status, form.Items = types.EvaluationFormVersionStatusDraft, seedScoredItems(mode)
			form.ScoringStrategy = &types.EvaluationFormScoringStrategy{
				Mode: mode, Status: types.EvaluationFormScoringStatusEnabled,
			}
			key := path.Join(e.run, "scored-form-"+string(mode))
			put := func() {
				t.Helper()
				body, err := encodeBackup(form)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := e.s3.PutObject(ctx, &s3.PutObjectInput{
					Bucket: aws.String(e.bucket), Key: aws.String(key), Body: bytes.NewReader(body),
				}); err != nil {
					t.Fatal(err)
				}
			}
			title := seedFormCopy + string(mode) + " " + e.run
			find := func() *types.EvaluationFormSummary {
				t.Helper()
				var found *types.EvaluationFormSummary
				if err := eachPage(ctx, connect.NewListEvaluationFormsPaginator(e.connect,
					&connect.ListEvaluationFormsInput{InstanceId: in}), func(o *connect.ListEvaluationFormsOutput) {
					for _, f := range o.EvaluationFormSummaryList {
						if aws.ToString(f.Title) == title {
							found = &f
						}
					}
				}); err != nil {
					t.Fatal(err)
				}
				return found
			}
			var id *string
			// check is that version is an ordinary draft, which Connect activates, with the form's weights and scores
			check := func(version int32) {
				t.Helper()
				out, err := e.connect.DescribeEvaluationForm(ctx, &connect.DescribeEvaluationFormInput{
					InstanceId: in, EvaluationFormId: id, EvaluationFormVersion: aws.Int32(version),
				})
				if err != nil {
					t.Fatal(err)
				}
				if out.EvaluationForm.Status != types.EvaluationFormVersionStatusDraft {
					t.Errorf("version %d is %s, want a draft", version, out.EvaluationForm.Status)
				}
				if got, want := formWeights(out.EvaluationForm.Items), formWeights(form.Items); !slices.Equal(got, want) {
					t.Errorf("version %d's weights and scores are %v, want %v", version, got, want)
				}
				if _, err := e.connect.ActivateEvaluationForm(ctx, &connect.ActivateEvaluationFormInput{
					InstanceId: in, EvaluationFormId: id, EvaluationFormVersion: version,
				}); err != nil {
					t.Errorf("activate the restored draft, version %d: %v", version, err)
				}
			}

			t.Cleanup(func() {
				if id == nil {
					if f := find(); f != nil { // the test stopped before it had the ID
						id = f.EvaluationFormId
					} else {
						return
					}
				}
				if _, err := e.connect.DeleteEvaluationForm(ctx, &connect.DeleteEvaluationFormInput{
					InstanceId: in, EvaluationFormId: id,
				}, func(o *connect.Options) { o.RetryMaxAttempts = 5 }); err != nil {
					t.Errorf("delete %q: %v", title, err)
				}
			})
			put()
			e.restore(t, e.source, EvaluationForms, key, title)
			made := find()
			for try := 1; made == nil && try < 6; try++ { // the list may lag behind the create
				time.Sleep(2 * time.Second)
				made = find()
			}
			if made == nil {
				t.Fatalf("no evaluation form %q after its restore with --create", title)
			}
			id = made.EvaluationFormId
			if made.ActiveVersion != nil {
				t.Errorf("version %d is active after a draft's restore, want none", *made.ActiveVersion)
			}
			check(1)

			// In place, over the version just activated: a new draft, which leaves that one active
			form.EvaluationFormId, form.EvaluationFormArn, form.Title = id, made.EvaluationFormArn, aws.String(title)
			form.Description = aws.String("a draft of run " + e.run)
			put()
			e.restore(t, e.source, EvaluationForms, key, "")
			now := find()
			for try := 1; (now == nil || now.LatestVersion != 2 || now.ActiveVersion == nil) && try < 6; try++ {
				time.Sleep(2 * time.Second)
				now = find()
			}
			if now == nil {
				t.Fatalf("no evaluation form %q after its restore in place", title)
			}
			if active := aws.ToInt32(now.ActiveVersion); now.LatestVersion != 2 || active != 1 {
				t.Fatalf("after a draft's restore in place the latest version is %d and the active one %d, want 2 and 1",
					now.LatestVersion, active)
			}
			check(2)
		})
	}

	t.Run("predefined attribute restored in place", func(t *testing.T) {
		in := aws.String(e.source)
		// A value is added rather than taken away: the seeded user's proficiency names English
		if _, err := e.connect.UpdatePredefinedAttribute(ctx, &connect.UpdatePredefinedAttributeInput{
			InstanceId: in, Name: aws.String(seedPredefined),
			Values: &types.PredefinedAttributeValuesMemberStringList{
				Value: append(slices.Clone(seedPredefinedValues), "changed by run "+e.run),
			},
		}); err != nil {
			t.Fatal(err)
		}

		e.restore(t, e.source, PredefinedAttributes, src+"predefined-attributes/"+safeFileName(seedPredefined), "")

		got, err := e.connect.DescribePredefinedAttribute(ctx, &connect.DescribePredefinedAttributeInput{
			InstanceId: in, Name: aws.String(seedPredefined),
		})
		if err != nil {
			t.Fatal(err)
		}
		values, ok := got.PredefinedAttribute.Values.(*types.PredefinedAttributeValuesMemberStringList)
		if !ok || !slices.Equal(slices.Sorted(slices.Values(values.Value)), slices.Sorted(slices.Values(seedPredefinedValues))) {
			t.Errorf("values after the restore: %+v, want %q", got.PredefinedAttribute.Values, seedPredefinedValues)
		}
	})

	// Task templates and views (https://github.com/sethkor/connect-backup/issues/119)
	t.Run("task template restored in place", func(t *testing.T) {
		if err := s.unseeded[seedStepTaskTemplate]; err != nil || e.denied[string(TaskTemplates)+"/"] {
			t.Skipf("the role is denied seeding or backing up task templates: %v", err)
		}
		in := aws.String(e.source)
		id, err := findTaskTemplate(ctx, e.connect, in, seedTaskTemplate)
		if err != nil {
			t.Fatal(err)
		}
		// Connect refuses a partial update (PropertyValidationException): send the whole template, changed
		seeded, err := e.connect.GetTaskTemplate(ctx, &connect.GetTaskTemplateInput{InstanceId: in, TaskTemplateId: aws.String(id)})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.connect.UpdateTaskTemplate(ctx, &connect.UpdateTaskTemplateInput{
			InstanceId: in, TaskTemplateId: aws.String(id), Name: seeded.Name,
			Description: aws.String("changed by run " + e.run), Status: types.TaskTemplateStatusInactive,
			ContactFlowId: seeded.ContactFlowId, Fields: seeded.Fields,
			Constraints: templateConstraints(seeded.Constraints), Defaults: templateDefaults(seeded.Defaults),
		}); err != nil {
			skipDenied(t, "changing the task template", err)
			t.Fatal(withProperties(err))
		}

		key := src + "task-templates/" + safeFileName(seedTaskTemplate)
		if err := e.tryRestore(ctx, e.source, TaskTemplates, key, ""); err != nil {
			t.Fatalf("restore %s: %v", key, withProperties(err))
		}

		got, err := e.connect.GetTaskTemplate(ctx, &connect.GetTaskTemplateInput{InstanceId: in, TaskTemplateId: aws.String(id)})
		if err != nil {
			t.Fatal(err)
		}
		if aws.ToString(got.Description) != seedDescription || got.Status != types.TaskTemplateStatusActive ||
			aws.ToString(got.ContactFlowId) != s.flowIDs[seedPlainFlow] {
			t.Errorf("after the restore: description %q, status %s, flow %s; want the seeded ones",
				aws.ToString(got.Description), got.Status, aws.ToString(got.ContactFlowId))
		}
	})

	t.Run("edited view restored in place", func(t *testing.T) {
		if err := s.unseeded[seedStepViews]; err != nil || e.denied[string(Views)+"/"] {
			t.Skipf("the role is denied seeding or backing up views: %v", err)
		}
		in := aws.String(e.source)
		id := aws.String(s.viewIDs[seedEditedView])
		// The published content changes too: the restore must publish the backup's, then save its edits over it
		changed := seedViewTemplate("cbit view changed by the test")
		if _, err := e.connect.UpdateViewContent(ctx, &connect.UpdateViewContentInput{
			InstanceId: in, ViewId: id, Content: changed, Status: types.ViewStatusPublished,
		}); err != nil {
			skipDenied(t, "changing the view", err)
			t.Fatal(err)
		}

		key := src + "views/" + safeFileName(seedEditedView)
		if err := e.tryRestore(ctx, e.source, Views, key, ""); err != nil {
			t.Fatalf("restore %s: %v", key, err)
		}

		for qualifier, want := range map[string]*types.ViewInputContent{viewSaved: seedEditedContent, "": seedViewContent} {
			got, err := e.connect.DescribeView(ctx, &connect.DescribeViewInput{InstanceId: in,
				ViewId: aws.String(aws.ToString(id) + qualifier)})
			if err != nil {
				t.Fatalf("describe the view%s: %v", qualifier, err)
			}
			if got.View == nil || !sameViewContent(got.View.Content, want) {
				t.Errorf("view%s after the restore: %+v, want the seeded content", qualifier, got.View)
			}
		}
	})

	t.Run("workspace restored", func(t *testing.T) { testWorkspaceRestore(t, e, s) })
	t.Run("notification restored", func(t *testing.T) { testNotificationRestore(t, e, s) })

	t.Run("agent status restored in place", func(t *testing.T) {
		key := src + "agent-statuses/" + safeFileName(seedAgentStatus)
		var want types.AgentStatus
		decode(t, e.get(t, key), &want)
		in, id := aws.String(e.source), want.AgentStatusId
		// Its display order isn't changed: the seeder couldn't put it back after a stopped run, and the restore sends it
		// as backed up, which is checked below
		if _, err := e.connect.UpdateAgentStatus(ctx, &connect.UpdateAgentStatusInput{
			InstanceId: in, AgentStatusId: id, Description: aws.String("changed by run " + e.run),
			State: types.AgentStatusStateDisabled,
		}); err != nil {
			t.Fatal(err)
		}

		e.restore(t, e.source, AgentStatuses, key, "")
		// The instance's own statuses are left alone: restoring them changes nothing and doesn't fail
		for _, own := range []string{"Available", "Offline"} {
			e.restore(t, e.source, AgentStatuses, src+"agent-statuses/"+safeFileName(own), "")
		}

		got, err := e.connect.DescribeAgentStatus(ctx, &connect.DescribeAgentStatusInput{InstanceId: in, AgentStatusId: id})
		if err != nil {
			t.Fatal(err)
		}
		g := got.AgentStatus
		if aws.ToString(g.Description) != seedDescription || g.State != types.AgentStatusStateEnabled ||
			aws.ToInt32(g.DisplayOrder) != aws.ToInt32(want.DisplayOrder) {
			t.Errorf("after the restore: description %q, state %s, display order %d; want %q, ENABLED, %d",
				aws.ToString(g.Description), g.State, aws.ToInt32(g.DisplayOrder), seedDescription,
				aws.ToInt32(want.DisplayOrder))
		}
	})

	t.Run("security profile restored in place", func(t *testing.T) {
		key := src + "security-profiles/" + safeFileName(seedSecProfile)
		var want securityProfileBackup
		decode(t, e.get(t, key), &want)
		in, id := aws.String(e.source), want.SecurityProfile.Id
		if _, err := e.connect.UpdateSecurityProfile(ctx, &connect.UpdateSecurityProfileInput{
			InstanceId: in, SecurityProfileId: id, Description: aws.String("changed by run " + e.run),
			Permissions: []string{"BasicAgentAccess"},
		}); err != nil {
			t.Fatal(err)
		}

		e.restore(t, e.source, SecurityProfiles, key, "")

		got, err := ConnectBackup{Svc: e.connect, ConnectInstance: types.Instance{Id: in}}.securityProfile(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if d := aws.ToString(got.SecurityProfile.Description); d != seedDescription {
			t.Errorf("description %q after the restore, want %q", d, seedDescription)
		}
		if !sameSet(got.Permissions, want.Permissions) {
			t.Errorf("permissions %q after the restore, want %q", got.Permissions, want.Permissions)
		}
		// Restored again, it matches: nothing to write
		var out bytes.Buffer
		cr := ConnectRestore{ConnectInstanceId: in, Config: e.cfg, Source: "s3://" + e.bucket + "/" + key,
			Element: SecurityProfiles, ConnectSvc: e.connect, S3Svc: e.s3, DryRun: true, Out: &out}
		if err := cr.Restore(ctx); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out.String(), "would call UpdateSecurityProfile") {
			t.Errorf("a restored profile still differs from its backup:\n%s", out.String())
		}
	})

	t.Run("hours of operation restored in place", func(t *testing.T) {
		in, hours := aws.String(e.source), aws.String(s.hoursID)
		key := src + "hours-of-operation/" + safeFileName(seedHours)
		var backedUp hoursBackup
		if err := decodeBackup(e.get(t, key), &backedUp); err != nil {
			t.Fatal(err)
		}
		described, err := e.connect.DescribeHoursOfOperation(ctx, &connect.DescribeHoursOfOperationInput{
			InstanceId: in, HoursOfOperationId: hours,
		})
		if err != nil {
			t.Fatal(err)
		}
		h := described.HoursOfOperation
		if _, err := e.connect.UpdateHoursOfOperation(ctx, &connect.UpdateHoursOfOperationInput{
			InstanceId: in, HoursOfOperationId: hours, Name: h.Name, TimeZone: h.TimeZone, Config: h.Config,
			Description: aws.String("changed by run " + e.run),
		}); err != nil {
			t.Fatal(err)
		}
		// The seeded override changed, an extra one added, and the child hours unlinked
		overrides := listOverrides(t, e, in, hours)
		for _, o := range overrides {
			if aws.ToString(o.Name) != seedOverride {
				continue
			}
			if _, err := e.connect.UpdateHoursOfOperationOverride(ctx, &connect.UpdateHoursOfOperationOverrideInput{
				InstanceId: in, HoursOfOperationId: hours, HoursOfOperationOverrideId: o.HoursOfOperationOverrideId,
				Name: o.Name, Config: o.Config, EffectiveFrom: o.EffectiveFrom, EffectiveTill: o.EffectiveTill,
				Description: aws.String("changed by run " + e.run),
			}); err != nil {
				t.Fatal(err)
			}
		}
		// The seeder deleted any extra override an earlier run left, so the backup must not hold one
		if slices.ContainsFunc(backedUp.Overrides, func(o types.HoursOfOperationOverride) bool {
			return aws.ToString(o.Name) == seedExtraOverride
		}) {
			t.Fatalf("the backup holds %q, which the seeder deletes", seedExtraOverride)
		}
		day := time.Now().UTC().AddDate(2, 0, 0)
		date := aws.String(day.Format(time.DateOnly))
		if _, err := e.connect.CreateHoursOfOperationOverride(ctx, &connect.CreateHoursOfOperationOverrideInput{
			InstanceId: in, HoursOfOperationId: hours, Name: aws.String(seedExtraOverride),
			EffectiveFrom: date, EffectiveTill: date,
			Config: []types.HoursOfOperationOverrideConfig{{
				Day:       types.OverrideDays(strings.ToUpper(day.Weekday().String())),
				StartTime: &types.OverrideTimeSlice{Hours: aws.Int32(13), Minutes: aws.Int32(0)},
				EndTime:   &types.OverrideTimeSlice{Hours: aws.Int32(14), Minutes: aws.Int32(0)},
			}},
		}); err != nil {
			t.Fatal(err)
		}
		for _, c := range backedUp.ChildHours {
			if _, err := e.connect.DisassociateHoursOfOperations(ctx, &connect.DisassociateHoursOfOperationsInput{
				InstanceId: in, HoursOfOperationId: c.Id, ParentHoursOfOperationIds: []string{s.hoursID},
			}); err != nil {
				t.Fatal(err)
			}
		}

		e.restore(t, e.source, HoursOfOperation, key, "")

		described, err = e.connect.DescribeHoursOfOperation(ctx, &connect.DescribeHoursOfOperationInput{
			InstanceId: in, HoursOfOperationId: hours,
		})
		if err != nil {
			t.Fatal(err)
		}
		if got, want := aws.ToString(described.HoursOfOperation.Description), aws.ToString(backedUp.HoursOfOperation.Description); got != want {
			t.Errorf("description %q after the restore, want the backup's %q", got, want)
		}
		// The overrides are the backup's, by name, with the backup's descriptions and dates
		summary := func(o types.HoursOfOperationOverride) string {
			return aws.ToString(o.Name) + "|" + aws.ToString(o.Description) + "|" + aws.ToString(o.EffectiveFrom) + "|" +
				aws.ToString(o.EffectiveTill)
		}
		got := slices.Sorted(slices.Values(mapSlice(listOverrides(t, e, in, hours), summary)))
		want := slices.Sorted(slices.Values(mapSlice(backedUp.Overrides, summary)))
		if !slices.Equal(got, want) {
			t.Errorf("overrides after the restore\n%q\nwant the backup's\n%q", got, want)
		}
		name := func(c types.HoursOfOperationsIdentifier) string { return aws.ToString(c.Name) }
		var children []string
		err = eachPage(ctx, connect.NewListChildHoursOfOperationsPaginator(e.connect, &connect.ListChildHoursOfOperationsInput{
			InstanceId: in, HoursOfOperationId: hours,
		}), func(o *connect.ListChildHoursOfOperationsOutput) {
			children = append(children, mapSlice(o.ChildHoursOfOperationsSummaryList, name)...)
		})
		if err != nil {
			t.Fatal(err)
		}
		if got, want := slices.Sorted(slices.Values(children)), slices.Sorted(slices.Values(mapSlice(backedUp.ChildHours, name))); !slices.Equal(got, want) {
			t.Errorf("child hours %q after the restore, want the backup's %q", got, want)
		}
	})

	t.Run("Lambda functions restored in place", func(t *testing.T) {
		in := aws.String(e.source)
		key := src + "common/lambdas.json"
		var backedUp lambdaStrings
		if err := decodeBackup(e.get(t, key), &backedUp); err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(backedUp, s.functionARN) {
			t.Fatalf("the backup doesn't hold %s", seedFunction)
		}
		// The test function unlinked; put back if the restore doesn't (the seeder also does, next run)
		if _, err := e.connect.DisassociateLambdaFunction(ctx, &connect.DisassociateLambdaFunctionInput{
			InstanceId: in, FunctionArn: aws.String(s.functionARN),
		}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if !slices.Contains(listLambdas(t, e, in), s.functionARN) {
				_, _ = e.connect.AssociateLambdaFunction(context.Background(), &connect.AssociateLambdaFunctionInput{
					InstanceId: in, FunctionArn: aws.String(s.functionARN),
				})
			}
		})
		// Connect's list may lag the disassociate: wait (up to a minute) until it no longer names the function, or the
		// restore would find nothing to do
		for i := 0; slices.Contains(listLambdas(t, e, in), s.functionARN); i++ {
			if i == 12 {
				t.Fatalf("%s still listed a minute after it was disassociated", seedFunction)
			}
			time.Sleep(5 * time.Second)
		}

		e.restore(t, e.source, Lambdas, key, "")

		// The ARNs hold the account ID, which the workflow masks: only counts and the function's name are printed.
		// The list may lag the associate as it lagged the disassociate: wait (up to a minute) for it to match.
		want := slices.Sorted(slices.Values(backedUp))
		got := slices.Sorted(slices.Values(listLambdas(t, e, in)))
		for i := 0; i < 12 && !slices.Equal(got, want); i++ {
			time.Sleep(5 * time.Second)
			got = slices.Sorted(slices.Values(listLambdas(t, e, in)))
		}
		if !slices.Equal(got, want) {
			t.Errorf("%d functions after the restore, want the backup's %d", len(got), len(want))
		}
		if !slices.Contains(got, s.functionARN) {
			t.Errorf("%s isn't associated after the restore", seedFunction)
		}
	})

	// The tests' role may not associate or disassociate bots, so the bots are restored over themselves: the restore
	// must list them, find nothing to change and make no association call (one would be refused)
	t.Run("Lex bots restored in place unchanged", func(t *testing.T) {
		e.restore(t, e.source, LexBots, src+"common/lex-bots.json", "")
		e.restore(t, e.source, LexV2Bots, src+"common/lex-v2-bots.json", "")
	})

	// The integration config is made outside this repo (or is the instance's own defaults), so each file is restored
	// over itself: the restore must list it, find nothing to change and make no change call
	// (a file the backup couldn't write, the role denied its list or the account without the feature, is skipped)
	t.Run("integration config restored in place unchanged", func(t *testing.T) {
		keys := e.keys(t, src)
		for _, element := range []ConnectElement{StorageConfigs, ApprovedOrigins, SecurityKeys, IntegrationAssociations,
			AuthenticationProfiles, AttachedFilesConfigurations} {
			file := "common/" + string(element) + ".json"
			if !slices.Contains(keys, file) {
				t.Logf("%s isn't in the backup: not restored", file)
				continue
			}
			// A dry run first: it must print no change call
			var out bytes.Buffer
			cr := ConnectRestore{ConnectInstanceId: aws.String(e.source), Config: e.cfg, Source: "s3://" + e.bucket + "/" +
				src + file, Element: element, ConnectSvc: e.connect, S3Svc: e.s3, DryRun: true, Out: &out}
			if err := cr.Restore(ctx); err != nil {
				t.Fatalf("dry run of %s: %v", file, err)
			}
			if strings.Contains(out.String(), "would call") {
				t.Errorf("restoring %s over itself would change the instance:\n%s", file, out.String())
			}
			e.restore(t, e.source, element, src+file, "")
		}
	})

	// An approved origin added since the backup is kept by a restore, and removed with --remove-extras
	// (https://github.com/sethkor/connect-backup/issues/159). The role may not associate origins: then it's skipped.
	t.Run("approved origin added since the backup kept, removed with --remove-extras", func(t *testing.T) {
		in, origin := aws.String(e.source), "https://cbit.example.com"
		listed := func() []string {
			var list []string
			err := eachPage(ctx, connect.NewListApprovedOriginsPaginator(e.connect, &connect.ListApprovedOriginsInput{
				InstanceId: in,
			}), func(o *connect.ListApprovedOriginsOutput) { list = append(list, o.Origins...) })
			if err != nil {
				t.Fatal(err)
			}
			return list
		}
		// waitFor polls (up to a minute) until the list does or doesn't hold the origin, as Connect's lists can lag
		waitFor := func(want bool) bool {
			for i := 0; i < 12; i++ {
				if slices.Contains(listed(), origin) == want {
					return true
				}
				time.Sleep(5 * time.Second)
			}
			return false
		}
		key := src + "common/approved-origins.json"
		var backedUp approvedOrigins
		if err := decodeBackup(e.get(t, key), &backedUp); err != nil {
			t.Fatal(err)
		}
		if slices.Contains(backedUp, origin) {
			// A stopped run left it: take it off for the next run, whose backup then won't hold it
			_, _ = e.connect.DisassociateApprovedOrigin(ctx, &connect.DisassociateApprovedOriginInput{
				InstanceId: in, Origin: aws.String(origin),
			})
			t.Skip("the backup holds the test origin a stopped run left: taken off for the next run")
		}
		if _, err := e.connect.AssociateApprovedOrigin(ctx, &connect.AssociateApprovedOriginInput{
			InstanceId: in, Origin: aws.String(origin),
		}); err != nil {
			var denied *types.AccessDeniedException
			if errors.As(err, &denied) {
				// Not the error itself: its message holds the role's ARN
				t.Skip("the role may not associate approved origins (AccessDeniedException)")
			}
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_, _ = e.connect.DisassociateApprovedOrigin(context.Background(), &connect.DisassociateApprovedOriginInput{
				InstanceId: in, Origin: aws.String(origin),
			})
		})
		if !waitFor(true) {
			t.Fatal("the origin added isn't listed a minute later")
		}
		e.restore(t, e.source, ApprovedOrigins, key, "")
		if !slices.Contains(listed(), origin) {
			t.Error("a restore without --remove-extras removed the origin added since the backup")
		}
		cr := ConnectRestore{
			ConnectInstanceId: in, Config: e.cfg, Source: "s3://" + e.bucket + "/" + key, Element: ApprovedOrigins,
			ConnectSvc: e.connect, S3Svc: e.s3, RemoveExtras: true,
		}
		if err := cr.Restore(ctx); err != nil {
			t.Fatalf("restore approved-origins --remove-extras: %v", err)
		}
		if !waitFor(false) {
			t.Error("a restore with --remove-extras left the origin added since the backup")
		}
	})

	// seedAttribute is changed and restored. The tests' role is denied the attributes that take or place calls, which
	// the test leaves alone: the restore updates only an attribute that differs, so it doesn't try them.
	t.Run("instance attributes restored in place", func(t *testing.T) {
		in := aws.String(e.source)
		key := src + "common/attributes.json"
		var backedUp []types.Attribute
		if err := decodeBackup(e.get(t, key), &backedUp); err != nil {
			t.Fatal(err)
		}
		want := map[types.InstanceAttributeType]string{}
		for _, a := range backedUp {
			want[a.AttributeType] = aws.ToString(a.Value)
		}
		was, ok := want[seedAttribute]
		if !ok {
			t.Fatalf("the backup holds no %s", seedAttribute)
		}
		flipped := map[string]string{"true": "false", "false": "true"}[was]
		if flipped == "" {
			t.Fatalf("%s is %q in the backup, want true or false", seedAttribute, was)
		}
		if _, err := e.connect.UpdateInstanceAttribute(ctx, &connect.UpdateInstanceAttributeInput{
			InstanceId: in, AttributeType: seedAttribute, Value: aws.String(flipped),
		}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if listAttributes(t, e, in)[seedAttribute] != was {
				_, _ = e.connect.UpdateInstanceAttribute(context.Background(), &connect.UpdateInstanceAttributeInput{
					InstanceId: in, AttributeType: seedAttribute, Value: aws.String(was),
				})
			}
		})

		e.restore(t, e.source, Attributes, key, "")

		got := listAttributes(t, e, in)
		for typ, v := range want {
			if got[typ] != v {
				t.Errorf("%s is %q after the restore, want the backup's %q", typ, got[typ], v)
			}
		}
	})

	t.Run("user hierarchy restored in place", func(t *testing.T) {
		in, group := aws.String(e.source), aws.String(s.groupIDs[len(s.groupIDs)-1])
		groupName := seedGroups[len(seedGroups)-1]
		structureKey := src + "common/" + string(UserHierarchyStructure) + ".json"
		groupKey := src + string(UserHierarchyGroups) + "/" + safeFileName(groupName)
		var structure types.HierarchyStructure
		if err := decodeBackup(e.get(t, structureKey), &structure); err != nil {
			t.Fatal(err)
		}
		var backedUp types.HierarchyGroup
		if err := decodeBackup(e.get(t, groupKey), &backedUp); err != nil {
			t.Fatal(err)
		}
		if aws.ToString(backedUp.Id) != *group || structure.LevelThree == nil {
			t.Fatalf("%s isn't the seeded group, or %s has no third level", groupKey, structureKey)
		}
		// The seeder puts both back on the next run too; this does it now if the test stops before its restores
		t.Cleanup(func() {
			if !t.Failed() {
				return
			}
			bg := context.Background()
			if _, err := e.connect.UpdateUserHierarchyGroupName(bg, &connect.UpdateUserHierarchyGroupNameInput{
				InstanceId: in, HierarchyGroupId: group, Name: aws.String(groupName),
			}); err != nil {
				t.Logf("putting the group's name back: %v", err)
			}
			if _, err := e.connect.UpdateUserHierarchyStructure(bg, &connect.UpdateUserHierarchyStructureInput{
				InstanceId: in, HierarchyStructure: hierarchyUpdate(structure, ""),
			}); err != nil {
				t.Logf("putting the hierarchy's level names back: %v", err)
			}
		})

		// Rename the third level and the group in it. Every level is sent: Connect removes one left out, and refuses
		// to for a level that has groups.
		if _, err := e.connect.UpdateUserHierarchyStructure(ctx, &connect.UpdateUserHierarchyStructureInput{
			InstanceId: in, HierarchyStructure: hierarchyUpdate(structure, seedChangedSuffix),
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.connect.UpdateUserHierarchyGroupName(ctx, &connect.UpdateUserHierarchyGroupNameInput{
			InstanceId: in, HierarchyGroupId: group, Name: aws.String(groupName + seedChangedSuffix),
		}); err != nil {
			t.Fatal(err)
		}

		e.restore(t, e.source, UserHierarchyStructure, structureKey, "")
		e.restore(t, e.source, UserHierarchyGroups, groupKey, "")

		got, err := e.connect.DescribeUserHierarchyStructure(ctx, &connect.DescribeUserHierarchyStructureInput{InstanceId: in})
		if err != nil {
			t.Fatal(err)
		}
		if g, w := levelNames(got.HierarchyStructure), levelNames(&structure); !slices.Equal(g, w) {
			t.Errorf("level names %q after the restore, want the backup's %q", g, w)
		}
		described, err := e.connect.DescribeUserHierarchyGroup(ctx, &connect.DescribeUserHierarchyGroupInput{
			InstanceId: in, HierarchyGroupId: group,
		})
		if err != nil {
			t.Fatal(err)
		}
		if g := aws.ToString(described.HierarchyGroup.Name); g != aws.ToString(backedUp.Name) {
			t.Errorf("group name %q after the restore, want the backup's %q", g, aws.ToString(backedUp.Name))
		}
		// Of two files of one group, restore takes the one that says it changed last (groupIndex)
		if before, after := aws.ToTime(backedUp.LastModifiedTime), aws.ToTime(described.HierarchyGroup.LastModifiedTime); before.IsZero() || !after.After(before) {
			t.Errorf("the group says it changed at %v before it was renamed and restored and %v after, want a later time", before, after)
		}
	})

	t.Run("tags backed up and restored in place", func(t *testing.T) {
		in, q := aws.String(e.source), aws.String(s.queueIDs[seedQueue])
		arn := aws.String(s.queueARNs[seedQueue])
		tag := func(tags map[string]string) {
			t.Helper()
			if _, err := e.connect.TagResource(ctx, &connect.TagResourceInput{ResourceArn: arn, Tags: tags}); err != nil {
				t.Fatal(err)
			}
		}
		// Tag the queue, and take off the extra tag a stopped run may have left. The role may not allow tagging yet
		// (CONTRIBUTING.md): skip rather than fail until it does.
		_, err := e.connect.TagResource(ctx, &connect.TagResourceInput{
			ResourceArn: arn, Tags: map[string]string{seedTagKey: seedTagValue},
		})
		if err == nil {
			_, err = e.connect.UntagResource(ctx, &connect.UntagResourceInput{ResourceArn: arn, TagKeys: []string{seedExtraTagKey}})
		}
		var denied *types.AccessDeniedException
		if errors.As(err, &denied) {
			// Not the error itself: its message holds the role's ARN (the workflow masks the account ID, but keep it out)
			t.Skip("the test role may not tag or untag in Connect (AccessDeniedException): add connect:TagResource and " +
				"connect:UntagResource to it")
		}
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_, _ = e.connect.UntagResource(context.Background(), &connect.UntagResourceInput{
				ResourceArn: arn, TagKeys: []string{seedExtraTagKey},
			})
		})

		// Back the queues up again, now that the queue is tagged: DescribeQueue returns the tags
		w := &S3Writer{Destination: url.URL{Scheme: "s3", Host: e.bucket, Path: "/" + path.Join(e.run, "tags")},
			Config: e.cfg, S3Client: e.s3}
		if err := w.init(e.source); err != nil {
			t.Fatal(err)
		}
		err = (ConnectBackup{Svc: e.connect, TheWriter: w, ConnectInstance: types.Instance{Id: in}}).backupQueues(ctx)
		if err != nil {
			for _, leaf := range leafErrors(err) {
				// A role denied the email channel's calls still backs the queues up, without their addresses
				if f := deniedFile(leaf); f != deniedQueueEmail && f != string(EmailAddresses)+"/" {
					t.Fatal(leaf)
				}
			}
		}
		key := path.Join(e.run, "tags", e.source, string(Queues), safeFileName(seedQueue))
		var b queueBackup
		if err := decodeBackup(e.get(t, key), &b); err != nil {
			t.Fatal(err)
		}
		if v := b.Queue.Tags[seedTagKey]; v != seedTagValue {
			t.Fatalf("the backup's tag %s is %q, want %q: %v", seedTagKey, v, seedTagValue, b.Queue.Tags)
		}

		tag(map[string]string{seedTagKey: "changed by run " + e.run, seedExtraTagKey: "added by run " + e.run})
		e.restore(t, e.source, Queues, key, "")

		got, err := e.connect.DescribeQueue(ctx, &connect.DescribeQueueInput{InstanceId: in, QueueId: q})
		if err != nil {
			t.Fatal(err)
		}
		if v := got.Queue.Tags[seedTagKey]; v != seedTagValue {
			t.Errorf("tag %s is %q after the restore, want the backup's %q", seedTagKey, v, seedTagValue)
		}
		// Restore adds and updates tags, never removes one
		if _, ok := got.Queue.Tags[seedExtraTagKey]; !ok {
			t.Errorf("tag %s, added since the backup, was removed by the restore: %v", seedExtraTagKey, got.Queue.Tags)
		}
	})

	// S3 itself refuses to replace an object put with If-None-Match, which the unit tests' fake only imitates
	t.Run("incomplete item keeps the object that's there", func(t *testing.T) {
		w := &S3Writer{Destination: url.URL{Scheme: "s3", Host: e.bucket, Path: "/" + path.Join(e.run, "keep")},
			Config: e.cfg, S3Client: e.s3}
		if err := w.init(e.source); err != nil {
			t.Fatal(err)
		}
		q := func(description string) queueBackup {
			return queueBackup{Queue: &types.Queue{Name: aws.String("kept"), Description: aws.String(description)}}
		}
		if err := w.writeNew(q("first")); err != nil {
			t.Fatalf("with no object there: %v", err)
		}
		if err := w.writeNew(q("second")); !errors.Is(err, errKept) {
			t.Errorf("with an object there, writeNew() = %v, want %v", err, errKept)
		}
		var b queueBackup
		if err := decodeBackup(e.get(t, path.Join(e.run, "keep", e.source, string(Queues), "kept.json")), &b); err != nil {
			t.Fatal(err)
		}
		if got := aws.ToString(b.Queue.Description); got != "first" {
			t.Errorf("the object holds %q, want the first", got)
		}
	})

	t.Run("flow restored into the target instance", func(t *testing.T) {
		in := aws.String(e.target)
		// The last run's copy goes first: restore makes the flow anew
		id, _, err := findFlow(ctx, e.connect, in, seedPlainFlow)
		if err != nil {
			t.Fatal(err)
		}
		if id != "" {
			if _, err := e.connect.DeleteContactFlow(ctx, &connect.DeleteContactFlowInput{
				InstanceId: in, ContactFlowId: aws.String(id),
			}); err != nil {
				t.Fatal(err)
			}
		}

		key := "flows/" + safeFileName(seedPlainFlow)
		// Connect may take a moment to free a deleted flow's name
		cr := ConnectRestore{
			ConnectInstanceId: in, IntoAnotherInstance: true, Config: e.cfg, Source: "s3://" + e.bucket + "/" + src + key,
			Element: Flows, NewName: seedPlainFlow, ConnectSvc: e.connect, S3Svc: e.s3,
		}
		for try := 1; ; try++ {
			err := cr.Restore(ctx)
			var dup *types.DuplicateResourceException
			if err == nil {
				break
			}
			if !errors.As(err, &dup) || try == 6 {
				t.Fatalf("restore the flow into the target (try %d): %v", try, err)
			}
			time.Sleep(10 * time.Second)
		}

		dst := e.backup(t, "target", e.target)
		want, got := flowLogic(t, e.get(t, src+key)), flowLogic(t, e.get(t, dst+key))
		if !reflect.DeepEqual(got, want) {
			t.Errorf("the target's flow is\n%v\nwant the source's\n%v", got, want)
		}
	})

	t.Run("whole backup restored into the target instance", func(t *testing.T) {
		in := aws.String(e.target)
		// The target holds an object of the same name as each seeded one (with its own IDs), as a deployment target
		// would. Some of its references are pointed elsewhere and its queue flow and module deleted, so the restore
		// must put each back by name and make the missing ones.
		ts, err := seedInstance(ctx, e.connect, e.target)
		if err != nil {
			t.Fatal(err)
		}
		basicHours, err := findOrCreateHours(ctx, e.connect, in, "Basic Hours")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.connect.UpdateQueueHoursOfOperation(ctx, &connect.UpdateQueueHoursOfOperationInput{
			InstanceId: in, QueueId: aws.String(ts.queueIDs[seedQueue]), HoursOfOperationId: aws.String(basicHours),
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.connect.UpdateRoutingProfileDefaultOutboundQueue(ctx, &connect.UpdateRoutingProfileDefaultOutboundQueueInput{
			InstanceId: in, RoutingProfileId: aws.String(ts.routingProfileID),
			DefaultOutboundQueueId: aws.String(ts.queueIDs[seedOddQueue]),
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.connect.UpdateUserHierarchy(ctx, &connect.UpdateUserHierarchyInput{
			InstanceId: in, UserId: aws.String(ts.userID), HierarchyGroupId: aws.String(ts.groupIDs[0]),
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.connect.DeleteContactFlow(ctx, &connect.DeleteContactFlowInput{
			InstanceId: in, ContactFlowId: aws.String(ts.flowIDs[seedQueueFlow]),
		}); err != nil {
			t.Fatal(err)
		}
		// A quick connect and the transfer flow it names are both deleted, so the restore makes the flow saved, and the
		// quick connect once it's published: Connect refuses one naming a flow that's only saved (issue 175)
		if _, err := e.connect.DisassociateQueueQuickConnects(ctx, &connect.DisassociateQueueQuickConnectsInput{
			InstanceId: in, QueueId: aws.String(ts.queueIDs[seedOddQueue]),
			QuickConnectIds: []string{ts.quickConnectIDs[seedTransferQC]},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.connect.DeleteQuickConnect(ctx, &connect.DeleteQuickConnectInput{
			InstanceId: in, QuickConnectId: aws.String(ts.quickConnectIDs[seedTransferQC]),
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.connect.DeleteContactFlow(ctx, &connect.DeleteContactFlowInput{
			InstanceId: in, ContactFlowId: aws.String(ts.flowIDs[seedTransferFlow]),
		}); err != nil {
			t.Fatal(err)
		}
		// Whether Connect deletes a module or flow that has an alias isn't known: one it keeps is restored in place
		if err := deleteModule(ctx, e.connect, in, seedModule); err != nil {
			if ts.unseeded[seedStepModuleVersions] != nil {
				t.Fatal(err)
			}
			t.Logf("the target's flow module, which has a version and an alias, wasn't deleted: %v", err)
		}
		// The target's versioned flow is deleted, so the restore makes it, its version from content that isn't its
		// current one, and its alias (issue 123)
		flowVersions := s.unseeded[seedStepFlowVersions] == nil && !e.denied[string(FlowVersions)+"/"]
		if flowVersions && ts.unseeded[seedStepFlowVersions] == nil {
			if _, err := e.connect.DeleteContactFlow(ctx, &connect.DeleteContactFlowInput{
				InstanceId: in, ContactFlowId: aws.String(ts.flowIDs[seedVersionedFlow]),
			}); err != nil {
				t.Logf("the target's versioned flow wasn't deleted: %v", err)
			}
		}
		// The target's custom agent status gets another description, which the restore puts back
		if _, err := e.connect.UpdateAgentStatus(ctx, &connect.UpdateAgentStatusInput{
			InstanceId: in, AgentStatusId: aws.String(ts.agentStatusID), Description: aws.String("changed by run " + e.run),
		}); err != nil {
			t.Fatal(err)
		}
		// The target's security profile loses a permission, which the restore puts back
		var targetProfile *string
		err = eachPage(ctx, connect.NewListSecurityProfilesPaginator(e.connect, &connect.ListSecurityProfilesInput{InstanceId: in}),
			func(o *connect.ListSecurityProfilesOutput) {
				for _, p := range o.SecurityProfileSummaryList {
					if aws.ToString(p.Name) == seedSecProfile {
						targetProfile = p.Id
					}
				}
			})
		if err != nil || targetProfile == nil {
			t.Fatalf("the target's security profile %q: %v", seedSecProfile, err)
		}
		if _, err := e.connect.UpdateSecurityProfile(ctx, &connect.UpdateSecurityProfileInput{
			InstanceId: in, SecurityProfileId: targetProfile, Permissions: []string{"BasicAgentAccess"},
		}); err != nil {
			t.Fatal(err)
		}

		// The target's task template is deleted, so the restore makes it naming its flow while that's only saved, and
		// restores it whole once the flow is published (issue 119); a role denied that leaves the target's in place
		madeTemplate := false
		if s.unseeded[seedStepTaskTemplate] == nil && ts.unseeded[seedStepTaskTemplate] == nil &&
			!e.denied[string(TaskTemplates)+"/"] {
			id, err := findTaskTemplate(ctx, e.connect, in, seedTaskTemplate)
			if err != nil {
				t.Fatal(err)
			}
			_, err = e.connect.DeleteTaskTemplate(ctx, &connect.DeleteTaskTemplateInput{InstanceId: in,
				TaskTemplateId: aws.String(id)})
			var denied *types.AccessDeniedException
			switch {
			case errors.As(err, &denied):
				// Not the error itself: its message holds the role's ARN
				t.Log("the role may not delete the target's task template, so the restore updates it")
			case err != nil:
				t.Fatal(err)
			default:
				madeTemplate = true
			}
		}

		// The target's seeded prompt is deleted, so each run's restore makes it; a role denied that leaves it in place
		if promptErr == nil && s.promptSkipped == "" {
			err := deletePrompts(ctx, e.connect, in, func(name string) bool { return name == seedPrompt })
			var denied *types.AccessDeniedException
			if errors.As(err, &denied) {
				t.Log("the role may not delete the target's prompt, so the restore only finds or updates it")
			} else if err != nil {
				t.Fatal(err)
			}
		}

		// A role denied writing rules can't restore any (the instance's own included), so unless CB_AWS_TEST_RULES says
		// it should, the restore is given a copy of the backup without its rules
		whole := src
		var without []string
		if (s.ruleDenied || ts.ruleDenied) && os.Getenv("CB_AWS_TEST_RULES") != "1" {
			t.Log("the role is denied writing rules, so the backup's rules aren't restored into the target or checked")
			without = append(without, string(Rules)+"/")
		}
		vocabulary := targetVocabulary(t, e, s, src)
		if vocabulary == "" {
			without = append(without, string(Vocabularies)+"/", "common/"+string(DefaultVocabularies)+".json")
		}
		// The target has no email domain, so it can't be given the source's addresses, and the errors saying so, in a public
		// log, could hold them
		email := len(e.keys(t, src+string(EmailAddresses)+"/")) > 0
		if email {
			t.Log("the source's email addresses aren't restored into the target")
			without = append(without, string(EmailAddresses)+"/")
		}
		// Nor are its custom metrics, test cases, extraction definitions, workspaces and data tables, made outside this repo
		// or left by a stopped run of their own tests: nothing would delete the target's
		for _, element := range []ConnectElement{Metrics, TestCases, ExtractionDefinitions, Workspaces, DataTables} {
			if len(e.keys(t, src+string(element)+"/")) > 0 {
				t.Logf("the source's %s aren't restored into the target", element)
				without = append(without, string(element)+"/")
			}
		}
		if without != nil {
			whole = e.copyWithout(t, src, path.Join(e.run, "source-partial", e.source)+"/", without...)
		}
		cr := ConnectRestore{
			ConnectInstanceId: in, IntoAnotherInstance: true, Config: e.cfg, Source: "s3://" + e.bucket + "/" + whole,
			CreateMissing: true,
			// A second try finds the flows the first made, and may have to make their versions
			RepublishVersions: true,
			ConnectSvc:        e.connect, S3Svc: e.s3,
		}
		// Connect may take a moment to free a deleted flow's name; a restore run again finds what the last try made
		for try := 1; ; try++ {
			err := cr.RestoreBackup(ctx)
			var dup *types.DuplicateResourceException
			if err == nil {
				break
			}
			// A queue naming one of the addresses left out is restored without it, and named: nothing else may be skipped
			if _, list, ok := strings.Cut(err.Error(), "(the rest is restored): "); ok && email && errors.Is(err, ErrSkipped) &&
				!slices.ContainsFunc(strings.Split(list, "; "), func(s string) bool { return !strings.HasPrefix(s, "an email address of queue ") }) {
				break
			}
			if !errors.As(err, &dup) || try == 6 {
				t.Fatalf("restore the backup into the target (try %d): %v", try, err)
			}
			time.Sleep(10 * time.Second)
		}

		dst := e.backup(t, "target-all", e.target)
		if vocabulary != "" {
			var v types.Vocabulary
			decode(t, e.get(t, dst+string(Vocabularies)+"/"+safeFileName(seedVocabulary)), &v)
			if !sameVocabularyContent(v.Content, aws.String(seedVocabularyContent)) {
				t.Errorf("target's vocabulary has content %q, want the source's", aws.ToString(v.Content))
			}
			if s.defaultVocabularySkipped == "" && !e.denied["common/"+string(DefaultVocabularies)+".json"] {
				if err := waitDefaultVocabulary(ctx, e.connect, in, vocabulary); err != nil {
					t.Errorf("the target's own vocabulary isn't its default: %v", err)
				}
			}
		}
		if flowVersions && !e.denied[string(FlowVersions)+"/"] {
			var b flowVersionsBackup
			decode(t, e.get(t, dst+"flow-versions/"+safeFileName(seedVersionedFlow)), &b)
			if len(b.Aliases) != 1 || aws.ToString(b.Aliases[0].AliasName) != seedFlowAlias || len(b.Versions) != 1 ||
				aws.ToInt64(b.Aliases[0].Version) != aws.ToInt64(b.Versions[0].Version) {
				t.Fatalf("the target's versioned flow has %s, want the alias %s and its version", dump(reflect.ValueOf(b)), seedFlowAlias)
			}
			if got, want := contentLogic(t, aws.ToString(b.Versions[0].Content)), contentLogic(t, plainFlowContent); !reflect.DeepEqual(got, want) {
				t.Errorf("the target's version's logic: %v, want the source's %v", got, want)
			}
			// The current content was put back after the version was made of the older
			if got, want := flowLogic(t, e.get(t, dst+"flows/"+safeFileName(seedVersionedFlow))), contentLogic(t, latestFlowContent); !reflect.DeepEqual(got, want) {
				t.Errorf("the target's versioned flow is left with the logic %v, want the current %v", got, want)
			}
		} else {
			t.Log("the role is denied seeding or backing up flow versions and aliases, so their restore isn't checked")
		}
		if s.unseeded[seedStepModuleVersions] == nil && !e.denied[string(FlowModuleVersions)+"/"] {
			var b flowModuleVersionsBackup
			decode(t, e.get(t, dst+"flow-module-versions/"+safeFileName(seedModule)), &b)
			if len(b.Aliases) != 1 || aws.ToString(b.Aliases[0].AliasName) != seedFlowAlias || len(b.Versions) != 1 {
				t.Errorf("the target's module has %s, want the alias %s and its version", dump(reflect.ValueOf(b)), seedFlowAlias)
			}
		} else {
			t.Log("the role is denied seeding or backing up flow module versions and aliases, so their restore isn't checked")
		}
		if promptErr == nil && s.promptSkipped == "" {
			if got, want := e.get(t, dst+"prompts/"+safeName(seedPrompt, ".wav")), seedPromptAudio(); !bytes.Equal(got, want) {
				t.Errorf("the target's seeded prompt has %d bytes of audio, not the source's %d", len(got), len(want))
			}
			var p types.Prompt
			decode(t, e.get(t, dst+"prompts/"+safeFileName(seedPrompt)), &p)
			if aws.ToString(p.Description) != seedPromptDescription {
				t.Errorf("the target's seeded prompt has the description %q, want %q", aws.ToString(p.Description), seedPromptDescription)
			}
		}
		// The task template names the target's plain flow; the views have their seeded status and content
		if s.unseeded[seedStepTaskTemplate] == nil && !e.denied[string(TaskTemplates)+"/"] {
			var tt taskTemplateBackup
			decode(t, e.get(t, dst+"task-templates/"+safeFileName(seedTaskTemplate)), &tt)
			if aws.ToString(tt.ContactFlowId) != ts.flowIDs[seedPlainFlow] || tt.Status != types.TaskTemplateStatusActive {
				t.Errorf("target's task template (made by the restore: %v): flow %s, status %s; want the target's plain "+
					"flow %s, ACTIVE", madeTemplate, aws.ToString(tt.ContactFlowId), tt.Status, ts.flowIDs[seedPlainFlow])
			}
		}
		if s.unseeded[seedStepViews] == nil && !e.denied[string(Views)+"/"] {
			var v viewBackup
			decode(t, e.get(t, dst+"views/"+safeFileName(seedEditedView)), &v)
			if v.Status != types.ViewStatusSaved || !sameViewContent(v.Content, seedEditedContent) ||
				v.Published == nil || !sameViewContent(v.Published.Content, seedViewContent) {
				t.Errorf("target's edited view: status %s, content %+v, published %+v; want the source's", v.Status,
					v.Content, v.Published)
			}
		}
		srcNames, dstNames := map[ConnectElement]map[string]string{}, map[ConnectElement]map[string]string{}
		for _, el := range []ConnectElement{Flows, HoursOfOperation, Queues, QuickConnects, RoutingProfiles, SecurityProfiles,
			UserHierarchyGroups, Users} {
			srcNames[el], dstNames[el] = backupNames(t, e, src, el), backupNames(t, e, dst, el)
		}
		// same checks the target's reference names the target's object of the same name as the source's reference
		same := func(what string, el ConnectElement, srcID, dstID *string) {
			t.Helper()
			want, got := srcNames[el][aws.ToString(srcID)], dstNames[el][aws.ToString(dstID)]
			if want == "" || got != want {
				t.Errorf("%s: the target's is %q (%s), want the source's %q", what, got, aws.ToString(dstID), want)
			}
		}
		sameAll := func(what string, el ConnectElement, srcIDs, dstIDs []string) {
			t.Helper()
			want, got := mapSlice(srcIDs, func(id string) string { return srcNames[el][id] }),
				mapSlice(dstIDs, func(id string) string { return dstNames[el][id] })
			slices.Sort(want)
			slices.Sort(got)
			if len(want) == 0 || !slices.Equal(got, want) {
				t.Errorf("%s: the target's are %q, want the source's %q", what, got, want)
			}
		}

		var sq, dq, sOdd, dOdd queueBackup
		decode(t, e.get(t, src+"queues/"+safeFileName(seedQueue)), &sq)
		decode(t, e.get(t, dst+"queues/"+safeFileName(seedQueue)), &dq)
		same("queue hours", HoursOfOperation, sq.Queue.HoursOfOperationId, dq.Queue.HoursOfOperationId)
		decode(t, e.get(t, src+"queues/"+safeFileName(seedOddQueue)), &sOdd)
		decode(t, e.get(t, dst+"queues/"+safeFileName(seedOddQueue)), &dOdd)
		qcIDs := func(b queueBackup) []string {
			return mapSlice(b.QuickConnects, func(c types.QuickConnectSummary) string { return aws.ToString(c.Id) })
		}
		sameAll("queue quick connects", QuickConnects, qcIDs(sOdd), qcIDs(dOdd))
		// The quick connects name the target's queue and user
		var sqc, dqc, suqc, duqc types.QuickConnect
		decode(t, e.get(t, src+"quick-connects/"+safeFileName(seedQuickConnect)), &sqc)
		decode(t, e.get(t, dst+"quick-connects/"+safeFileName(seedQuickConnect)), &dqc)
		decode(t, e.get(t, src+"quick-connects/"+safeFileName(seedUserQC)), &suqc)
		decode(t, e.get(t, dst+"quick-connects/"+safeFileName(seedUserQC)), &duqc)
		if sqc.QuickConnectConfig == nil || sqc.QuickConnectConfig.QueueConfig == nil ||
			dqc.QuickConnectConfig == nil || dqc.QuickConnectConfig.QueueConfig == nil {
			t.Errorf("quick connect %q: no queue config in the source's or the target's backup", seedQuickConnect)
		} else {
			same("quick connect queue", Queues, sqc.QuickConnectConfig.QueueConfig.QueueId,
				dqc.QuickConnectConfig.QueueConfig.QueueId)
		}
		var stqc, dtqc types.QuickConnect
		decode(t, e.get(t, src+"quick-connects/"+safeFileName(seedTransferQC)), &stqc)
		decode(t, e.get(t, dst+"quick-connects/"+safeFileName(seedTransferQC)), &dtqc)
		if stqc.QuickConnectConfig == nil || stqc.QuickConnectConfig.QueueConfig == nil ||
			dtqc.QuickConnectConfig == nil || dtqc.QuickConnectConfig.QueueConfig == nil {
			t.Errorf("quick connect %q: no queue config in the source's or the target's backup", seedTransferQC)
		} else {
			same("quick connect's transfer flow", Flows, stqc.QuickConnectConfig.QueueConfig.ContactFlowId,
				dtqc.QuickConnectConfig.QueueConfig.ContactFlowId)
		}
		if suqc.QuickConnectConfig == nil || suqc.QuickConnectConfig.UserConfig == nil ||
			duqc.QuickConnectConfig == nil || duqc.QuickConnectConfig.UserConfig == nil {
			t.Errorf("quick connect %q: no user config in the source's or the target's backup", seedUserQC)
		} else {
			same("quick connect user", Users, suqc.QuickConnectConfig.UserConfig.UserId,
				duqc.QuickConnectConfig.UserConfig.UserId)
		}

		var sp, dp types.RoutingProfile
		decode(t, e.get(t, src+"routing-profiles/"+safeFileName(seedRoutingProfile)), &sp)
		decode(t, e.get(t, dst+"routing-profiles/"+safeFileName(seedRoutingProfile)), &dp)
		same("routing profile default outbound queue", Queues, sp.DefaultOutboundQueueId, dp.DefaultOutboundQueueId)
		var spq, dpq []types.RoutingProfileQueueConfigSummary
		decode(t, e.get(t, src+"routing-profile-queues/"+safeFileName(aws.ToString(sp.RoutingProfileId))), &spq)
		decode(t, e.get(t, dst+"routing-profile-queues/"+safeFileName(aws.ToString(dp.RoutingProfileId))), &dpq)
		queueIDs := func(qs []types.RoutingProfileQueueConfigSummary) []string {
			return mapSlice(qs, func(q types.RoutingProfileQueueConfigSummary) string { return aws.ToString(q.QueueId) })
		}
		sameAll("routing profile queues", Queues, queueIDs(spq), queueIDs(dpq))

		var su, du types.User
		decode(t, e.get(t, src+"users/"+safeFileName(seedUser)), &su)
		decode(t, e.get(t, dst+"users/"+safeFileName(seedUser)), &du)
		same("user routing profile", RoutingProfiles, su.RoutingProfileId, du.RoutingProfileId)
		same("user hierarchy group", UserHierarchyGroups, su.HierarchyGroupId, du.HierarchyGroupId)
		sameAll("user security profiles", SecurityProfiles, su.SecurityProfileIds, du.SecurityProfileIds)
		var ssp, dsp securityProfileBackup
		decode(t, e.get(t, src+"security-profiles/"+safeFileName(seedSecProfile)), &ssp)
		decode(t, e.get(t, dst+"security-profiles/"+safeFileName(seedSecProfile)), &dsp)
		if !sameSet(dsp.Permissions, ssp.Permissions) {
			t.Errorf("the target's security profile has permissions %q, want the source's %q", dsp.Permissions,
				ssp.Permissions)
		}

		var status types.AgentStatus
		decode(t, e.get(t, dst+"agent-statuses/"+safeFileName(seedAgentStatus)), &status)
		if d := aws.ToString(status.Description); d != seedDescription {
			t.Errorf("the target's agent status has description %q, want the source's %q", d, seedDescription)
		}

		var flow types.ContactFlow
		decode(t, e.get(t, dst+"flows/"+safeFileName(seedQueueFlow)), &flow)
		if flow.Status != types.ContactFlowStatusPublished {
			t.Errorf("the queue flow made in the target is %q, want PUBLISHED", flow.Status)
		}
		if !strings.Contains(aws.ToString(flow.Content), aws.ToString(dq.Queue.QueueArn)) {
			t.Errorf("the target's queue flow doesn't name the target's queue %s:\n%s", aws.ToString(dq.Queue.QueueArn),
				aws.ToString(flow.Content))
		}
		if !slices.Contains(e.keys(t, dst+"flows-module/"), safeFileName(seedModule)) {
			t.Error("the deleted module wasn't made again in the target")
		}
		// Nothing restored names the source instance
		for _, folder := range []string{"flows/", "flows-module/", "queues/", "quick-connects/", "routing-profiles/",
			"routing-profile-queues/", "users/", "hours-of-operation/", "user-hierarchy-groups/", "agent-statuses/",
			"security-profiles/", "rules/", "evaluation-forms/"} {
			for _, k := range e.keys(t, dst+folder) {
				if bytes.Contains(e.get(t, dst+folder+k), []byte(e.source)) {
					t.Errorf("the target's %s%s names the source instance", folder, k)
				}
			}
		}

		// Issue 137: what Connect does with an AssociateRoutingProfileQueues request naming one queue the profile has
		// and one it hasn't. The seeder puts the profile's queues back on the next run.
		rp := dp.RoutingProfileId
		if _, err := e.connect.DisassociateRoutingProfileQueues(ctx, &connect.DisassociateRoutingProfileQueuesInput{
			InstanceId: in, RoutingProfileId: rp, QueueReferences: []types.RoutingProfileQueueReference{{
				QueueId: aws.String(ts.queueIDs[seedOddQueue]), Channel: types.ChannelVoice,
			}},
		}); err != nil {
			t.Fatal(err)
		}
		_, mixedErr := e.connect.AssociateRoutingProfileQueues(ctx, &connect.AssociateRoutingProfileQueuesInput{
			InstanceId: in, RoutingProfileId: rp, QueueConfigs: ts.seedQueueConfigs(),
		})
		has := false
		err = eachPage(ctx, connect.NewListRoutingProfileQueuesPaginator(e.connect, &connect.ListRoutingProfileQueuesInput{
			InstanceId: in, RoutingProfileId: rp,
		}), func(o *connect.ListRoutingProfileQueuesOutput) {
			for _, q := range o.RoutingProfileQueueConfigSummaryList {
				has = has || aws.ToString(q.QueueId) == ts.queueIDs[seedOddQueue]
			}
		})
		if err != nil {
			t.Fatal(err)
		}
		// Seen on 2026-12-21: Connect takes the request and associates the missing queue
		if mixedErr != nil || !has {
			t.Errorf("issue 137: AssociateRoutingProfileQueues naming a queue the profile has and one it hasn't: "+
				"error %v, the one it hadn't associated after: %v; want no error and associated", mixedErr, has)
		}
	})
}

// clearDefaultVocabulary leaves instance in's seedVocabularyLanguage without a default, and waits until Connect lists
// none, so a restore has one to set. It returns why when the role or the account can't.
func clearDefaultVocabulary(t *testing.T, e *awsEnv, in *string) string {
	t.Helper()
	_, err := e.connect.AssociateDefaultVocabulary(t.Context(), &connect.AssociateDefaultVocabularyInput{
		InstanceId: in, LanguageCode: seedVocabularyLanguage,
	})
	if skipped := optionalSeed(err); skipped != "" {
		return skipped
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := waitDefaultVocabulary(t.Context(), e.connect, in, ""); err != nil {
		t.Fatalf("after the default was cleared: %v", err)
	}
	return ""
}

// targetVocabulary is the ID of the target's vocabulary of the seeded one's name once it's ACTIVE, with its language's
// default cleared for the whole-backup restore to set. "" means the restore is to be given no vocabularies: there's
// none in the backup, or the target's isn't ready. The restore would wait minutes for one, longer than the run has, so
// a target without one has it made as the restore's first step makes it, without waiting, and later runs find it.
func targetVocabulary(t *testing.T, e *awsEnv, s *seeded, src string) string {
	t.Helper()
	if s.vocabularySkipped != "" || s.vocabularyState != types.VocabularyStateActive || e.denied[string(Vocabularies)+"/"] {
		t.Log("no vocabulary is backed up, so none is restored into the target or checked")
		return ""
	}
	ctx, in := t.Context(), aws.String(e.target)
	found, err := findVocabulary(ctx, e.connect, in, seedVocabulary)
	if skipped := optionalSeed(err); skipped != "" {
		t.Logf("the target's vocabularies can't be listed, so none is restored there or checked: %s", skipped)
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	if found == nil {
		cr := ConnectRestore{
			ConnectInstanceId: in, IntoAnotherInstance: true, Config: e.cfg, Element: Vocabularies, NewName: seedVocabulary,
			stub:       true,
			Source:     "s3://" + e.bucket + "/" + src + string(Vocabularies) + "/" + safeFileName(seedVocabulary),
			ConnectSvc: e.connect, S3Svc: e.s3,
		}
		err := cr.Restore(ctx)
		if skipped := optionalSeed(err); skipped != "" {
			t.Logf("the target can't have a vocabulary, so none is restored there or checked: %s", skipped)
		} else if err != nil {
			t.Errorf("make the target's vocabulary: %v", err)
		} else {
			t.Log("Connect is making the target's vocabulary: a later run restores over it and checks it")
		}
		return ""
	}
	if found.State != types.VocabularyStateActive {
		if found.State == types.VocabularyStateCreationFailed {
			t.Errorf("Connect couldn't make the target's %q (%s): delete it, so the next run makes it again",
				seedVocabulary, aws.ToString(found.FailureReason))
		}
		t.Logf("the target's vocabulary is %s, so none is restored there or checked", found.State)
		return ""
	}
	if s.defaultVocabularySkipped == "" {
		if skipped := clearDefaultVocabulary(t, e, in); skipped != "" {
			t.Logf("the target's default can't be changed, so no vocabulary is restored there or checked: %s", skipped)
			return ""
		}
	}
	return aws.ToString(found.Id)
}

// aliasIDs are the IDs of an email address's aliases
func aliasIDs(aliases []types.AliasConfiguration) []string {
	return mapSlice(aliases, func(a types.AliasConfiguration) string { return aws.ToString(a.EmailAddressId) })
}

// backupNames maps each ID in a backup's folder for element to the name restore matches it by
func backupNames(t *testing.T, e *awsEnv, prefix string, element ConnectElement) map[string]string {
	t.Helper()
	names := map[string]string{}
	for _, k := range e.keys(t, prefix+string(element)+"/") {
		if !strings.HasSuffix(k, jsonExtn) {
			continue
		}
		r, err := backedUpRef(element, e.get(t, prefix+string(element)+"/"+k))
		if err != nil {
			t.Fatalf("%s%s/%s: %v", prefix, element, k, err)
		}
		names[r.id] = r.name
	}
	return names
}

// deleteModule deletes the flow module called name, if it's there
func deleteModule(ctx context.Context, svc *connect.Client, in *string, name string) error {
	// By state, as a list that asks for none may leave out the archived ones
	ids := map[string]bool{}
	for _, state := range types.ContactFlowModuleState("").Values() {
		if err := eachPage(ctx, connect.NewListContactFlowModulesPaginator(svc, &connect.ListContactFlowModulesInput{InstanceId: in,
			ContactFlowModuleState: state}), func(o *connect.ListContactFlowModulesOutput) {
			for _, m := range o.ContactFlowModulesSummaryList {
				if aws.ToString(m.Name) == name {
					ids[aws.ToString(m.Id)] = true
				}
			}
		}); err != nil {
			return err
		}
	}
	for id := range ids {
		if _, err := svc.DeleteContactFlowModule(ctx, &connect.DeleteContactFlowModuleInput{
			InstanceId: in, ContactFlowModuleId: aws.String(id),
		}); err != nil {
			return err
		}
	}
	return nil
}

// decode decodes a backup file, failing the test when it can't
func decode(t *testing.T, data []byte, v any) {
	t.Helper()
	if err := decodeBackup(data, v); err != nil {
		t.Fatal(err)
	}
}

// listLambdas lists the Lambda functions associated with the instance in
func listLambdas(t *testing.T, e *awsEnv, in *string) []string {
	t.Helper()
	var out []string
	err := eachPage(context.Background(), connect.NewListLambdaFunctionsPaginator(e.connect,
		&connect.ListLambdaFunctionsInput{InstanceId: in}), func(o *connect.ListLambdaFunctionsOutput) {
		out = append(out, o.LambdaFunctions...)
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// listAttributes lists the instance in's attributes, by type
func listAttributes(t *testing.T, e *awsEnv, in *string) map[types.InstanceAttributeType]string {
	t.Helper()
	out := map[types.InstanceAttributeType]string{}
	err := eachPage(context.Background(), connect.NewListInstanceAttributesPaginator(e.connect,
		&connect.ListInstanceAttributesInput{InstanceId: in}), func(o *connect.ListInstanceAttributesOutput) {
		for _, a := range o.Attributes {
			out[a.AttributeType] = aws.ToString(a.Value)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// listOverrides lists the overrides of the hours of operation hours
func listOverrides(t *testing.T, e *awsEnv, in, hours *string) []types.HoursOfOperationOverride {
	t.Helper()
	var out []types.HoursOfOperationOverride
	err := eachPage(t.Context(), connect.NewListHoursOfOperationOverridesPaginator(e.connect,
		&connect.ListHoursOfOperationOverridesInput{InstanceId: in, HoursOfOperationId: hours},
	), func(o *connect.ListHoursOfOperationOverridesOutput) {
		out = append(out, o.HoursOfOperationOverrideList...)
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// flowLogic is a backed-up flow's start and actions: what a restore must carry over. Connect adds its own metadata,
// with IDs and positions, which differ between instances.
func flowLogic(t *testing.T, data []byte) map[string]any {
	t.Helper()
	var flow types.ContactFlow
	if err := decodeBackup(data, &flow); err != nil {
		t.Fatal(err)
	}
	var content map[string]any
	if err := json.Unmarshal([]byte(aws.ToString(flow.Content)), &content); err != nil {
		t.Fatalf("flow %s's content: %v", aws.ToString(flow.Name), err)
	}
	return map[string]any{"StartAction": content["StartAction"], "Actions": content["Actions"]}
}

// mapSlice is f of each element of s
func mapSlice[T, U any](s []T, f func(T) U) []U {
	out := make([]U, 0, len(s))
	for _, v := range s {
		out = append(out, f(v))
	}
	return out
}

// callerConfig is c's fields, with no config the same as an empty one
func callerConfig(c *types.OutboundCallerConfig) [3]string {
	if c == nil {
		return [3]string{}
	}
	return [3]string{aws.ToString(c.OutboundCallerIdName), aws.ToString(c.OutboundCallerIdNumberId),
		aws.ToString(c.OutboundFlowId)}
}

// hierarchyLevels is h's five levels, top first, nil where it has none
func hierarchyLevels(h *types.HierarchyStructure) []*types.HierarchyLevel {
	if h == nil {
		return make([]*types.HierarchyLevel, 5)
	}
	return []*types.HierarchyLevel{h.LevelOne, h.LevelTwo, h.LevelThree, h.LevelFour, h.LevelFive}
}

// levelNames is h's level names, top first, "" for a level it hasn't got
func levelNames(h *types.HierarchyStructure) []string {
	return mapSlice(hierarchyLevels(h), func(l *types.HierarchyLevel) string {
		if l == nil {
			return ""
		}
		return aws.ToString(l.Name)
	})
}

// hierarchyUpdate is the update giving h's levels their names, with suffix added to the third level's
func hierarchyUpdate(h types.HierarchyStructure, suffix string) *types.HierarchyStructureUpdate {
	u := make([]*types.HierarchyLevelUpdate, 5)
	for i, name := range levelNames(&h) {
		if name == "" {
			continue
		}
		if i == 2 {
			name += suffix
		}
		u[i] = &types.HierarchyLevelUpdate{Name: aws.String(name)}
	}
	return &types.HierarchyStructureUpdate{LevelOne: u[0], LevelTwo: u[1], LevelThree: u[2], LevelFour: u[3],
		LevelFive: u[4]}
}

// changedModuleContent is the seeded module (moduleContent) with its one action renamed
var changedModuleContent = strings.ReplaceAll(moduleContent, `"end"`, `"changed"`)

// contentLogic is flow content's start and actions, as flowLogic gives a backed-up flow's
func contentLogic(t *testing.T, content string) map[string]any {
	t.Helper()
	var c map[string]any
	if err := json.Unmarshal([]byte(content), &c); err != nil {
		t.Fatalf("content: %v", err)
	}
	return map[string]any{"StartAction": c["StartAction"], "Actions": c["Actions"]}
}

// sameViewContent reports whether a view's content holds the template (as JSON: Connect may write it its own way) and
// actions seeded
func sameViewContent(got *types.ViewContent, want *types.ViewInputContent) bool {
	if got == nil || want == nil || !slices.Equal(got.Actions, want.Actions) {
		return false
	}
	var g, w any
	return json.Unmarshal([]byte(aws.ToString(got.Template)), &g) == nil &&
		json.Unmarshal([]byte(aws.ToString(want.Template)), &w) == nil && reflect.DeepEqual(g, w)
}

// findTaskTemplate is the ID of the instance's task template of that name
func findTaskTemplate(ctx context.Context, svc *connect.Client, in *string, name string) (string, error) {
	id := ""
	err := eachPage(ctx, connect.NewListTaskTemplatesPaginator(svc, &connect.ListTaskTemplatesInput{InstanceId: in}),
		func(o *connect.ListTaskTemplatesOutput) {
			for _, t := range o.TaskTemplates {
				if aws.ToString(t.Name) == name {
					id = aws.ToString(t.Id)
				}
			}
		})
	if err == nil && id == "" {
		err = fmt.Errorf("no task template %q", name)
	}
	return id, err
}

// seededFormItems reports whether items are seedFormItems as Connect gives them back: a section holding the
// single-select question with its two options (Connect may fill in defaults the seeder didn't set)
func seededFormItems(items []types.EvaluationFormItem) bool {
	if len(items) != 1 {
		return false
	}
	section, ok := items[0].(*types.EvaluationFormItemMemberSection)
	if !ok || aws.ToString(section.Value.RefId) != "section1" || len(section.Value.Items) != 1 {
		return false
	}
	question, ok := section.Value.Items[0].(*types.EvaluationFormItemMemberQuestion)
	if !ok || aws.ToString(question.Value.RefId) != "question1" {
		return false
	}
	props, ok := question.Value.QuestionTypeProperties.(*types.EvaluationFormQuestionTypePropertiesMemberSingleSelect)
	return ok && len(props.Value.Options) == 2
}

// formWeights are the weights of a form's sections and questions, and the scores of their single-select options
func formWeights(items []types.EvaluationFormItem) []string {
	var out []string
	for _, item := range items {
		switch v := item.(type) {
		case *types.EvaluationFormItemMemberSection:
			out = append(out, fmt.Sprintf("%s: %v", aws.ToString(v.Value.RefId), v.Value.Weight))
			out = append(out, formWeights(v.Value.Items)...)
		case *types.EvaluationFormItemMemberQuestion:
			out = append(out, fmt.Sprintf("%s: %v", aws.ToString(v.Value.RefId), v.Value.Weight))
			if p, ok := v.Value.QuestionTypeProperties.(*types.EvaluationFormQuestionTypePropertiesMemberSingleSelect); ok {
				for _, o := range p.Value.Options {
					out = append(out, fmt.Sprintf("%s: %v", aws.ToString(o.RefId), o.Score))
				}
			}
		}
	}
	return out
}

// checkVersionNumbersStillNeeded lists the flow's versions as the SDK reads them, without versionLister. Once that works
// it says flow_version_numbers.go can go, in the log and as a notice on the run. It never fails the run: nothing's wrong.
func checkVersionNumbersStillNeeded(ctx context.Context, t *testing.T, svc ConnectAPI, instance string, flow *string) {
	t.Helper()
	o, err := svc.ListContactFlowVersions(ctx, &connect.ListContactFlowVersionsInput{InstanceId: aws.String(instance),
		ContactFlowId: flow})
	if err != nil || len(o.ContactFlowVersionSummaryList) == 0 || aws.ToInt64(o.ContactFlowVersionSummaryList[0].Version) == 0 {
		return
	}
	const done = "The SDK now reads Connect's flow version numbers itself: remove flow_version_numbers.go (its TODO)"
	t.Log(done)
	// On a line of its own, where GitHub Actions looks for it
	fmt.Println("\n::notice::" + done)
}
