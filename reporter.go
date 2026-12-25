package connect_backup

// How a backup or restore says what it's doing (https://github.com/sethkor/connect-backup/issues/64). Everything a
// reporter is given may be printed: users, phone numbers and email addresses are named by ID, never by username, number
// or address, and no prompt URL is passed on.

import (
	"context"
	"fmt"
	"io"
	"log"
	"log/slog"
	"strings"
	"sync"
	"unicode/utf8"
)

// Reporter takes the progress of a backup (ConnectBackup.Reporter) or restore (ConnectRestore.Reporter). Unset, it's
// plain lines through the log package. The others are QuietReporter, TerminalReporter and SlogReporter: like Writer,
// it's implemented only here. All are safe for concurrent use.
type Reporter interface {
	// instance says the backup of an instance starts, as a line of text
	instance(text string)
	// start says the backup of a resource type starts; title is its name for people
	start(kind ConnectElement, title string)
	// item says how one item went, and what that was, as a line of text
	item(kind ConnectElement, outcome outcome, text string)
	// message is anything else: slog.LevelInfo for progress, slog.LevelWarn for what the user should look at
	message(level slog.Level, text string)
	// summary ends a backup, with what it wrote, failed to write and skipped
	summary(t *tally)
}

// outcome is how one item of a backup went
type outcome string

const (
	written outcome = "written"
	failed  outcome = "failed"
	skipped outcome = "skipped"
)

// reporterOr is r, or the plain reporter when r isn't set
func reporterOr(r Reporter) Reporter {
	if r == nil {
		return plainReporter{}
	}
	return r
}

// progressf reports a restore's progress, and nothing else: warnings, what's skipped and a dry run's output are printed
// whatever the reporter
func (cr *ConnectRestore) progressf(format string, args ...interface{}) {
	reporterOr(cr.Reporter).message(slog.LevelInfo, fmt.Sprintf(format, args...))
}

// summaryLines is the summary as text, nothing when the backup had no items
func summaryLines(t *tally) []string {
	var lines []string
	t.each(func(kind ConnectElement, written, failed, skipped int) {
		if lines == nil {
			lines = append(lines, "Summary: written, failed and skipped per resource type")
		}
		lines = append(lines, fmt.Sprintf("  %-30s %5d written %5d failed %5d skipped", kind, written, failed, skipped))
	})
	return lines
}

// plainReporter prints a line for each type, skipped item and message, and the summary, through the log package. A
// failure isn't printed when it happens: the backup returns them all, for its caller to print.
type plainReporter struct{}

func (plainReporter) instance(text string) { log.Print(text) }

func (plainReporter) start(_ ConnectElement, title string) { log.Print("Backing up " + title) }

func (plainReporter) item(_ ConnectElement, o outcome, text string) {
	if o == skipped {
		log.Print(text)
	}
}

func (plainReporter) message(_ slog.Level, text string) { log.Print(text) }

func (plainReporter) summary(t *tally) {
	for _, line := range summaryLines(t) {
		log.Print(line)
	}
}

type quietReporter struct{}

// QuietReporter prints warnings only, through the log package. A backup's failures are in the error it returns. Items
// skipped in an expected state (a flow never published, say) aren't warnings.
func QuietReporter() Reporter { return quietReporter{} }

func (quietReporter) instance(string)                      {}
func (quietReporter) start(ConnectElement, string)         {}
func (quietReporter) item(ConnectElement, outcome, string) {}
func (quietReporter) summary(*tally)                       {}

func (quietReporter) message(level slog.Level, text string) {
	if level >= slog.LevelWarn {
		log.Print(text)
	}
}

type slogReporter struct{ l *slog.Logger }

// SlogReporter logs through l: each written item at debug level, each skipped one, type and message at info, warnings at
// warn and each failure at error as it happens. The summary is one info record, with the totals (zeros when nothing was
// attempted) and, under "types", each type's counts.
func SlogReporter(l *slog.Logger) Reporter { return slogReporter{l} }

func (r slogReporter) instance(text string) { r.l.Info(text) }

func (r slogReporter) start(kind ConnectElement, title string) {
	r.l.Info("Backing up "+title, "type", string(kind))
}

func (r slogReporter) item(kind ConnectElement, o outcome, text string) {
	level := slog.LevelInfo
	switch o {
	case written:
		level = slog.LevelDebug
	case failed:
		level = slog.LevelError
	}
	r.l.Log(context.Background(), level, text, "type", string(kind), "outcome", string(o))
}

func (r slogReporter) message(level slog.Level, text string) {
	r.l.Log(context.Background(), level, text)
}

func (r slogReporter) summary(t *tally) {
	var types []any
	var w, f, s int
	t.each(func(kind ConnectElement, written, failed, skipped int) {
		w, f, s = w+written, f+failed, s+skipped
		types = append(types, slog.Group(string(kind), "written", written, "failed", failed, "skipped", skipped))
	})
	r.l.Info("Summary", "written", w, "failed", f, "skipped", s, slog.Group("types", types...))
}

// progressWidth is the most columns the progress line takes. A line wider than the terminal wraps, and rewriting it would
// leave parts of it on the screen. The standard library can't give a terminal's width, so this fits the usual narrowest,
// 80 columns, less the last one, where some terminals wrap already.
const progressWidth = 79

// terminalReporter keeps one line, rewritten in place, with the instance's counts of the type being backed up. It's
// rewritten with a carriage return and spaces alone, which every terminal takes, Windows' older ones included.
type terminalReporter struct {
	mu     sync.Mutex
	w      io.Writer
	counts *tally
	kind   ConnectElement
	title  string // "" when no type is being backed up
	titles map[ConnectElement]string
	width  int // of the line on the screen, 0 when there's none
}

// TerminalReporter shows a backup's progress on w, a terminal, in a line it rewrites, then the summary. Skipped items and
// messages get lines of their own; failures are counted, and are in the error the backup returns.
func TerminalReporter(w io.Writer) Reporter {
	return &terminalReporter{w: w, counts: newTally(), titles: map[ConnectElement]string{}}
}

// show rewrites the progress line; the caller holds mu
func (r *terminalReporter) show() {
	if r.title == "" {
		return
	}
	written, failed, skipped := r.counts.of(r.kind)
	counts := fmt.Sprintf(": %d written", written)
	if failed > 0 {
		counts += fmt.Sprintf(", %d failed", failed)
	}
	if skipped > 0 {
		counts += fmt.Sprintf(", %d skipped", skipped)
	}
	// Too long, the title is cut, never the counts
	title := []rune("Backing up " + r.title)
	if room := progressWidth - len(counts); len(title) > room {
		title = append(title[:max(0, room-3)], []rune("...")...)
	}
	line := string(title) + counts
	width := utf8.RuneCountInString(line)
	_, _ = fmt.Fprint(r.w, "\r"+line+strings.Repeat(" ", max(0, r.width-width)))
	r.width = width
}

// print puts lines where the progress line is; the caller holds mu
func (r *terminalReporter) print(lines ...string) {
	if r.width > 0 {
		_, _ = fmt.Fprint(r.w, "\r"+strings.Repeat(" ", r.width)+"\r")
		r.width = 0
	}
	for _, line := range lines {
		_, _ = fmt.Fprintln(r.w, line)
	}
}

// reset forgets the counts and the types: what's backed up next counts from nothing. The caller holds mu.
func (r *terminalReporter) reset() {
	r.title, r.counts, r.titles = "", newTally(), map[ConnectElement]string{}
}

func (r *terminalReporter) instance(text string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reset()
	r.print(text)
}

func (r *terminalReporter) start(kind ConnectElement, title string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.kind, r.title, r.titles[kind] = kind, title, title
	r.show()
}

func (r *terminalReporter) item(kind ConnectElement, o outcome, text string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.counts.count(kind, o)
	// Types can take turns, as routing profiles do with their queues: the line is about the item's
	if title := r.titles[kind]; title != "" {
		r.kind, r.title = kind, title
	}
	if o == skipped {
		r.print(text)
	}
	r.show()
}

func (r *terminalReporter) message(_ slog.Level, text string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.print(text)
	r.show()
}

func (r *terminalReporter) summary(t *tally) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reset()
	r.print(summaryLines(t)...)
}
