package connect_backup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// captureLog sends the log package's output to the buffer it returns, for the test
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return &logged
}

// debugJSON is a SlogReporter writing every record to w as JSON
func debugJSON(w io.Writer) Reporter {
	return SlogReporter(slog.New(slog.NewJSONHandler(w, &slog.HandlerOptions{Level: slog.LevelDebug})))
}

// jsonLines decodes each line of out, which must all be JSON objects
func jsonLines(t *testing.T, out string) []map[string]any {
	t.Helper()
	var records []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		var r map[string]any
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("line %q isn't JSON: %v", line, err)
		}
		records = append(records, r)
	}
	return records
}

// backupReporting backs up an instance with a skipped queue, a user that fails, and the flows' versions denied (a warning,
// and a failure), reporting to r
func backupReporting(t *testing.T, r Reporter) {
	t.Helper()
	cb := ConnectBackup{
		Svc: &fakeConnect{errs: map[string]error{
			"DescribeQueue":          &types.ResourceNotFoundException{Message: aws.String("the resource was not found")},
			"DescribeUser":           errBoom,
			"ListContactFlowAliases": &types.AccessDeniedException{Message: aws.String("denied")},
		}},
		TheWriter:       &FileWriter{BasePath: t.TempDir()},
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
		Reporter:        r,
	}
	if err := cb.Backup(context.Background()); !errors.Is(err, errBoom) {
		t.Fatalf("Backup() = %v, want it to wrap %v", err, errBoom)
	}
}

// wantSummary checks out ends with the summary, holding the counts backupReporting makes
func wantSummary(t *testing.T, out string) {
	t.Helper()
	_, summary, ok := strings.Cut(out, "Summary: written, failed and skipped per resource type\n")
	if !ok {
		t.Fatalf("no summary in:\n%s", out)
	}
	got := map[string]string{}
	for _, line := range strings.Split(strings.TrimRight(summary, "\n"), "\n") {
		if i := strings.Index(line, "  "); i >= 0 { // after the log package's time, if any
			if f := strings.Fields(line[i:]); len(f) == 7 {
				got[f[0]] = strings.Join(f[1:], " ")
				continue
			}
		}
		t.Errorf("line %q isn't a type's counts", line)
	}
	for kind, want := range map[ConnectElement]string{
		Flows:        "1 written 0 failed 0 skipped",
		Users:        "0 written 1 failed 0 skipped",
		Queues:       "0 written 0 failed 1 skipped",
		FlowVersions: "0 written 1 failed 0 skipped",
	} {
		if got[string(kind)] != want {
			t.Errorf("summary has %s %q, want %q", kind, got[string(kind)], want)
		}
	}
}

// TestPlainReporter checks a backup with no Reporter logs plain lines: each type, skipped item and warning and the
// summary, with no control characters, and not each item written
func TestPlainReporter(t *testing.T) {
	logged := captureLog(t)
	backupReporting(t, nil)
	out := logged.String()
	for _, want := range []string{"Backing up instance ", "Backing up Flows\n", "Skipped queue ", "Denied flow "} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Wrote ") {
		t.Errorf("written items are listed:\n%s", out)
	}
	if strings.ContainsFunc(out, func(r rune) bool { return r < ' ' && r != '\n' }) {
		t.Errorf("control characters in %q", out)
	}
	wantSummary(t, out)
}

// TestQuietReporter checks --quiet leaves only the warning
func TestQuietReporter(t *testing.T) {
	logged := captureLog(t)
	backupReporting(t, QuietReporter())
	if out := logged.String(); strings.Count(out, "\n") != 1 || !strings.Contains(out, "Denied flow ") {
		t.Errorf("logged %q, want the one warning", out)
	}
}

// screen is what a terminal shows after out: a carriage return goes back to the start of the line, which what follows
// overwrites
func screen(out string) []string {
	var lines []string
	for _, l := range strings.Split(out, "\n") {
		var shown []rune
		for _, part := range strings.Split(l, "\r") {
			p := []rune(part)
			if len(p) < len(shown) {
				p = append(p, shown[len(p):]...)
			}
			shown = p
		}
		lines = append(lines, strings.TrimRight(string(shown), " "))
	}
	return lines
}

// TestTerminalReporter checks the progress line is rewritten in place and gone at the end, leaving the skipped item, the
// warning and the summary
func TestTerminalReporter(t *testing.T) {
	logged := captureLog(t)
	var term bytes.Buffer
	backupReporting(t, TerminalReporter(&term))
	if logged.Len() > 0 {
		t.Errorf("logged %q beside the terminal", logged)
	}
	for _, want := range []string{"\rBacking up Flows: 0 written", "\rBacking up Flows: 1 written",
		"\rBacking up Users: 0 written, 1 failed", "\rBacking up Queue: 0 written, 1 skipped"} {
		if !strings.Contains(term.String(), want) {
			t.Errorf("no %q in %q", want, term.String())
		}
	}
	lines := screen(term.String())
	has := func(prefix string) bool {
		return slices.ContainsFunc(lines, func(l string) bool { return strings.HasPrefix(l, prefix) })
	}
	for _, want := range []string{"Backing up instance ", "Skipped queue ", "Denied flow "} {
		if !has(want) {
			t.Errorf("no line %q on the screen:\n%s", want, strings.Join(lines, "\n"))
		}
	}
	if has("Backing up Flows") || lines[len(lines)-1] != "" {
		t.Errorf("a progress line is left on the screen:\n%s", strings.Join(lines, "\n"))
	}
	wantSummary(t, strings.Join(lines, "\n"))
}

// TestSlogReporter checks each item's record, its level, type and outcome, and that the summary is one record whose
// totals add up
func TestSlogReporter(t *testing.T) {
	logged := captureLog(t)
	var out bytes.Buffer
	backupReporting(t, debugJSON(&out))
	if logged.Len() > 0 {
		t.Errorf("logged %q beside slog", logged)
	}
	records := jsonLines(t, out.String())
	for _, want := range []struct {
		level, msg    string // the message's start
		kind, outcome any
	}{
		{"INFO", "Backing up Flows", string(Flows), nil},
		{"DEBUG", "Wrote flow ", string(Flows), "written"},
		{"INFO", "Skipped queue ", string(Queues), "skipped"},
		{"ERROR", "Failed: describe user " + testUserID, string(Users), "failed"},
		{"WARN", "Denied flow ", nil, nil},
	} {
		if !slices.ContainsFunc(records, func(r map[string]any) bool {
			return r["level"] == want.level && strings.HasPrefix(r["msg"].(string), want.msg) &&
				r["type"] == want.kind && r["outcome"] == want.outcome
		}) {
			t.Errorf("no record %+v in:\n%s", want, out.String())
		}
	}

	counted := map[string]float64{}
	var summaries []map[string]any
	for _, r := range records {
		if o, ok := r["outcome"].(string); ok {
			counted[o]++
		}
		if r["msg"] == "Summary" {
			summaries = append(summaries, r)
		}
	}
	if len(summaries) != 1 {
		t.Fatalf("%d summary records, want 1", len(summaries))
	}
	for _, o := range []string{"written", "failed", "skipped"} {
		if summaries[0][o] != counted[o] {
			t.Errorf("the summary has %v %s, but %v items were", summaries[0][o], o, counted[o])
		}
	}
	users := summaries[0]["types"].(map[string]any)[string(Users)].(map[string]any)
	if users["written"] != 0.0 || users["failed"] != 1.0 || users["skipped"] != 0.0 {
		t.Errorf("the summary's users are %v, want 1 failed", users)
	}
}

// ownPathErrWriter fails every write with the path of the file it was for, as FileWriter would
type ownPathErrWriter struct{ failingWriter }

func (ownPathErrWriter) write(result interface{}) error {
	name, err := buildPrefix("/", result)
	if err != nil {
		return err
	}
	return &fs.PathError{Op: "open", Path: name, Err: fs.ErrPermission}
}

// TestSlogReporterNothingAttempted checks a backup that fails before its first item still logs a summary, of zeros
func TestSlogReporterNothingAttempted(t *testing.T) {
	var out bytes.Buffer
	cb := ConnectBackup{Svc: failing("ListInstances", errBoom), TheWriter: failingWriter{}, Reporter: debugJSON(&out)}
	if err := cb.Backup(context.Background()); !errors.Is(err, errBoom) {
		t.Fatalf("Backup() = %v, want it to wrap %v", err, errBoom)
	}
	records := jsonLines(t, out.String())
	if r := records[0]; len(records) != 1 || r["msg"] != "Summary" || r["written"] != 0.0 || r["failed"] != 0.0 || r["skipped"] != 0.0 {
		t.Errorf("logged %s, want one summary of zeros", out.String())
	}
}

// TestReportersNameNoOne checks no username, phone number, email address or prompt URL is reported, at any level: of
// everything backed up, then of every user, number and address failing to be
func TestReportersNameNoOne(t *testing.T) {
	for _, w := range []Writer{&FileWriter{BasePath: t.TempDir()}, ownPathErrWriter{}} {
		logged := captureLog(t)
		var out, term bytes.Buffer
		for _, r := range []Reporter{debugJSON(&out), TerminalReporter(&term), nil} {
			cb := ConnectBackup{Svc: &fakeConnect{}, TheWriter: w, RawFlow: true,
				ConnectInstance: types.Instance{Id: aws.String(testInstanceID)}, Reporter: r}
			_ = cb.Backup(context.Background()) // the second writer's fails
		}
		all := out.String() + term.String() + logged.String()
		for _, id := range []string{testUserID, testPhoneID, testEmailID} {
			if !strings.Contains(all, id) {
				t.Errorf("%T: %s isn't reported by its ID", w, id)
			}
		}
		for _, private := range []string{"example.user", testPhoneNumber, "@example.com", testSignature} {
			if strings.Contains(all, private) {
				t.Errorf("%T: %q is reported", w, private)
			}
		}
	}
}

// TestTerminalReporterTurns checks the line follows types that take turns, and a second backup counts from nothing
func TestTerminalReporterTurns(t *testing.T) {
	var out bytes.Buffer
	cb := ConnectBackup{Reporter: TerminalReporter(&out), tally: newTally()}
	cb.start(RoutingProfiles, "Routing Profiles")
	for range 2 {
		cb.start(RoutingProfileQueues, "Routing Profile Queues")
		_ = cb.item(RoutingProfiles, nil, "a profile")
	}
	if !strings.Contains(out.String(), "Backing up Routing Profiles: 2 written") {
		t.Errorf("no count of the profiles in %q", out.String())
	}
	cb.finish()
	out.Reset()
	cb.start(RoutingProfiles, "Routing Profiles")
	if !strings.Contains(out.String(), "Backing up Routing Profiles: 0 written") {
		t.Errorf("the second backup starts at %q, want 0 written", out.String())
	}
}

// TestReportersConcurrent reports from many goroutines at once (for -race), and checks no item is lost
func TestReportersConcurrent(t *testing.T) {
	captureLog(t)
	var term, out bytes.Buffer
	for name, r := range map[string]Reporter{"plain": nil, "quiet": QuietReporter(), "terminal": TerminalReporter(&term),
		"slog": debugJSON(&out)} {
		cb := ConnectBackup{Reporter: r, tally: newTally()}
		var wg sync.WaitGroup
		for range 20 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				cb.start(Flows, "Flows")
				_ = cb.wrote(Flows, nil, "flow %q", "example-flow")
				_ = cb.done(Queues, errBoom)
				cb.skipf(Users, "user %s", testUserID)
				cb.warnf("a warning")
			}()
		}
		wg.Wait()
		cb.finish()
		if cb.tally.written[Flows] != 20 || cb.tally.failed[Queues] != 20 || cb.tally.skipped[Users] != 20 {
			t.Errorf("%s: %d written, %d failed, %d skipped, want 20 of each", name, cb.tally.written[Flows],
				cb.tally.failed[Queues], cb.tally.skipped[Users])
		}
	}
	if got := len(jsonLines(t, out.String())); got != 5*20+1 {
		t.Errorf("%d slog records, want %d", got, 5*20+1)
	}
}

// TestRestoreReporter checks a restore's progress goes to its Reporter, and its warnings and what it kept to the log
// whatever that is
func TestRestoreReporter(t *testing.T) {
	var out bytes.Buffer
	for _, tt := range []struct {
		name         string
		r            Reporter
		inLog, inOut bool // where the progress is
	}{
		{"plain", nil, true, false},
		{"quiet", QuietReporter(), false, false},
		{"slog", debugJSON(&out), false, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			out.Reset()
			logged := captureLog(t)
			cr := ConnectRestore{
				ConnectInstanceId: aws.String(testInstanceID),
				Source:            writeCommon(t, string(Lambdas)+jsonExtn, `["`+testFunctionA+`"]`, testInstanceID),
				Element:           Lambdas,
				ConnectSvc: &fakeConnect{commonFake: &fakeCommon{lambdas: []string{testFunctionB}},
					errs: map[string]error{"AssociateLambdaFunction": errBoom}},
				Reporter: tt.r,
			}
			if err := cr.Restore(context.Background()); !errors.Is(err, errBoom) {
				t.Fatalf("Restore() = %v, want it to wrap %v", err, errBoom)
			}
			for _, want := range []string{"Warning: could not associate Lambda function ", "Kept Lambda function "} {
				if !strings.Contains(logged.String(), want) {
					t.Errorf("no %q in the log %q", want, logged)
				}
			}
			const progress = "Associating Lambda function "
			if got := strings.Contains(logged.String(), progress); got != tt.inLog {
				t.Errorf("progress in the log: %v, want %v", got, tt.inLog)
			}
			if got := strings.Contains(out.String(), progress); got != tt.inOut {
				t.Errorf("progress in slog: %v, want %v", got, tt.inOut)
			}
		})
	}
}

// twoInstances lists the fake instance twice
type twoInstances struct{ *fakeConnect }

func (f twoInstances) ListInstances(ctx context.Context, in *connect.ListInstancesInput, _ ...func(*connect.Options)) (*connect.ListInstancesOutput, error) {
	o, err := f.fakeConnect.ListInstances(ctx, in)
	if err == nil {
		o.InstanceSummaryList = append(o.InstanceSummaryList, o.InstanceSummaryList...)
	}
	return o, err
}

// TestTerminalReporterInstances checks the progress line counts each instance's items from nothing, and the summary both's
func TestTerminalReporterInstances(t *testing.T) {
	var term bytes.Buffer
	cb := ConnectBackup{Svc: twoInstances{&fakeConnect{}}, TheWriter: &FileWriter{BasePath: t.TempDir()},
		Reporter: TerminalReporter(&term)}
	if err := cb.Backup(context.Background()); err != nil {
		t.Fatal(err)
	}
	progress, summary, _ := strings.Cut(term.String(), "Summary: ")
	if n := strings.Count(progress, "Backing up instance "); n < 2 {
		t.Fatalf("%d instances backed up, want 2 or more", n)
	}
	if !strings.Contains(progress, "Flows: 1 written") || strings.Contains(progress, "Flows: 2 written") {
		t.Errorf("the second instance's flows aren't counted from nothing:\n%q", progress)
	}
	if !slices.ContainsFunc(strings.Split(summary, "\n"), func(line string) bool {
		return strings.HasPrefix(strings.Join(strings.Fields(line), " "), string(Flows)+" 2 written ")
	}) {
		t.Errorf("the summary doesn't have both instances' flows:\n%s", summary)
	}
}

// TestTerminalReporterWidth checks a progress line too long for a terminal is cut in its title, with every count kept
func TestTerminalReporterWidth(t *testing.T) {
	var term bytes.Buffer
	cb := ConnectBackup{Reporter: TerminalReporter(&term), tally: newTally()}
	cb.start(Flows, strings.Repeat("A long title ", 10))
	_ = cb.item(Flows, nil, "a flow")
	_ = cb.item(Flows, errBoom, "")
	const want = "...: 1 written, 1 failed"
	lines := strings.Split(term.String(), "\r")
	for _, line := range lines {
		if n := len([]rune(line)); n > progressWidth {
			t.Errorf("%d columns, want %d at most: %q", n, progressWidth, line)
		}
	}
	if last := lines[len(lines)-1]; !strings.HasPrefix(last, "Backing up A long title ") || !strings.HasSuffix(last, want) {
		t.Errorf("the line is %q, want its title cut and %q after", last, want)
	}
}
