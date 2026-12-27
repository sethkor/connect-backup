package connect_backup

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// fakeGH stands in for gh in .github/scripts/release-gate.sh: the files in $GATE are its answers, after --jq. runs holds
// the Integration (AWS) runs, alerts CodeQL's open ones, and a file named for a commit how the released commit compares with it; zizmor and CodeQL
// have passed. With no file for a commit, it fails.
const fakeGH = `#!/bin/sh
case "$2" in
*/integration-aws.yml/*) cat "$GATE/runs" ;;
*/code-scanning/alerts*) cat "$GATE/alerts" ;;
*/compare/*) commit=${2##*/compare/}; cat "$GATE/${commit%%...*}" ;;
*) printf '%s\tcompleted\tsuccess\turl\t1\n' "$RELEASED" ;;
esac
`

// TestReleaseGate checks which Integration (AWS) runs let a release go: the newest finished one of the same code must have
// passed. A docs-only commit's run that hasn't finished is passed over; one that failed never is.
func TestReleaseGate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a bash script, which only the release's Linux runner runs")
	}
	released, docs, older := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)
	code, unknown := strings.Repeat("d", 40), strings.Repeat("e", 40)
	run := func(sha, status, conclusion, attempt string) string {
		return strings.Join([]string{sha, status, conclusion, "url", attempt}, "\t") + "\n"
	}
	passed := run(older, "completed", "success", "1")
	for _, tt := range []struct {
		name, runs string
		want       string // the refusal, "" for a release
	}{
		{"passed", run(released, "completed", "success", "1"), ""},
		{"passed before docs", passed, ""},
		{"re-run passed", run(released, "completed", "success", "2"), ""},
		{"docs running, passed before", run(released, "in_progress", "none", "1") + run(docs, "queued", "none", "1") + passed, ""},
		{"docs failed, passed before", run(docs, "completed", "failure", "1") + passed, "ended failure"},
		{"docs cancelled, passed before", run(docs, "completed", "cancelled", "1") + passed, "ended cancelled"},
		{"docs running, failed before", run(released, "queued", "none", "1") + run(docs, "completed", "failure", "1") + passed,
			"ended failure"},
		{"failed run running again, passed before", run(docs, "in_progress", "none", "2") + passed, "is still running"},
		{"running, other code passed before", run(released, "queued", "none", "1") + run(code, "completed", "success", "1"),
			"no earlier run of the same code has finished"},
		{"running", run(released, "in_progress", "none", "1"), "no earlier run of the same code has finished"},
		{"other code passed", run(code, "completed", "success", "1"), "no Integration (AWS) run on master"},
		{"none", "", "no Integration (AWS) run on master"},
		{"GitHub can't compare", run(unknown, "queued", "none", "1") + passed, "couldn't compare"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			out, err := runReleaseGate(t, t.TempDir(), map[string]string{"gh": fakeGH, "runs": tt.runs, "alerts": "",
				docs: "ahead\t1\t0\n", older: "ahead\t2\t0\n", code: "ahead\t2\t1\n"}, released)
			if tt.want == "" && err != nil {
				t.Errorf("refused (%v), want a release:\n%s", err, out)
			}
			if tt.want != "" && (err == nil || !strings.Contains(out, "::error::") || !strings.Contains(out, tt.want)) {
				t.Errorf("%v, want it refused with %q:\n%s", err, tt.want, out)
			}
		})
	}
}

// TestReleaseGateAlerts checks an open CodeQL alert on master refuses a release, though CodeQL's run passed, and so does
// not being able to list them
func TestReleaseGateAlerts(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a bash script, which only the release's Linux runner runs")
	}
	released := strings.Repeat("a", 40)
	for name, tt := range map[string]struct{ alerts, want string }{
		"open":       {"go/example-rule\turl\n", "alert go/example-rule is open"},
		"can't list": {"", "couldn't list CodeQL's open alerts"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			files := map[string]string{"gh": fakeGH, "runs": released + "\tcompleted\tsuccess\turl\t1\n"}
			if tt.alerts != "" {
				files["alerts"] = tt.alerts
			}
			out, err := runReleaseGate(t, dir, files, released)
			if err == nil || !strings.Contains(out, "::error::") || !strings.Contains(out, tt.want) {
				t.Errorf("%v, want it refused with %q:\n%s", err, tt.want, out)
			}
		})
	}
}

// runReleaseGate runs the gate for the commit released with the fake gh and its answers in files, written to dir
func runReleaseGate(t *testing.T, dir string, files map[string]string, released string) (string, error) {
	t.Helper()
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("bash", filepath.Join(".github", "scripts", "release-gate.sh"), "example/repository", released)
	cmd.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"), "GATE="+dir, "RELEASED="+released)
	out, err := cmd.CombinedOutput()
	return string(out), err
}
