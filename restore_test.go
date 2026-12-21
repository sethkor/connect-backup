package connect_backup

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

// TestRestoreRefusesOtherElements checks Restore refuses an element it can't restore, the user hierarchy types
// included, with an error naming it and the supported types, before any call
// (https://github.com/sethkor/connect-backup/issues/106)
func TestRestoreRefusesOtherElements(t *testing.T) {
	for _, element := range []ConnectElement{Queues, SecurityProfiles, PhoneNumbers, UserHierarchyGroups, UserHierarchyStructure} {
		fake := &fakeConnect{}
		cr := ConnectRestore{Element: element, ConnectSvc: fake}
		err := cr.Restore(context.Background())
		if !errors.Is(err, ErrUnsupportedRestoreType) {
			t.Errorf("restoring %s: Restore() = %v, want ErrUnsupportedRestoreType", element, err)
			continue
		}
		for _, want := range append([]string{string(element)}, RestoreTypeNames()...) {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("restoring %s: error %q doesn't name %q", element, err, want)
			}
		}
		if len(fake.calls) != 0 {
			t.Errorf("restoring %s: calls = %v, want none", element, fake.calls)
		}
	}
}

// TestRestoreHandlesEveryType checks every type restore --type offers (RestoreTypes) reaches its restore: each fails
// reading a missing source, not as an unsupported type (https://github.com/sethkor/connect-backup/issues/106)
func TestRestoreHandlesEveryType(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.json")
	for _, element := range RestoreTypes {
		cr := ConnectRestore{Element: element, Source: missing, ConnectSvc: &fakeConnect{}}
		err := cr.Restore(context.Background())
		if err == nil || errors.Is(err, ErrUnsupportedRestoreType) {
			t.Errorf("restoring %s from a missing file: Restore() = %v, want a read error", element, err)
		}
	}
}

// TestCleanS3Key checks keys are cleaned as aws-sdk-go v1 cleaned them, a trailing "/" kept
// (https://github.com/sethkor/connect-backup/issues/101)
func TestCleanS3Key(t *testing.T) {
	tests := []struct {
		key, want string
		ok        bool
	}{
		{"prefix/flows/a.json", "prefix/flows/a.json", true},
		{"/prefix//flows/./a.json", "prefix/flows/a.json", true},
		{"../prefix/x/../flows/a.json", "prefix/flows/a.json", true},
		{"prefix/flows/a.json/", "prefix/flows/a.json/", true},
		{"prefix//flows/a.json//", "prefix/flows/a.json/", true},
		{"", "", false},
		{"/", "", false},
		{"./", "", false},
		{"../", "", false},
	}
	for _, tt := range tests {
		got, ok := cleanS3Key(tt.key)
		if got != tt.want || ok != tt.ok {
			t.Errorf("cleanS3Key(%q) = %q, %v, want %q, %v", tt.key, got, ok, tt.want, tt.ok)
		}
	}
}

func TestS3Object(t *testing.T) {
	tests := []struct {
		source, bucket, key string
		ok                  bool
	}{
		{"s3://example-bucket/prefix/flows/Sales%2FSupport.json", "example-bucket", "prefix/flows/Sales%2FSupport.json", true},
		{"S3://example-bucket/100% sure.json", "example-bucket", "100% sure.json", true},
		{"s3://example-bucket/a#1?.json", "example-bucket", "a#1?.json", true},
		{"s3://example-bucket", "example-bucket", "", true},
		{"/tmp/flows/Sales%2FSupport.json", "", "", false},
		{"s3:/", "", "", false},
	}
	for _, tt := range tests {
		bucket, key, ok := s3Object(tt.source)
		if bucket != tt.bucket || key != tt.key || ok != tt.ok {
			t.Errorf("s3Object(%q) = %q, %q, %v, want %q, %q, %v", tt.source, bucket, key, ok, tt.bucket, tt.key, tt.ok)
		}
	}
}

// TestReadSourceCleansS3Key reads s3:// sources with a "//", a leading "/", a "." or a ".." in the key: GetObject must get
// the cleaned key, as aws-sdk-go v1 sent it (https://github.com/sethkor/connect-backup/issues/98), and a source with
// no object key left must fail without a GetObject.
func TestReadSourceCleansS3Key(t *testing.T) {
	const key = "prefix/flows/Sales%2FSupport.json"
	tests := []struct {
		source string
		ok     bool
	}{
		{"s3://" + testBucket + "/" + key, true},
		{"s3://" + testBucket + "//" + key, true},
		{"s3://" + testBucket + "/prefix//flows/Sales%2FSupport.json", true},
		{"s3://" + testBucket + "/prefix/./flows/Sales%2FSupport.json", true},
		{"s3://" + testBucket + "/prefix/x/../flows/Sales%2FSupport.json", true},
		{"s3://" + testBucket + "/../prefix/flows/Sales%2FSupport.json", true},
		{"s3://" + testBucket, false},
		{"s3://" + testBucket + "/", false},
		{"s3://" + testBucket + "//", false},
		{"s3://" + testBucket + "/.", false},
		{"s3://" + testBucket + "/./", false},
		{"s3://" + testBucket + "/..", false},
	}
	for _, tt := range tests {
		t.Run(tt.source, func(t *testing.T) {
			s3Fake := newFakeS3()
			s3Fake.objects[testBucket+"\x00"+key] = []byte("{}")
			cr := ConnectRestore{S3Svc: s3Fake}
			data, err := cr.readSource(context.Background(), tt.source)
			if !tt.ok {
				if err == nil {
					t.Errorf("readSource(%q) = %q, want an error", tt.source, data)
				}
				if len(s3Fake.gets) != 0 {
					t.Errorf("GetObject keys = %q, want none", s3Fake.gets)
				}
				return
			}
			if err != nil {
				t.Fatalf("readSource(%q): %v", tt.source, err)
			}
			if len(s3Fake.gets) != 1 || s3Fake.gets[0] != key {
				t.Errorf("GetObject keys = %q, want [%q]", s3Fake.gets, key)
			}
			if string(data) != "{}" {
				t.Errorf("data = %q, want %q", data, "{}")
			}
		})
	}
}

func TestSiblingSource(t *testing.T) {
	tests := []struct{ source, want string }{
		{"s3://example-bucket/prefix/" + testInstanceID + "/routing-profiles/Sales%2FSupport.json",
			"s3://example-bucket/prefix/" + testInstanceID + "/routing-profile-queues/" + testProfileID + ".json"},
		{"s3://example-bucket/" + testInstanceID + "/routing-profiles/a.json",
			"s3://example-bucket/" + testInstanceID + "/routing-profile-queues/" + testProfileID + ".json"},
		{filepath.Join("backup", testInstanceID, "routing-profiles", "a.json"),
			filepath.Join("backup", testInstanceID, "routing-profile-queues", testProfileID+".json")},
	}
	for _, tt := range tests {
		cr := ConnectRestore{Source: tt.source}
		if got := cr.siblingSource(RoutingProfileQueues, safeFileName(testProfileID)); got != tt.want {
			t.Errorf("siblingSource(%q) = %q, want %q", tt.source, got, tt.want)
		}
	}
}
