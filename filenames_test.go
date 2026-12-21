package connect_backup

import (
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// unescapeFileName undoes safeFileName for a name short enough not to be cut: each %XX followed by two hex digits
// back to its byte, any other "%" as it is
func unescapeFileName(t *testing.T, file string) string {
	t.Helper()
	s := strings.TrimSuffix(file, jsonExtn)
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) && isHex(s[i+1]) && isHex(s[i+2]) {
			v, err := strconv.ParseUint(s[i+1:i+3], 16, 8)
			if err != nil {
				t.Fatal(err)
			}
			b.WriteByte(byte(v))
			i += 2
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// trickyNames are names safeFileName must make safe, plus ones it must leave alone
var trickyNames = []string{
	"example-flow", "Sample inbound flow (first contact experience)", "example.user", "café ☕ 流れ", "100% sure",
	"50%", "%4", "%zz", "foo.", "foo ", ".", "..", "...", "", ".hidden",
	"a/b", "../../x", "..", `a\b`, `..\..\x`, "a:b", `<>:"|?*`, "a\x00b", "a\nb", "a\x7fb", "\xff\xfe", "%2F", "%2f",
	"a%2Fb", "a/b%", "CON", "con", "Con.flow", "CON .x", "NUL", "aux", "COM1", "lpt9", "COM¹", "CONIN$", "CONSOLE",
	"COM10", "%43ON",
}

func TestSafeFileName(t *testing.T) {
	tests := []struct{ name, want string }{
		// Names that need no change keep their file names
		{"example-flow", "example-flow.json"},
		{"Sample inbound flow (first contact experience)", "Sample inbound flow (first contact experience).json"},
		{"café ☕ 流れ", "café ☕ 流れ.json"},
		{"100% sure", "100% sure.json"},
		{"50%", "50%.json"},
		{"foo.", "foo..json"},
		{".", "..json"},
		{"..", "...json"},
		{"CONSOLE", "CONSOLE.json"},
		{"COM10", "COM10.json"},
		// Separators and traversal
		{"a/b", "a%2Fb.json"},
		{"../../x", "..%2F..%2Fx.json"},
		{`a\b`, "a%5Cb.json"},
		{`..\..\x`, "..%5C..%5Cx.json"},
		// What Windows refuses
		{"a:b", "a%3Ab.json"},
		{`<>:"|?*`, "%3C%3E%3A%22%7C%3F%2A.json"},
		{"a\x00b\nc\x7f", "a%00b%0Ac%7F.json"},
		{"CON", "%43ON.json"},
		{"con", "%63on.json"},
		{"Con.flow", "%43on.flow.json"},
		{"CON .x", "%43ON .x.json"},
		{"lpt9", "%6Cpt9.json"},
		{"COM¹", "%43OM¹.json"},
		// Not UTF-8
		{"\xff\xfe", "%FF%FE.json"},
		// A "%" that would read as an escape
		{"%2F", "%252F.json"},
		{"a%2Fb", "a%252Fb.json"},
		{"%43ON", "%2543ON.json"},
	}
	for _, tt := range tests {
		if got := safeFileName(tt.name); got != tt.want {
			t.Errorf("safeFileName(%q) = %q, want %q", tt.name, got, tt.want)
		}
	}
}

// TestSafeFileNameIsSafe checks every name gives one path element, no longer than any file system takes, that has
// nothing Windows refuses, and that decodes back to the name, so no two names share a file
func TestSafeFileNameIsSafe(t *testing.T) {
	seen := map[string]string{}
	for _, name := range trickyNames {
		got := safeFileName(name)
		if prev, ok := seen[got]; ok && prev != name {
			t.Errorf("%q and %q both give %q", prev, name, got)
		}
		seen[got] = name
		checkSafe(t, name, got)
		if back := unescapeFileName(t, got); back != name {
			t.Errorf("safeFileName(%q) = %q, which decodes to %q", name, got, back)
		}
	}
}

func checkSafe(t *testing.T, name, got string) {
	t.Helper()
	if got == "." || got == ".." || !strings.HasSuffix(got, jsonExtn) {
		t.Errorf("safeFileName(%q) = %q", name, got)
	}
	if strings.ContainsAny(got, `/\<>:"|?*`) || path.Base(got) != got || filepath.Base(got) != got {
		t.Errorf("safeFileName(%q) = %q, not one safe path element", name, got)
	}
	for _, r := range got {
		if r < 0x20 || r == 0x7f {
			t.Errorf("safeFileName(%q) = %q has a control character", name, got)
		}
	}
	if !utf8.ValidString(got) {
		t.Errorf("safeFileName(%q) = %q is not UTF-8", name, got)
	}
	if len(got) > maxFileName {
		t.Errorf("safeFileName(%q) is %d bytes, over %d", name, len(got), maxFileName)
	}
	if reservedOnWindows(got) {
		t.Errorf("safeFileName(%q) = %q is a Windows device name", name, got)
	}
}

// TestSafeFileNameLong checks a name too long for one path element is cut to fit, with a hash keeping it apart from
// other long names that start the same way
func TestSafeFileNameLong(t *testing.T) {
	long := strings.Repeat("a", 300)
	names := []string{
		long, long + "b", long + "c",
		strings.Repeat("流", 127),       // 381 bytes of UTF-8
		strings.Repeat("/", 127),       // 381 bytes escaped
		strings.Repeat("a", 251),       // just over with the extension
		strings.Repeat("a", 249) + "/", // the escape doesn't fit
		"CON." + long,
	}
	seen := map[string]string{}
	for _, name := range names {
		got := safeFileName(name)
		checkSafe(t, name, got)
		if !strings.Contains(got, longNameMark) {
			t.Errorf("safeFileName(%q) = %q has no hash", name, got)
		}
		if prev, ok := seen[got]; ok {
			t.Errorf("%q and %q both give %q", prev, name, got)
		}
		seen[got] = name
	}
	// The longest name that fits is left as it is
	fits := strings.Repeat("a", maxFileName-len(jsonExtn))
	if got := safeFileName(fits); got != fits+jsonExtn {
		t.Errorf("safeFileName of %d bytes = %q, want it unchanged", len(fits), got)
	}
}

func FuzzSafeFileName(f *testing.F) {
	for _, name := range trickyNames {
		f.Add(name)
	}
	f.Fuzz(func(t *testing.T, name string) {
		got := safeFileName(name)
		checkSafe(t, name, got)
		if !strings.Contains(got, longNameMark) {
			if back := unescapeFileName(t, got); back != name {
				t.Errorf("safeFileName(%q) = %q, which decodes to %q", name, got, back)
			}
		}
	})
}

// TestFileWriterStaysInFolder backs up objects with unsafe names to a folder and checks every file lands in its
// element's folder, under the backup folder
func TestFileWriterStaysInFolder(t *testing.T) {
	parent := t.TempDir()
	base := filepath.Join(parent, "backups")
	fw := &FileWriter{BasePath: base}
	if err := fw.init(testInstanceID); err != nil {
		t.Fatal(err)
	}
	names := []string{"a/b", "../../../x", `..\..\x`, "a:b", "CON", "example-flow"}
	for _, name := range names {
		flow := testFlow()
		flow.Name = aws.String(name)
		if err := fw.write(flow); err != nil {
			t.Errorf("write flow %q: %v", name, err)
		}
		if err := fw.writeFlowString(name, testFlowContent); err != nil {
			t.Errorf("writeFlowString %q: %v", name, err)
		}
		queue := queueBackup{Queue: &types.Queue{Name: aws.String(name), QueueId: aws.String(testQueueID)}}
		if err := fw.write(queue); err != nil {
			t.Errorf("write queue %q: %v", name, err)
		}
	}

	// Only the backup folder is in the parent
	entries, err := os.ReadDir(parent)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "backups" {
		var got []string
		for _, e := range entries {
			got = append(got, e.Name())
		}
		t.Errorf("parent holds %q, want only backups", got)
	}
	root := filepath.Join(base, testInstanceID)
	for _, dir := range []ConnectElement{Flows, FlowsRaw, Queues} {
		entries, err := os.ReadDir(filepath.Join(root, string(dir)))
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != len(names) {
			t.Errorf("%s holds %d entries, want %d", dir, len(entries), len(names))
		}
		for _, e := range entries {
			if !e.Type().IsRegular() {
				t.Errorf("%s/%s is not a file", dir, e.Name())
			}
		}
		for _, name := range names {
			if _, err := os.Stat(filepath.Join(root, string(dir), safeFileName(name))); err != nil {
				t.Errorf("%s for %q: %v", dir, name, err)
			}
		}
	}
}

// TestS3WriterEscapesKeys checks an unsafe name is one part of the object key
func TestS3WriterEscapesKeys(t *testing.T) {
	dest, err := url.Parse("s3://" + testBucket + "/prefix")
	if err != nil {
		t.Fatal(err)
	}
	fake := newFakeS3()
	s3w := &S3Writer{Destination: *dest, S3Client: fake}
	if err := s3w.init(testInstanceID); err != nil {
		t.Fatal(err)
	}
	flow := testFlow()
	flow.Name = aws.String("../../a/b")
	if err := s3w.write(flow); err != nil {
		t.Fatal(err)
	}
	if err := s3w.writeFlowString(*flow.Name, testFlowContent); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"prefix/" + testInstanceID + "/flows/..%2F..%2Fa%2Fb.json",
		"prefix/" + testInstanceID + "/flows-raw/..%2F..%2Fa%2Fb.json",
	}
	got := fake.keys()
	if len(got) != len(want) {
		t.Fatalf("keys = %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("key %d = %q, want %q", i, got[i], want[i])
		}
	}
}
