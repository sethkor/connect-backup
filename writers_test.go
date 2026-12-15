package connect_backup

import (
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/aws/aws-sdk-go/aws"
	"github.com/aws/aws-sdk-go/service/connect"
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

// TestS3WriterKeys pins the object keys the S3 writer asks for today.
// The doubled and leading slashes are https://github.com/sethkor/connect-backup/issues/62.
func TestS3WriterKeys(t *testing.T) {
	tests := []struct {
		dest string
		want []string
	}{
		{"s3://example-bucket/prefix", []string{
			"/prefix/" + testInstanceID + "//flows/example-flow.json",
			"/prefix/" + testInstanceID + "//prompts/prompts.json",
			"/prefix/" + testInstanceID + "//flows-raw/example-flow.json",
		}},
		{"s3://example-bucket", []string{
			"/" + testInstanceID + "//flows/example-flow.json",
			"/" + testInstanceID + "//prompts/prompts.json",
			"/" + testInstanceID + "//flows-raw/example-flow.json",
		}},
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
