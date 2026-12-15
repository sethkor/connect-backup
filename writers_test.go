package connect_backup

import (
	"bytes"
	"io/fs"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/aws/aws-sdk-go/aws"
	"github.com/aws/aws-sdk-go/aws/credentials"
	"github.com/aws/aws-sdk-go/aws/session"
	"github.com/aws/aws-sdk-go/service/connect"
	"github.com/aws/aws-sdk-go/service/s3"
)

func TestBuildPrefix(t *testing.T) {
	name := aws.String("example")
	tests := []struct {
		in   interface{}
		want string
	}{
		{connect.ContactFlow{Name: name}, "flows/example.json"},
		{connect.ContactFlowModule{Name: name}, "flows-module/example.json"},
		{connect.RoutingProfile{Name: name}, "routing-profiles/example.json"},
		{backupRoutingProfileQueueSummary{routingProfile: "example"}, "routing-profile-queues/example.json"},
		{connect.User{Username: name}, "users/example.json"},
		{connect.HierarchyGroup{Name: name}, "user-hierarchy-groups/example.json"},
		{connect.HoursOfOperation{Name: name}, "hours-of-operation/example.json"},
		{[]*connect.QuickConnectSummary{}, "quick-connects/quick-connects.json"},
		{connect.HierarchyStructure{}, "common/user-hierarchy-structures.json"},
		{connect.Queue{Name: name}, "queues/example.json"},
		{connect.Instance{}, "common/instance.json"},
		{[]*connect.Attribute{}, "common/attributes.json"},
		{lambdaStrings{}, "common/lambdas.json"},
		{connect.LexBot{}, "common/lex-bots.json"},
		{[]*connect.LexBot{}, "common/lex-bots.json"},
		{[]*connect.LexV2Bot{}, "common/lex-v2-bots.json"},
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
	for _, in := range []interface{}{&connect.ContactFlow{Name: name}, "a string", nil} {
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
		{[]*connect.RoutingProfileQueueConfigSummary{}, "routing-profile-queues/example.json"},
		{[]*connect.PromptSummary{}, "prompts/example.json"},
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
	if _, err := buildPrefixList("example", "/", connect.ContactFlow{}); err == nil {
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
		string(Queues), common,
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
			prefix + testInstanceID + "/prompts/prompts.json",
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
			s3w := &S3Writer{Destination: *dest, s3Client: fake}
			if err := s3w.init(testInstanceID); err != nil {
				t.Fatal(err)
			}
			if err := s3w.write(testFlow()); err != nil {
				t.Fatal(err)
			}
			if err := s3w.writeList(string(Prompts), []*connect.PromptSummary{}); err != nil {
				t.Fatal(err)
			}
			if err := s3w.writeFlowString("example-flow", testFlowContent); err != nil {
				t.Fatal(err)
			}
			if got := fake.keys(); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("keys = %q, want %q", got, tt.want)
			}
			for _, p := range fake.puts {
				if aws.StringValue(p.Bucket) != testBucket {
					t.Errorf("bucket = %q, want %q", aws.StringValue(p.Bucket), testBucket)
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
	if err := fw.writeList(string(Prompts), []*connect.PromptSummary{}); err != nil {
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
	// The instance folder, its 12 child folders and the 3 files
	if checked != 16 {
		t.Errorf("checked %d paths, want 16", checked)
	}
}

func TestS3WriterRefusesOtherSchemes(t *testing.T) {
	dest, _ := url.Parse("https://example.com/prefix")
	fake := newFakeS3()
	s3w := &S3Writer{Destination: *dest, s3Client: fake}
	if err := s3w.init(testInstanceID); err != nil {
		t.Fatal(err)
	}
	if err := s3w.write(testFlow()); err == nil {
		t.Error("write to an https URL gave no error")
	}
	if err := s3w.writeFlowString("example-flow", testFlowContent); err == nil {
		t.Error("writeFlowString to an https URL gave no error")
	}
	if len(fake.puts) != 0 {
		t.Errorf("wrote %q", fake.keys())
	}
}

// TestS3KeysMatchOldLayout checks the new keys address the same objects as the old ones: aws-sdk-go v1 cleans the
// request path (path.Clean, unless DisableRestProtocolURICleaning is set, which connect-backup never sets), so the
// old keys' leading and doubled slashes never reached S3. Backups made before the fix therefore have the same keys.
// Building a request makes no network call.
func TestS3KeysMatchOldLayout(t *testing.T) {
	sess, err := session.NewSession(&aws.Config{
		Region:           aws.String("us-east-1"),
		Credentials:      credentials.NewStaticCredentials("AKIDEXAMPLE", "SECRETEXAMPLE", ""),
		S3ForcePathStyle: aws.Bool(true),
	})
	if err != nil {
		t.Fatal(err)
	}
	svc := s3.New(sess)
	requestPath := func(key string) string {
		req, _ := svc.GetObjectRequest(&s3.GetObjectInput{Bucket: aws.String(testBucket), Key: aws.String(key)})
		if err := req.Build(); err != nil {
			t.Fatalf("build request for %q: %v", key, err)
		}
		return req.HTTPRequest.URL.Path
	}
	oldKey := "/prefix/" + testInstanceID + "//flows/example-flow.json"
	newKey := "prefix/" + testInstanceID + "/flows/example-flow.json"
	if o, n := requestPath(oldKey), requestPath(newKey); o != n {
		t.Errorf("old key requests %q, new key requests %q", o, n)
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

	if err := writeFile(name, []byte("new")); err != nil {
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
		if err := writeFile(name, []byte("new")); err != nil {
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
