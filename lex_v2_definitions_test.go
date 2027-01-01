package connect_backup

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
	lextypes "github.com/aws/aws-sdk-go-v2/service/lexmodelsv2/types"
)

// backupDefinitions backs up the definitions of the bots with these alias ARNs to a folder, and gives its files by name,
// the counts and the error
func backupDefinitions(t *testing.T, ctx context.Context, lex LexAPI, out string, aliasArns ...string) (map[string]string, *tally, error) {
	t.Helper()
	old := lexExportPoll
	lexExportPoll = time.Millisecond
	t.Cleanup(func() { lexExportPoll = old })
	bots := []types.LexV2Bot{}
	for _, a := range aliasArns {
		bots = append(bots, types.LexV2Bot{AliasArn: aws.String(a)})
	}
	fw := &FileWriter{BasePath: out}
	if err := fw.init(testInstanceID); err != nil {
		t.Fatal(err)
	}
	cb := ConnectBackup{Svc: &fakeConnect{commonFake: &fakeCommon{lexV2Bots: bots}}, Lex: lex, LexDefinitions: true,
		TheWriter: fw, ConnectInstance: types.Instance{Id: aws.String(testInstanceID)}, tally: newTally()}
	err := cb.backupLexV2Definitions(ctx)
	folder := filepath.Join(out, testInstanceID, string(LexV2Definitions))
	files := map[string]string{}
	for _, name := range listFiles(t, folder) {
		data, readErr := os.ReadFile(filepath.Join(folder, name))
		if readErr != nil {
			t.Fatal(readErr)
		}
		files[name] = string(data)
	}
	return files, cb.tally, err
}

const definitionStem = "ExampleV2Bot-BOTA-us-east-1"

func countCalls(calls []string, prefix string) (n int) {
	for _, c := range calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

// TestBackupLexDefinitions checks a bot with two aliases at one version gets one settings file, with both, and one export,
// waited for, downloaded and deleted from Lex, all in the bot's Region
func TestBackupLexDefinitions(t *testing.T) {
	lex := &fakeLex{exportStates: []lextypes.ExportStatus{lextypes.ExportStatusInProgress, lextypes.ExportStatusCompleted}}
	files, counts, err := backupDefinitions(t, context.Background(), lex, t.TempDir(), lexV2ArnPrefix+"BOTA/ONE", lexV2ArnPrefix+"BOTA/TWO")
	if err != nil {
		t.Fatal(err)
	}
	alias := func(id string) string {
		return `{"AliasArn":"` + lexV2ArnPrefix + `BOTA/` + id + `","BotAliasId":"` + id + `","BotAliasLocaleSettings":{"en_US":{` +
			`"CodeHookSpecification":{"LambdaCodeHook":{"CodeHookInterfaceVersion":"1.0","LambdaARN":"` + testFunctionA +
			`"}},"Enabled":true}},"BotAliasName":"live","BotVersion":"3"}`
	}
	want := map[string]string{
		definitionStem + ".json": `{"Aliases":[` + alias("ONE") + `,` + alias("TWO") + `],"BotId":"BOTA","BotName":"ExampleV2Bot",` +
			`"DataPrivacy":{"ChildDirected":false},"IdleSessionTTLInSeconds":300,"Region":"us-east-1","RoleArn":"` + testLexRoleArn + `"}`,
		definitionStem + "-3.zip": testAudioContent,
	}
	if len(files) != len(want) {
		t.Errorf("%d files, want %d", len(files), len(want))
	}
	for name, w := range want {
		if files[name] != w {
			t.Errorf("%s:\ngot:  %s\nwant: %s", name, files[name], w)
		}
	}
	if counts.written[LexV2Definitions] != 2 {
		t.Errorf("%d written, want 2", counts.written[LexV2Definitions])
	}
	for call, n := range map[string]int{"CreateExport BOTA/3": 1, "DescribeExport ": 2, "DeleteExport EXPORT": 1} {
		if got := countCalls(lex.calls, call); got != n {
			t.Errorf("%d %q calls, want %d, in %q", got, call, n, lex.calls)
		}
	}
	if slices.ContainsFunc(lex.regions, func(r string) bool { return r != "us-east-1" }) {
		t.Errorf("calls sent to %q, want us-east-1 alone", lex.regions)
	}
}

// TestBackupLexDefinitionsLast checks the definitions are backed up once every instance is otherwise, its manifest included
func TestBackupLexDefinitionsLast(t *testing.T) {
	out := t.TempDir()
	var term bytes.Buffer
	instances := func() int { return strings.Count(term.String(), "Backing up instance ") }
	var before []int // the instances begun by each export
	lex := &fakeLex{onDescribeExport: func() {
		before = append(before, instances())
		if _, err := os.Stat(filepath.Join(out, testInstanceID, common, "manifest.json")); err != nil {
			t.Errorf("no manifest yet as a bot is exported: %v", err)
		}
	}}
	cb := ConnectBackup{Svc: twoInstances{&fakeConnect{}}, Lex: lex, LexDefinitions: true, Reporter: TerminalReporter(&term),
		TheWriter: &FileWriter{BasePath: out}}
	if err := cb.Backup(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := instances(); n < 2 || len(before) != n || before[0] != n {
		t.Errorf("%d instances, those begun by each export %v, want every one begun by the first", n, before)
	}

	// Stopped before its definitions, it's an error
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cb.tally = newTally()
	if err := cb.backupAllLexV2Definitions(ctx, []*string{aws.String(testInstanceID)}); !errors.Is(err, context.Canceled) {
		t.Errorf("a stopped backup: %v, want %v", err, context.Canceled)
	}
}

// TestBackupLexDefinitionsWithoutClient checks asking for the definitions with no Lex client is a failure, not silence
func TestBackupLexDefinitionsWithoutClient(t *testing.T) {
	if _, _, err := backupDefinitions(t, context.Background(), nil, t.TempDir(), testLexV2AliasArn); err == nil {
		t.Error("no error")
	}
}

// TestBackupLexDefinitionExportFails checks an export that can't be made, waited for or downloaded is counted as failed with
// the bot's settings still written, that one Lex made is deleted, and that the last backup's zip stays
func TestBackupLexDefinitionExportFails(t *testing.T) {
	for name, tt := range map[string]struct {
		lex     *fakeLex
		status  int // the download's
		want    string
		deleted int
	}{
		"not made":       {lex: &fakeLex{errs: map[string]error{"CreateExport": errLexDenied}}, want: "AccessDeniedException"},
		"can't be read":  {lex: &fakeLex{errs: map[string]error{"DescribeExport": errBoom}}, want: errBoom.Error(), deleted: 1},
		"failed":         {lex: &fakeLex{exportStates: []lextypes.ExportStatus{lextypes.ExportStatusFailed}}, want: "example reason", deleted: 1},
		"not downloaded": {lex: &fakeLex{}, status: http.StatusForbidden, want: "HTTP status 403", deleted: 1},
	} {
		t.Run(name, func(t *testing.T) {
			out := t.TempDir()
			if _, _, err := backupDefinitions(t, context.Background(), &fakeLex{}, out, lexV2ArnPrefix+"BOTA/ONE"); err != nil {
				t.Fatal(err)
			}
			if tt.status != 0 {
				promptAudioHTTP.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
					return &http.Response{StatusCode: tt.status, Body: http.NoBody, Request: r}, nil
				})
				t.Cleanup(func() { promptAudioHTTP.Transport = roundTripFunc(fakeAudioServer) })
			}
			files, counts, err := backupDefinitions(t, context.Background(), tt.lex, out, lexV2ArnPrefix+"BOTA/ONE")
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error %v, want %q in it", err, tt.want)
			} else if strings.Contains(err.Error(), testSignature) {
				t.Errorf("the error holds the download link's signature: %v", err)
			}
			if counts.written[LexV2Definitions] != 1 || counts.failed[LexV2Definitions] != 1 {
				t.Errorf("%d written, %d failed, want 1 and 1", counts.written[LexV2Definitions], counts.failed[LexV2Definitions])
			}
			if got := files[definitionStem+"-3.zip"]; got != testAudioContent {
				t.Errorf("the last backup's zip is now %q", got)
			}
			if n := countCalls(tt.lex.calls, "DeleteExport"); n != tt.deleted {
				t.Errorf("%d exports deleted, want %d", n, tt.deleted)
			}
		})
	}
}

// TestBackupLexDefinitionStopped checks an export is deleted from Lex when the backup is stopped while it's being made, or
// waited for, and that the bot's other version isn't exported then
func TestBackupLexDefinitionStopped(t *testing.T) {
	for name, hook := range map[string]func(*fakeLex, func()){
		"being made": func(f *fakeLex, stop func()) { f.onCreateExport = stop },
		"waited for": func(f *fakeLex, stop func()) { f.onDescribeExport = stop },
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			lex := &fakeLex{exportStates: []lextypes.ExportStatus{lextypes.ExportStatusInProgress},
				versions: map[string]string{"TWO": "4"}}
			hook(lex, cancel)
			_, _, err := backupDefinitions(t, ctx, lex, t.TempDir(), lexV2ArnPrefix+"BOTA/ONE", lexV2ArnPrefix+"BOTA/TWO")
			if !errors.Is(err, context.Canceled) {
				t.Errorf("error %v, want %v", err, context.Canceled)
			}
			if n := countCalls(lex.calls, "CreateExport"); n != 1 {
				t.Errorf("%d exports made, want 1", n)
			}
			if n := countCalls(lex.calls, "DeleteExport"); n != 1 || lex.deletedCtxErr != nil {
				t.Errorf("%d exports deleted, its context's error %v, want 1 and none", n, lex.deletedCtxErr)
			}
		})
	}
}

// TestBackupLexDefinitionTimeout checks an export that never finishes is given up on, and deleted
func TestBackupLexDefinitionTimeout(t *testing.T) {
	old := lexExportTimeout
	lexExportTimeout = 50 * time.Millisecond
	t.Cleanup(func() { lexExportTimeout = old })
	lex := &fakeLex{exportStates: []lextypes.ExportStatus{lextypes.ExportStatusInProgress}}
	_, counts, err := backupDefinitions(t, context.Background(), lex, t.TempDir(), lexV2ArnPrefix+"BOTA/ONE")
	if !errors.Is(err, context.DeadlineExceeded) || counts.failed[LexV2Definitions] != 1 {
		t.Errorf("error %v, %d failed, want %v and 1", err, counts.failed[LexV2Definitions], context.DeadlineExceeded)
	}
	if n := countCalls(lex.calls, "DeleteExport"); n != 1 {
		t.Errorf("%d exports deleted, want 1", n)
	}
}

// TestBackupLexDefinitionDeadline checks an export is given up on, and deleted, while there's still time to before the
// backup's deadline (a Lambda's), and that none is begun with less than that left
func TestBackupLexDefinitionDeadline(t *testing.T) {
	for name, tt := range map[string]struct {
		left time.Duration
		made int
	}{
		"reached while waiting": {lexCleanUpTime + 2*time.Second, 1},
		"too close to begin":    {lexCleanUpTime / 2, 0},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), tt.left)
			defer cancel()
			lex := &fakeLex{exportStates: []lextypes.ExportStatus{lextypes.ExportStatusInProgress}}
			_, counts, err := backupDefinitions(t, ctx, lex, t.TempDir(), lexV2ArnPrefix+"BOTA/ONE")
			if !errors.Is(err, context.DeadlineExceeded) || counts.failed[LexV2Definitions] != 1 || ctx.Err() != nil {
				t.Errorf("error %v, %d failed, the backup's own context %v, want %v, 1 and no error", err,
					counts.failed[LexV2Definitions], ctx.Err(), context.DeadlineExceeded)
			}
			if made, deleted := countCalls(lex.calls, "CreateExport"), countCalls(lex.calls, "DeleteExport"); made != tt.made || deleted != tt.made {
				t.Errorf("%d exports made, %d deleted, want %d of each", made, deleted, tt.made)
			}
		})
	}
}

// TestBackupLexDefinitionIncomplete checks an export left in Lex isn't a failure, a deleted bot is skipped with the others
// still backed up, and a bot whose alias can't be read fails and keeps its file
func TestBackupLexDefinitionIncomplete(t *testing.T) {
	a, b := lexV2ArnPrefix+"BOTA/ONE", lexV2ArnPrefix+"BOTB/ONE"
	files, _, err := backupDefinitions(t, context.Background(), &fakeLex{errs: map[string]error{"DeleteExport": errBoom}}, t.TempDir(), a)
	if err != nil || len(files) != 2 {
		t.Errorf("an export that can't be deleted: %v, %d files, want no error and 2", err, len(files))
	}

	gone := &lextypes.ResourceNotFoundException{}
	files, counts, err := backupDefinitions(t, context.Background(), &fakeLex{errs: map[string]error{"DescribeBot BOTA": gone}}, t.TempDir(), a, b)
	if err != nil || counts.skipped[LexV2Definitions] != 1 || len(files) != 2 {
		t.Errorf("a deleted bot: %v, %d skipped, %d files, want no error, 1 and 2", err, counts.skipped[LexV2Definitions], len(files))
	}

	out := t.TempDir()
	before, _, err := backupDefinitions(t, context.Background(), &fakeLex{}, out, a)
	if err != nil {
		t.Fatal(err)
	}
	two := lexV2ArnPrefix + "BOTA/TWO"
	lex := &fakeLex{errs: map[string]error{"DescribeBotAlias BOTA/TWO": errLexDenied}}
	after, counts, err := backupDefinitions(t, context.Background(), lex, out, a, two)
	if !errors.Is(err, errLexDenied) || !errors.Is(err, errKept) {
		t.Errorf("an alias that can't be read: %v, want %v and %v", err, errLexDenied, errKept)
	}
	if after[definitionStem+".json"] != before[definitionStem+".json"] {
		t.Errorf("the last backup's file was replaced: %s", after[definitionStem+".json"])
	}
	if counts.failed[LexV2Definitions] != 1 || countCalls(lex.calls, "CreateExport BOTA/3") != 1 {
		t.Errorf("%d failed, calls %q, want 1 and the other alias's version exported", counts.failed[LexV2Definitions], lex.calls)
	}

	lex = &fakeLex{errs: map[string]error{"DescribeBotAlias BOTA/TWO": gone}}
	after, counts, err = backupDefinitions(t, context.Background(), lex, out, a, two)
	if err != nil || counts.skipped[LexV2Definitions] != 1 || after[definitionStem+".json"] != before[definitionStem+".json"] {
		t.Errorf("a deleted alias: %v, %d skipped, file %s, want no error, 1 and the last backup's", err,
			counts.skipped[LexV2Definitions], after[definitionStem+".json"])
	}
}

// TestBackupLexDefinitionsToStdout checks a writer that can't keep a zip gets the settings, and nothing is exported
func TestBackupLexDefinitionsToStdout(t *testing.T) {
	lex := &fakeLex{}
	var out strings.Builder
	cb := ConnectBackup{Svc: &fakeConnect{}, Lex: lex, LexDefinitions: true, TheWriter: &NDJSONWriter{Out: &out},
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)}}
	if err := cb.prepare(testInstanceID); err != nil {
		t.Fatal(err)
	}
	if err := cb.backupLexV2Definitions(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"`+string(LexV2Definitions)+`/`) {
		t.Errorf("no bot's settings in %s", out.String())
	}
	if n := countCalls(lex.calls, "CreateExport"); n != 0 {
		t.Errorf("%d exports made, want none", n)
	}
}

// TestBackupLexDefinitionsToS3 checks the settings and the zip go beside each other, the zip with its content type
func TestBackupLexDefinitionsToS3(t *testing.T) {
	f := newFakeS3()
	w := &S3Writer{Destination: url.URL{Scheme: "s3", Host: testBucket, Path: "/prefix"}, S3Client: f}
	cb := ConnectBackup{Svc: &fakeConnect{}, Lex: &fakeLex{}, LexDefinitions: true, TheWriter: w,
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)}}
	if err := cb.prepare(testInstanceID); err != nil {
		t.Fatal(err)
	}
	if err := cb.backupLexV2Definitions(context.Background()); err != nil {
		t.Fatal(err)
	}
	stem := testBucket + "\x00prefix/" + testInstanceID + "/" + string(LexV2Definitions) + "/ExampleV2Bot-EXAMPLEBOT-us-east-1"
	if got := string(f.objects[stem+"-3.zip"]); got != testAudioContent {
		t.Errorf("the zip holds %q, want %q", got, testAudioContent)
	}
	for _, p := range f.puts {
		if key := aws.ToString(p.Key); strings.HasSuffix(key, ".zip") && aws.ToString(p.ContentType) != "application/zip" {
			t.Errorf("%s put with content type %q, want application/zip", key, aws.ToString(p.ContentType))
		}
	}
	if len(f.objects[stem+".json"]) == 0 {
		t.Error("no settings beside the zip")
	}
}
