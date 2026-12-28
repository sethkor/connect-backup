package main

import (
	"encoding/json"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/alecthomas/kingpin/v2"
	"github.com/sethkor/connect-backup"
)

// The skill AI tools read to use connect-backup (README, "Using connect-backup with AI tools"), and the Claude Code
// marketplace file that installs it: both from the repository's root, which is one folder up from this package.
const (
	skillFile       = "skills/connect-backup/SKILL.md"
	marketplaceFile = ".claude-plugin/marketplace.json"
)

// codeSpan is a `code span` on one line: TestSkillCodeSpans checks the skill has no other kind.
var codeSpan = regexp.MustCompile("`([^`]+)`")

func readRootFile(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("../" + name)
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(b), "\r\n", "\n")
}

// skillText is the skill's lines outside its code blocks, and the lines inside them.
func skillText(t *testing.T) (prose, fenced []string) {
	t.Helper()
	inFence := false
	for _, line := range strings.Split(readRootFile(t, skillFile), "\n") {
		switch {
		case strings.HasPrefix(strings.TrimSpace(line), "```"):
			inFence = !inFence
		case inFence:
			fenced = append(fenced, line)
		default:
			prose = append(prose, line)
		}
	}
	if inFence {
		t.Fatalf("%s ends inside a code block", skillFile)
	}
	return prose, fenced
}

// skillSpans is every code span in the skill's prose.
func skillSpans(t *testing.T) []string {
	t.Helper()
	prose, _ := skillText(t)
	var spans []string
	for _, line := range prose {
		for _, m := range codeSpan.FindAllStringSubmatch(line, -1) {
			spans = append(spans, m[1])
		}
	}
	return spans
}

// skillCommands is every connect-backup command line in the skill: the code spans and the code block lines that start
// with connect-backup.
func skillCommands(t *testing.T) []string {
	t.Helper()
	var cmds []string
	for _, span := range skillSpans(t) {
		if strings.HasPrefix(span, "connect-backup ") {
			cmds = append(cmds, span)
		}
	}
	_, fenced := skillText(t)
	for _, line := range fenced {
		if line = strings.TrimSpace(line); strings.HasPrefix(line, "connect-backup ") {
			cmds = append(cmds, line)
		}
	}
	return cmds
}

// A code span in the skill opens and closes on one line, so the tests below, which read them a line at a time, miss
// none.
func TestSkillCodeSpans(t *testing.T) {
	prose, _ := skillText(t)
	for _, line := range prose {
		if strings.Count(line, "`")%2 != 0 {
			t.Errorf("%s: a code span is split over two lines at %q", skillFile, line)
		}
	}
}

// Every command line in the skill names a command that exists and only options that command has. ParseContext goes no
// further: it doesn't check an option's value or a missing argument, so TestSkillRestoreTypes checks --type's values
// and the rest is for review.
func TestSkillCommandsParse(t *testing.T) {
	cmds := skillCommands(t)
	if len(cmds) < 10 {
		t.Fatalf("found only %d connect-backup commands in %s: %q", len(cmds), skillFile, cmds)
	}
	for _, cmd := range cmds {
		// None of them has a space inside quotes, so splitting at spaces is enough.
		args := strings.Fields(cmd)[1:]
		if _, err := newCLI().app.ParseContext(args); err != nil {
			t.Errorf("%s: %q: %v", skillFile, cmd, err)
		}
	}
}

// Every long option the skill names, in a command or on its own, is one of connect-backup's.
func TestSkillFlagsExist(t *testing.T) {
	app := newCLI().app
	_, _ = app.ParseContext(nil) // kingpin finishes setting the application up on its first parse
	have := map[string]bool{}
	add := func(flags []*kingpin.FlagModel) {
		for _, f := range flags {
			have[f.Name] = true
		}
	}
	model := app.Model()
	add(model.Flags)
	for _, c := range model.Commands {
		add(c.Flags)
	}
	named := map[string]bool{}
	for _, m := range regexp.MustCompile(`--([a-z][a-z0-9-]*)`).FindAllStringSubmatch(readRootFile(t, skillFile), -1) {
		named[m[1]] = true
	}
	if len(named) < 10 {
		t.Fatalf("found only %d options in %s", len(named), skillFile)
	}
	for f := range named {
		if !have[f] {
			t.Errorf("%s names --%s, which connect-backup doesn't have", skillFile, f)
		}
	}
}

// Every --type value in the skill's commands, and every code span that's one bare word, is a command or a type restore
// handles: the skill names types that way (`lambdas`), and a type that was renamed or dropped mustn't stay in it.
func TestSkillRestoreTypes(t *testing.T) {
	types := connect_backup.RestoreTypeNames()
	checked := 0
	for _, cmd := range skillCommands(t) {
		args := strings.Fields(cmd)
		for i, arg := range args[:len(args)-1] {
			if arg != "--type" {
				continue
			}
			checked++
			if !slices.Contains(types, args[i+1]) {
				t.Errorf("%s: %q: restore has no type %s", skillFile, cmd, args[i+1])
			}
		}
	}
	app := newCLI().app
	bare := regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	for _, span := range skillSpans(t) {
		if !bare.MatchString(span) {
			continue
		}
		checked++
		if app.GetCommand(span) == nil && !slices.Contains(types, span) {
			t.Errorf("%s names `%s`, which is neither a command nor a type restore handles", skillFile, span)
		}
	}
	if checked < 8 {
		t.Fatalf("found only %d commands and types in %s", checked, skillFile)
	}
}

// The skill's header is what the Agent Skills format asks for (https://agentskills.io/specification), and the Claude
// Code marketplace file points at the skill's folder. That folder is the whole plugin: Claude Code loads a plugin with
// SKILL.md at its root, no skills/ folder and no skills key as a single skill, and needs no plugin.json, as the entry
// is its manifest (https://code.claude.com/docs/en/plugins-reference, "Standard layout" and "Marketplace entries and
// the manifest"). So the entry must have no skills key, and the folder no skills/ of its own.
func TestSkillPackaging(t *testing.T) {
	text, opened := strings.CutPrefix(readRootFile(t, skillFile), "---\n")
	header, _, ok := strings.Cut(text, "\n---\n")
	if !opened || !ok {
		t.Fatalf("%s has no header between --- lines", skillFile)
	}
	fields := map[string]string{}
	for _, line := range strings.Split(header, "\n") {
		k, v, ok := strings.Cut(line, ": ")
		if !ok || strings.Contains(v, ": ") {
			t.Errorf("header line %q isn't a plain KEY: VALUE", line)
		}
		fields[k] = v
	}
	dir := path.Dir(skillFile)
	if fields["name"] != path.Base(dir) {
		t.Errorf("the skill's name is %q, not its folder's, %q", fields["name"], path.Base(dir))
	}
	if n := len(fields["description"]); n == 0 || n > 1024 {
		t.Errorf("the description is %d bytes, not 1 to 1024", n)
	}

	var market struct {
		Plugins []struct {
			Name, Source string
			Skills       json.RawMessage
		}
	}
	if err := json.Unmarshal([]byte(readRootFile(t, marketplaceFile)), &market); err != nil {
		t.Fatal(err)
	}
	if len(market.Plugins) != 1 || market.Plugins[0].Source != "./"+dir {
		t.Fatalf("%s's plugins are %+v, not the skill's folder alone", marketplaceFile, market.Plugins)
	}
	if market.Plugins[0].Skills != nil {
		t.Errorf("%s's entry has a skills key: without one, the folder's SKILL.md loads as its single skill", marketplaceFile)
	}
	if _, err := os.Stat("../" + dir + "/skills"); err == nil {
		t.Errorf("%s has a skills folder: with one, Claude Code doesn't load its SKILL.md as the plugin's single skill", dir)
	}
}
