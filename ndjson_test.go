package connect_backup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// ndjsonLine is one line an NDJSONWriter writes
type ndjsonLine struct {
	Instance string          `json:"instance"`
	Type     string          `json:"type"`
	File     string          `json:"file"`
	Item     json.RawMessage `json:"item"`
}

// ndjsonLines reads out's lines, each of which must be an object with these four members alone
func ndjsonLines(t *testing.T, out string) []ndjsonLine {
	t.Helper()
	if out != "" && !strings.HasSuffix(out, "\n") {
		t.Errorf("the last line has no newline: %q", out[max(0, len(out)-80):])
	}
	var lines []ndjsonLine
	for text := range strings.Lines(out) {
		var l ndjsonLine
		d := json.NewDecoder(strings.NewReader(text))
		d.DisallowUnknownFields()
		if err := d.Decode(&l); err != nil {
			t.Fatalf("line %d: %v", len(lines)+1, err)
		}
		if d.More() {
			t.Errorf("line %d holds more than one value", len(lines)+1)
		}
		lines = append(lines, l)
	}
	return lines
}

// TestNDJSONGolden checks a backup as NDJSON has one line for each file of the golden backup but prompt audio, naming
// it, with the same JSON
func TestNDJSONGolden(t *testing.T) {
	var out bytes.Buffer
	cb := ConnectBackup{
		Svc:             &fakeConnect{},
		Lex:             &fakeLex{},
		TheWriter:       &NDJSONWriter{Out: &out},
		RawFlow:         true,
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
	}
	if err := cb.Backup(context.Background()); err != nil {
		t.Fatal(err)
	}

	var got []string
	for _, l := range ndjsonLines(t, out.String()) {
		file := l.Instance + "/" + l.File
		got = append(got, file)

		wantType := path.Dir(l.File)
		if wantType == common {
			wantType = strings.TrimSuffix(path.Base(l.File), jsonExtn)
		}
		if l.Type != wantType {
			t.Errorf("%s: type %q, want %q", file, l.Type, wantType)
		}

		golden, err := os.ReadFile(filepath.Join(goldenDir, filepath.FromSlash(file)))
		if err != nil {
			t.Error(err)
			continue
		}
		var want bytes.Buffer
		if err := json.Compact(&want, golden); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		if string(l.Item) != want.String() {
			t.Errorf("%s: item differs from the file\ngot:  %s\nwant: %s", file, l.Item, want.String())
		}
	}
	slices.Sort(got)
	want := slices.DeleteFunc(listFiles(t, goldenDir), func(f string) bool { return path.Ext(f) != jsonExtn || path.Base(f) == "manifest.json" })
	if !slices.Equal(got, want) {
		t.Errorf("lines for files\n%q, want\n%q", got, want)
	}
}

// TestNDJSONOneLine checks an item stays on one line, whole, and reads back as it was: a flow with line breaks between
// its tokens, characters some readers end a line at in its name and a string, and more in it than a buffer holds
func TestNDJSONOneLine(t *testing.T) {
	text := "a\u2028b\u2029c\u0085d" + strings.Repeat("0123456789abcdef", 1<<17) // 2 MiB
	name := "example\u2028flow"
	var out bytes.Buffer
	w := &NDJSONWriter{Out: &out}
	if err := w.init(testInstanceID); err != nil {
		t.Fatal(err)
	}
	if err := w.writeFlowString(name, "{\r\n  \"Text\": \""+text+"\",\n  \"Next\": \"x\\ny\"\n}\n"); err != nil {
		t.Fatal(err)
	}
	if strings.Count(out.String(), "\n") != 1 || strings.ContainsAny(out.String(), "\r\u0085\u2028\u2029") {
		t.Error("the line holds a line break before its end")
	}
	lines := ndjsonLines(t, out.String())
	if len(lines) != 1 {
		t.Fatalf("%d lines, want 1", len(lines))
	}
	if want := "flows-raw/" + name + ".json"; lines[0].File != want || lines[0].Type != "flows-raw" {
		t.Errorf("file %q, type %q, want %q, flows-raw", lines[0].File, lines[0].Type, want)
	}
	var item struct{ Text, Next string }
	if err := json.Unmarshal(lines[0].Item, &item); err != nil {
		t.Fatal(err)
	}
	if item.Text != text || item.Next != "x\ny" {
		t.Errorf("the flow's strings changed: %d bytes of %d, %q", len(item.Text), len(text), item.Next)
	}
}

// TestNDJSONInvalidItem checks a flow whose content isn't JSON is an error that writes nothing and doesn't stop later
// items
func TestNDJSONInvalidItem(t *testing.T) {
	var out bytes.Buffer
	w := &NDJSONWriter{Out: &out}
	for _, flow := range []string{"", "{", "{}{}"} {
		if err := w.writeFlowString("example-flow", flow); err == nil || out.Len() != 0 {
			t.Errorf("content %q: error %v, %q written, want an error and nothing", flow, err, out.String())
		}
	}
	if err := w.writeFlowString("example-flow", "{}"); err != nil || out.Len() == 0 {
		t.Errorf("after them: error %v, %q written, want the flow", err, out.String())
	}
}

// cutShortWriter takes part of its second write, then fails it, and would take any after that, as a disk that was full
// for a moment does
type cutShortWriter struct {
	bytes.Buffer
	writes int
}

func (w *cutShortWriter) Write(p []byte) (int, error) {
	if w.writes++; w.writes == 2 {
		n, _ := w.Buffer.Write(p[:len(p)/2])
		return n, errBoom
	}
	return w.Buffer.Write(p)
}

// usersContext is a Connect client that keeps the context users are listed with, and fails that call as the SDK does
// once the context has ended
type usersContext struct {
	*fakeConnect
	err error
}

func (f *usersContext) ListUsers(ctx context.Context, in *connect.ListUsersInput, opts ...func(*connect.Options)) (*connect.ListUsersOutput, error) {
	if f.err = ctx.Err(); f.err != nil {
		return nil, f.err
	}
	return f.fakeConnect.ListUsers(ctx, in, opts...)
}

// TestNDJSONWriteFails checks a failed write fails the backup, that nothing is written after the line it cut short, and
// that the backup stops there: later calls are cancelled, and the failure is reported once
func TestNDJSONWriteFails(t *testing.T) {
	out := &cutShortWriter{}
	svc := &usersContext{fakeConnect: &fakeConnect{}}
	cb := ConnectBackup{
		Svc:             svc,
		TheWriter:       &NDJSONWriter{Out: out},
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
		tally:           newTally(),
	}
	err := cb.Backup(context.Background())
	if !errors.Is(err, errBoom) || strings.Count(err.Error(), "\n") != 0 {
		t.Errorf("Backup() = %v, want %v alone", err, errBoom)
	}
	if !errors.Is(svc.err, context.Canceled) {
		t.Errorf("users were listed after the failure: context error %v, want %v", svc.err, context.Canceled)
	}
	if out.writes != 2 || strings.Count(out.String(), "\n") != 1 {
		t.Errorf("%d writes, %d whole lines, want 2 and 1", out.writes, strings.Count(out.String(), "\n"))
	}
	if cb.tally.written[Flows] != 0 || cb.tally.failed[Flows] == 0 {
		t.Errorf("flows after it: %d written, %d failed, want them all failed", cb.tally.written[Flows], cb.tally.failed[Flows])
	}
}

// TestNDJSONClosedStdout checks a write to an os.Stdout that takes none is an error: with no Out, that's where the lines go
func TestNDJSONClosedStdout(t *testing.T) {
	wr, err := os.Create(filepath.Join(t.TempDir(), "stdout"))
	if err != nil {
		t.Fatal(err)
	}
	if err := wr.Close(); err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	t.Cleanup(func() { os.Stdout = old })
	os.Stdout = wr
	if err := new(NDJSONWriter).writeFlowString("example-flow", "{}"); !errors.Is(err, os.ErrClosed) {
		t.Errorf("writeFlowString() = %v, want %v", err, os.ErrClosed)
	}
}

// TestNDJSONConcurrent checks items written at once each keep a line to themselves
func TestNDJSONConcurrent(t *testing.T) {
	const flows = 50
	var out bytes.Buffer // not safe for concurrent use itself, so -race sees two writes at once
	w := &NDJSONWriter{Out: &out}
	var wg sync.WaitGroup
	for i := range flows {
		wg.Go(func() {
			if err := w.writeFlowString(fmt.Sprintf("flow-%d", i), fmt.Sprintf(`{"N":%d}`, i)); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	lines := ndjsonLines(t, out.String())
	if len(lines) != flows {
		t.Errorf("%d lines, want %d", len(lines), flows)
	}
	for _, l := range lines {
		var item struct{ N int }
		if err := json.Unmarshal(l.Item, &item); err != nil {
			t.Fatal(err)
		}
		if want := fmt.Sprintf("flows-raw/flow-%d.json", item.N); l.File != want {
			t.Errorf("flow %d's line is for %s", item.N, l.File)
		}
	}
}

// TestNDJSONFlowByName checks one flow's versions and aliases get a line too, as they get a file, without AllVersions
func TestNDJSONFlowByName(t *testing.T) {
	var out bytes.Buffer
	cb := ConnectBackup{
		Svc:             &fakeConnect{},
		TheWriter:       &NDJSONWriter{Out: &out},
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
	}
	if err := cb.BackupFlowByName(context.Background(), "example-flow"); err != nil {
		t.Fatal(err)
	}
	var files []string
	for _, l := range ndjsonLines(t, out.String()) {
		files = append(files, l.File)
	}
	if want := []string{"flows/example-flow.json", "flow-versions/example-flow.json"}; !slices.Equal(files, want) {
		t.Errorf("lines for %q, want %q", files, want)
	}
}

// failingAt fails the write of the first line that holds text, as a full disk fails os.Stdout's
type failingAt struct {
	text   string
	failed bool
}

func (w *failingAt) Write(p []byte) (int, error) {
	if !bytes.Contains(p, []byte(w.text)) {
		return len(p), nil
	}
	w.failed = true
	return 0, &os.PathError{Op: "write", Path: "/dev/stdout", Err: errBoom}
}

// messages is a Reporter that keeps what a backup says after out has failed, but for the summary
type messages struct {
	quietReporter
	out  *failingAt
	late []string
}

func (m *messages) keep(text string) {
	if m.out.failed {
		m.late = append(m.late, text)
	}
}

func (m *messages) start(_ ConnectElement, title string)          { m.keep(title) }
func (m *messages) item(_ ConnectElement, _ outcome, text string) { m.keep(text) }
func (m *messages) message(_ slog.Level, text string)             { m.keep(text) }

// TestStreamFailureReportedOnce checks a failed write is returned and reported once, whatever item it was for: a user's,
// phone number's or email address's error has the item's path taken off (withoutPath). Nothing else is said after it.
func TestStreamFailureReportedOnce(t *testing.T) {
	for _, kind := range []ConnectElement{Attributes, LexBots, Flows, Users, PhoneNumbers, EmailAddresses,
		RoutingProfileQueues, Queues, EvaluationForms} {
		out := &failingAt{text: `"type":"` + string(kind) + `"`}
		said := &messages{out: out}
		cb := ConnectBackup{
			Svc:             &fakeConnect{},
			TheWriter:       &NDJSONWriter{Out: out},
			ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
			Reporter:        said,
		}
		err := cb.Backup(context.Background())
		if !out.failed {
			t.Errorf("%s: no line was written", kind)
			continue
		}
		if !errors.Is(err, errBoom) || strings.Count(err.Error(), errBoom.Error()) != 1 || strings.Contains(err.Error(), "\n") {
			t.Errorf("%s: Backup() = %v, want %v alone, once", kind, err, errBoom)
		}
		if len(said.late) != 1 || !strings.Contains(said.late[0], errBoom.Error()) {
			t.Errorf("%s: reported %q after the failure, want the failure alone", kind, said.late)
		}
	}
}

// TestStreamFailureAlwaysReturned checks a backup never passes once its output has failed, even when every error left
// is one that's only counted, as for a writer that had failed before the backup began
func TestStreamFailureAlwaysReturned(t *testing.T) {
	w := &NDJSONWriter{Out: &cutShortWriter{writes: 1}}
	if err := w.writeFlowString("example-flow", "{}"); !errors.Is(err, errBoom) {
		t.Fatalf("writeFlowString() = %v, want %v", err, errBoom)
	}
	cb := ConnectBackup{
		Svc:             &fakeConnect{},
		TheWriter:       w,
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
	}
	if err := cb.Backup(context.Background()); !errors.Is(err, errBoom) {
		t.Errorf("Backup() = %v, want it to wrap %v", err, errBoom)
	}
	if err := cb.BackupFlowByName(context.Background(), "example-flow"); !errors.Is(err, errBoom) {
		t.Errorf("BackupFlowByName() = %v, want it to wrap %v", err, errBoom)
	}
}

// TestCancelledBackupReported checks a backup its caller cancels still reports it: only a failed output keeps
// cancelled calls quiet
func TestCancelledBackupReported(t *testing.T) {
	cb := ConnectBackup{
		Svc:             failing("ListUsers", context.Canceled),
		TheWriter:       &NDJSONWriter{Out: new(bytes.Buffer)},
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
	}
	if err := cb.Backup(context.Background()); !errors.Is(err, context.Canceled) {
		t.Errorf("Backup() = %v, want it to wrap %v", err, context.Canceled)
	}
}
