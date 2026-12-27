package connect_backup

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
)

func TestBuildPrefix(t *testing.T) {
	name := aws.String("example")
	tests := []struct {
		in   interface{}
		want string
	}{
		{types.ContactFlow{Name: name}, "flows/example.json"},
		{types.ContactFlowModule{Name: name}, "flows-module/example.json"},
		{flowVersionsBackup{Name: name}, "flow-versions/example.json"},
		{flowModuleVersionsBackup{Name: name}, "flow-module-versions/example.json"},
		{types.RoutingProfile{Name: name}, "routing-profiles/example.json"},
		{backupRoutingProfileQueueSummary{routingProfile: "example"}, "routing-profile-queues/example.json"},
		{userBackup{User: types.User{Username: name}}, "users/example.json"},
		{types.HierarchyGroup{Name: name}, "user-hierarchy-groups/example.json"},
		{sameNamedGroup{types.HierarchyGroup{Name: name}, "example~id"}, "user-hierarchy-groups/example~id.json"},
		{hoursBackup{HoursOfOperation: &types.HoursOfOperation{Name: name}}, "hours-of-operation/example.json"},
		{types.QuickConnect{Name: name}, "quick-connects/example.json"},
		{types.HierarchyStructure{}, "common/user-hierarchy-structures.json"},
		{queueBackup{Queue: &types.Queue{Name: name}}, "queues/example.json"},
		{types.Prompt{Name: name}, "prompts/example.json"},
		{securityProfileBackup{SecurityProfile: &types.SecurityProfile{SecurityProfileName: name}},
			"security-profiles/example.json"},
		{types.AgentStatus{Name: name}, "agent-statuses/example.json"},
		{predefinedAttributeBackup{Name: name}, "predefined-attributes/example.json"},
		{taskTemplateBackup{Name: name}, "task-templates/example.json"},
		{viewBackup{View: types.View{Name: name}}, "views/example.json"},
		{types.Vocabulary{Name: name}, "vocabularies/example.json"},
		{types.Rule{Name: name}, "rules/example.json"},
		{emailAddressBackup{EmailAddress: aws.String("support@example.com")}, "email-addresses/support@example.com.json"},
		{types.EvaluationForm{EvaluationFormId: aws.String(testEvaluationFormID), Title: name},
			"evaluation-forms/" + testEvaluationFormID + ".json"},
		{phoneNumberBackup{PhoneNumber: &types.ClaimedPhoneNumberSummary{PhoneNumber: aws.String("+10000000000")}},
			"phone-numbers/+10000000000.json"},
		{trafficDistributionGroupBackup{TrafficDistributionGroup: &types.TrafficDistributionGroup{
			Id: aws.String(testTDGID), Name: name}}, "traffic-distribution-groups/" + testTDGID + ".json"},
		{crossRegionRouting{}, "common/cross-region-routing.json"},
		{dataTableBackup{DataTable: types.DataTable{Name: name}}, "data-tables/example.json"},
		{metricBackup{MetricDefinition: types.MetricDefinition{Id: aws.String(testMetricID), Name: name}},
			"metrics/" + testMetricID + ".json"},
		{types.Notification{Id: aws.String(testNotificationID)}, "notifications/" + testNotificationID + ".json"},
		{workspaceBackup{Workspace: types.Workspace{Name: name}}, "workspaces/example.json"},
		{testCaseBackup{TestCase: types.TestCase{Id: aws.String(testCaseID), Name: name}}, "test-cases/" + testCaseID + ".json"},
		{types.ExtractionDefinition{Name: name}, "extraction-definitions/example.json"},
		{types.Instance{}, "common/instance.json"},
		{[]types.Attribute{}, "common/attributes.json"},
		{lambdaStrings{}, "common/lambdas.json"},
		{types.LexBot{}, "common/lex-bots.json"},
		{[]types.LexBot{}, "common/lex-bots.json"},
		{[]types.LexV2Bot{}, "common/lex-v2-bots.json"},
		{[]storageConfigsBackup{}, "common/instance-storage-configs.json"},
		{approvedOrigins{}, "common/approved-origins.json"},
		{[]types.SecurityKey{}, "common/security-keys.json"},
		{[]integrationAssociationBackup{}, "common/integration-associations.json"},
		{[]types.AuthenticationProfile{}, "common/authentication-profiles.json"},
		{[]types.AttachedFilesConfigurationSummary{}, "common/attached-files-configurations.json"},
		{[]types.DefaultVocabulary{}, "common/default-vocabularies.json"},
	}
	for _, tt := range tests {
		got, err := buildPrefix("/", tt.in)
		if err != nil {
			t.Errorf("buildPrefix(%T): %v", tt.in, err)
			continue
		}
		if got != tt.want {
			t.Errorf("buildPrefix(%T) = %q, want %q", tt.in, got, tt.want)
		}
	}

	// Pointers and unknown types are refused
	for _, in := range []interface{}{&types.ContactFlow{Name: name}, "a string", nil} {
		if _, err := buildPrefix("/", in); err == nil {
			t.Errorf("buildPrefix(%T) gave no error", in)
		}
	}
}

func TestBuildPrefixList(t *testing.T) {
	tests := []struct {
		in   interface{}
		want string
	}{
		{[]types.RoutingProfileQueueConfigSummary{}, "routing-profile-queues/example.json"},
		{[]types.RoutingProfileManualAssignmentQueueConfigSummary{},
			"routing-profile-manual-assignment-queues/example.json"},
	}
	for _, tt := range tests {
		got, err := buildPrefixList("example", "/", tt.in)
		if err != nil {
			t.Errorf("buildPrefixList(%T): %v", tt.in, err)
			continue
		}
		if got != tt.want {
			t.Errorf("buildPrefixList(%T) = %q, want %q", tt.in, got, tt.want)
		}
	}
	if _, err := buildPrefixList("example", "/", types.ContactFlow{}); err == nil {
		t.Error("buildPrefixList(connect.ContactFlow) gave no error")
	}
}

func TestFileWriterInit(t *testing.T) {
	base := t.TempDir()
	fw := &FileWriter{BasePath: base}
	if err := fw.init(testInstanceID); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{
		string(Flows), string(FlowModules), string(FlowsRaw), string(RoutingProfiles), string(RoutingProfileQueues),
		string(Users), string(UserHierarchyGroups), string(Prompts), string(HoursOfOperation), string(QuickConnects),
		string(Queues), string(SecurityProfiles), string(PhoneNumbers), string(AgentStatuses),
		string(PredefinedAttributes), string(RoutingProfileManualQueues), string(TaskTemplates), string(Views),
		string(Rules), string(EvaluationForms), string(Vocabularies), string(FlowVersions),
		string(FlowModuleVersions), string(EmailAddresses), string(TrafficDistributionGroups),
		string(DataTables), string(Metrics), string(Notifications), string(Workspaces), string(TestCases),
		string(ExtractionDefinitions), common,
	} {
		fi, err := os.Stat(filepath.Join(base, testInstanceID, dir))
		if err != nil {
			t.Errorf("folder %s: %v", dir, err)
			continue
		}
		if !fi.IsDir() {
			t.Errorf("%s is not a folder", dir)
		}
	}
	// A second init over the same folders succeeds
	if err := fw.init(testInstanceID); err != nil {
		t.Errorf("second init: %v", err)
	}
}

func TestFileWriterRefusesUnknownType(t *testing.T) {
	fw := &FileWriter{BasePath: t.TempDir()}
	if err := fw.init(testInstanceID); err != nil {
		t.Fatal(err)
	}
	if err := fw.write("a string"); err == nil {
		t.Error("write of an unknown type gave no error")
	}
	if err := fw.writeList("example", "a string"); err == nil {
		t.Error("writeList of an unknown type gave no error")
	}
	if err := fw.writeFlowString("example", "not json"); err == nil {
		t.Error("writeFlowString of invalid JSON gave no error")
	}
}

// TestS3WriterKeys checks the object keys have no leading slash and no empty folders, whatever the destination URL
// looks like (https://github.com/sethkor/connect-backup/issues/62)
func TestS3WriterKeys(t *testing.T) {
	keys := func(prefix string) []string {
		return []string{
			prefix + testInstanceID + "/flows/example-flow.json",
			prefix + testInstanceID + "/prompts/example-prompt.wav",
			prefix + testInstanceID + "/flows-raw/example-flow.json",
		}
	}
	tests := []struct {
		dest string
		want []string
	}{
		{"s3://example-bucket/prefix", keys("prefix/")},
		{"s3://example-bucket/prefix/", keys("prefix/")},
		{"s3://example-bucket//prefix//", keys("prefix/")},
		{"s3://example-bucket/a/b", keys("a/b/")},
		{"s3://example-bucket", keys("")},
		{"s3://example-bucket/", keys("")},
	}
	for _, tt := range tests {
		t.Run(tt.dest, func(t *testing.T) {
			dest, err := url.Parse(tt.dest)
			if err != nil {
				t.Fatal(err)
			}
			fake := newFakeS3()
			s3w := &S3Writer{Destination: *dest, S3Client: fake}
			if err := s3w.init(testInstanceID); err != nil {
				t.Fatal(err)
			}
			if err := s3w.write(testFlow()); err != nil {
				t.Fatal(err)
			}
			if err := s3w.writePromptAudio("example-prompt", testAudio); err != nil {
				t.Fatal(err)
			}
			if err := s3w.writeFlowString("example-flow", testFlowContent); err != nil {
				t.Fatal(err)
			}
			if got := fake.keys(); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("keys = %q, want %q", got, tt.want)
			}
			for _, p := range fake.puts {
				if aws.ToString(p.Bucket) != testBucket {
					t.Errorf("bucket = %q, want %q", aws.ToString(p.Bucket), testBucket)
				}
			}
		})
	}
}

// TestS3WriterACL checks objects are put with no ACL by default and with bucket-owner-full-control only when asked,
// on both write paths (https://github.com/sethkor/connect-backup/issues/78)
func TestS3WriterACL(t *testing.T) {
	tests := []struct {
		name  string
		owner bool
		want  s3types.ObjectCannedACL
	}{
		{"default", false, ""},
		{"bucket owner full control", true, s3types.ObjectCannedACLBucketOwnerFullControl},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dest, err := url.Parse("s3://" + testBucket + "/prefix")
			if err != nil {
				t.Fatal(err)
			}
			fake := newFakeS3()
			s3w := &S3Writer{Destination: *dest, S3Client: fake, BucketOwnerFullControl: tt.owner}
			if err := s3w.init(testInstanceID); err != nil {
				t.Fatal(err)
			}
			// write and writeList go through writeRawObj; writeFlowString and writePromptAudio put their own objects
			if err := s3w.write(testFlow()); err != nil {
				t.Fatal(err)
			}
			if err := s3w.writeList("example", []types.RoutingProfileQueueConfigSummary{}); err != nil {
				t.Fatal(err)
			}
			if err := s3w.writeFlowString("example-flow", testFlowContent); err != nil {
				t.Fatal(err)
			}
			if err := s3w.writePromptAudio("example-prompt", testAudio); err != nil {
				t.Fatal(err)
			}
			if len(fake.puts) != 4 {
				t.Fatalf("%d objects put, want 4", len(fake.puts))
			}
			for _, p := range fake.puts {
				if p.ACL != tt.want {
					t.Errorf("%s: ACL = %q, want %q", aws.ToString(p.Key), p.ACL, tt.want)
				}
			}
		})
	}
}

// TestFileWriterModes checks backups are readable by their owner only: folders 0700, files 0600, including the
// folders and rewritten files of an older backup (https://github.com/sethkor/connect-backup/issues/63). Windows has
// no such modes.
func TestFileWriterModes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no Unix permission bits")
	}
	base := t.TempDir()
	// A backup an older version made: a folder 0744 and a file 0644, which this run rewrites
	flows := filepath.Join(base, testInstanceID, string(Flows))
	if err := os.MkdirAll(flows, 0o744); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(flows, 0o744); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(flows, "example-flow.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}

	fw := &FileWriter{BasePath: base}
	if err := fw.init(testInstanceID); err != nil {
		t.Fatal(err)
	}
	if err := fw.write(testFlow()); err != nil {
		t.Fatal(err)
	}
	if err := fw.writePromptAudio("example-prompt", testAudio); err != nil {
		t.Fatal(err)
	}
	if err := fw.writeFlowString("example-flow", testFlowContent); err != nil {
		t.Fatal(err)
	}

	root := filepath.Join(base, testInstanceID)
	checked := 0
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		want := fs.FileMode(0o600)
		if d.IsDir() {
			want = 0o700
		}
		if got := fi.Mode().Perm(); got != want {
			t.Errorf("%s: mode %o, want %o", p, got, want)
		}
		checked++
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// The instance folder, its 32 child folders and the 3 files
	if checked != 36 {
		t.Errorf("checked %d paths, want 36", checked)
	}
}

func TestS3WriterRefusesOtherSchemes(t *testing.T) {
	dest, _ := url.Parse("https://example.com/prefix")
	fake := newFakeS3()
	s3w := &S3Writer{Destination: *dest, S3Client: fake}
	if err := s3w.init(testInstanceID); err != nil {
		t.Fatal(err)
	}
	if err := s3w.write(testFlow()); err == nil {
		t.Error("write to an https URL gave no error")
	}
	if err := s3w.writeFlowString("example-flow", testFlowContent); err == nil {
		t.Error("writeFlowString to an https URL gave no error")
	}
	if err := s3w.writePromptAudio("example-prompt", testAudio); err == nil {
		t.Error("writePromptAudio to an https URL gave no error")
	}
	if len(fake.puts) != 0 {
		t.Errorf("wrote %q", fake.keys())
	}
}

// recordingHTTPClient records the path of every request and sends none
type recordingHTTPClient struct{ paths []string }

func (c *recordingHTTPClient) Do(r *http.Request) (*http.Response, error) {
	c.paths = append(c.paths, r.URL.EscapedPath())
	return nil, errors.New("no network in tests")
}

// TestS3KeysMatchOldLayout checks the keys address the same objects as the old ones: aws-sdk-go v1 cleaned the
// request path (path.Clean), so the old keys' leading and doubled slashes never reached S3, and backups made before the
// fix have the keys written now. The request v2 makes for a key is the path v1 made for the old one. No request is
// sent.
func TestS3KeysMatchOldLayout(t *testing.T) {
	httpClient := &recordingHTTPClient{}
	svc := s3.New(s3.Options{
		Region:       "us-east-1",
		Credentials:  credentials.NewStaticCredentialsProvider("AKIDEXAMPLE", "SECRETEXAMPLE", ""),
		UsePathStyle: true,
		HTTPClient:   httpClient,
		Retryer:      aws.NopRetryer{},
	})
	newKey := "prefix/" + testInstanceID + "/flows/example-flow.json"
	if _, err := svc.GetObject(context.Background(), &s3.GetObjectInput{Bucket: aws.String(testBucket), Key: aws.String(newKey)}); err == nil {
		t.Fatal("GetObject sent a request")
	}
	// The path aws-sdk-go v1 requested for the old key "/prefix/<instance>//flows/example-flow.json"
	want := "/" + testBucket + "/prefix/" + testInstanceID + "/flows/example-flow.json"
	if len(httpClient.paths) != 1 || httpClient.paths[0] != want {
		t.Errorf("request paths = %q, want [%q]", httpClient.paths, want)
	}
}

// TestFailedRewriteKeepsLastFile checks a write that stops part-way (a full disk) leaves the last backup's file as it
// was, for each kind of file FileWriter rewrites, and nothing else in the folder
// (https://github.com/sethkor/connect-backup/issues/263)
func TestFailedRewriteKeepsLastFile(t *testing.T) {
	fw := &FileWriter{BasePath: t.TempDir()}
	if err := fw.init(testInstanceID); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		file  string
		write func() error
	}{
		{"flows/example-flow.json", func() error { return fw.write(testFlow()) }},
		{"flows-raw/example-flow.json", func() error { return fw.writeFlowString("example-flow", testFlowContent) }},
		{"prompts/example-prompt.wav", func() error { return fw.writePromptAudio("example-prompt", testAudio) }},
	} {
		t.Run(tt.file, func(t *testing.T) {
			name := filepath.Join(fw.path, filepath.FromSlash(tt.file))
			if err := tt.write(); err != nil {
				t.Fatal(err)
			}
			before, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}

			t.Cleanup(func() { writeTo = (*os.File).Write })
			writeTo = func(f *os.File, b []byte) (int, error) {
				n, err := f.Write(b[:len(b)/2])
				return n, errors.Join(err, &fs.PathError{Op: "write", Path: f.Name(), Err: errBoom})
			}
			if err := tt.write(); !errors.Is(err, errBoom) {
				t.Errorf("the failed write gave %v, want it to wrap %v", err, errBoom)
			}

			after, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(after, before) {
				t.Errorf("the last backup's file holds %q, want it left as %q", after, before)
			}
			entries, err := os.ReadDir(filepath.Dir(name))
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 1 {
				t.Errorf("the folder holds %v, want only the last backup's file", entries)
			}
		})
	}
}

// TestWriteFileTightensBeforeWriting checks a file an older version wrote 0644 is 0600 before its new content goes
// in, so the new content is never readable by others (https://github.com/sethkor/connect-backup/issues/81)
func TestWriteFileTightensBeforeWriting(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no Unix permission bits")
	}
	name := filepath.Join(t.TempDir(), "example.user.json")
	if err := os.WriteFile(name, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(name, 0644); err != nil { // WriteFile's mode is subject to the umask, Chmod's isn't
		t.Fatal(err)
	}

	var contentAtChmod []string
	t.Cleanup(func() { chmod = os.Chmod })
	chmod = func(n string, mode os.FileMode) error {
		b, err := os.ReadFile(n)
		if err != nil {
			t.Fatal(err)
		}
		contentAtChmod = append(contentAtChmod, string(b))
		return os.Chmod(n, mode)
	}

	if err := writeFile(name, []byte("new"), nil); err != nil {
		t.Fatal(err)
	}
	if want := []string{"old"}; !reflect.DeepEqual(contentAtChmod, want) {
		t.Errorf("content when chmod ran = %q, want %q: set the mode before writing", contentAtChmod, want)
	}
	fi, err := os.Stat(name)
	if err != nil {
		t.Fatal(err)
	}
	if got := fi.Mode().Perm(); got != backupFileMode {
		t.Errorf("mode = %v, want %v", got, backupFileMode)
	}
	if b, _ := os.ReadFile(name); string(b) != "new" {
		t.Errorf("content = %q, want new", b)
	}
}

// TestWriteFileChmodFailureLoggedOnce checks a backup onto a drive that takes no modes logs one line, naming the
// folder but no file, since file names hold usernames (https://github.com/sethkor/connect-backup/issues/81)
func TestWriteFileChmodFailureLoggedOnce(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no Unix permission bits")
	}
	dir := t.TempDir()
	var names []string
	for _, n := range []string{"first.user.json", "second.user.json"} {
		name := filepath.Join(dir, n)
		if err := os.WriteFile(name, []byte("old"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(name, 0644); err != nil {
			t.Fatal(err)
		}
		names = append(names, name)
	}

	var logged bytes.Buffer
	log.SetOutput(&logged)
	fileModeFailureLogged.Store(false)
	t.Cleanup(func() {
		log.SetOutput(os.Stderr)
		chmod = os.Chmod
		fileModeFailureLogged.Store(false)
	})
	chmod = func(n string, _ os.FileMode) error {
		return &fs.PathError{Op: "chmod", Path: n, Err: syscall.EPERM}
	}

	for _, name := range names {
		if err := writeFile(name, []byte("new"), nil); err != nil {
			t.Fatalf("writeFile(%q) = %v, want the backup to go on", name, err)
		}
		if b, _ := os.ReadFile(name); string(b) != "new" {
			t.Errorf("%s content = %q, want new", name, b)
		}
	}
	out := logged.String()
	if got := strings.Count(out, "\n"); got != 1 {
		t.Errorf("logged %d lines, want 1:\n%s", got, out)
	}
	if !strings.Contains(out, dir) {
		t.Errorf("log %q doesn't name the folder %q", out, dir)
	}
	if strings.Contains(out, ".user") {
		t.Errorf("log %q names a file", out)
	}
}

// TestStdoutWriter checks what each kind of item prints, that a write that fails is an error, and that nothing is
// printed after it, where it might run into an item cut short
func TestStdoutWriter(t *testing.T) {
	old := os.Stdout
	t.Cleanup(func() { os.Stdout = old })
	dir := t.TempDir()
	stdout := func(name string) *os.File {
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = f.Close() })
		return f
	}
	closed := stdout("closed")
	if err := closed.Close(); err != nil {
		t.Fatal(err)
	}

	for name, tt := range map[string]struct {
		write func(*StdoutWriter) error
		want  string
	}{
		"prompt": {func(w *StdoutWriter) error { return w.write(types.Prompt{Name: aws.String("example-prompt")}) },
			`{"Name":"example-prompt"}` + "\n"},
		"list": {func(w *StdoutWriter) error {
			return w.writeList("example-profile", []types.RoutingProfileQueueConfigSummary{})
		}, "[]\n"},
		"raw flow": {func(w *StdoutWriter) error { return w.writeFlowString("example-flow", `{"Version":"1"}`) },
			"{\n  \"Version\": \"1\"\n}\n"},
	} {
		f := stdout(strings.ReplaceAll(name, " ", "-"))
		os.Stdout = f
		if err := tt.write(&StdoutWriter{}); err != nil {
			t.Errorf("%s: %v", name, err)
		}

		w := &StdoutWriter{}
		os.Stdout = closed
		if err := tt.write(w); !errors.Is(err, os.ErrClosed) {
			t.Errorf("%s, stdout closed: error %v, want %v", name, err, os.ErrClosed)
		}
		os.Stdout = f
		if err := tt.write(w); !errors.Is(err, errStreamStopped) {
			t.Errorf("%s, after a failed write: error %v, want %v", name, err, errStreamStopped)
		}

		got, err := os.ReadFile(f.Name())
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != tt.want {
			t.Errorf("%s: printed %q, want %q", name, got, tt.want)
		}
	}
}
