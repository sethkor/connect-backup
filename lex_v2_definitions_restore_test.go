package connect_backup

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/lexmodelsv2"
	lextypes "github.com/aws/aws-sdk-go-v2/service/lexmodelsv2/types"
)

// fakeLexTarget is a Lex to restore a bot into, which keeps the rules a restore must: an import makes a bot only while
// there's none, a version is made only of built languages, and an alias only on a version there is. Everything it makes
// takes a look or two to be there. calls has each change it was asked for, and regions each call's Region.
type fakeLexTarget struct {
	LexRestoreAPI // DescribeBot, which a bot's restore doesn't call
	t             *testing.T
	// bots are the names of the bots there already
	bots []string
	// errs makes a call fail, by its name; failed has what it makes fail after it's started, by the call that started it
	errs   map[string]error
	failed map[string]bool
	// uploadFails is how many uploads fail before one works, and strays has imports after the first be another bot
	uploadFails, uploads int
	strays               bool
	imports              int

	calls, regions []string
	uploaded       []byte
	imported       *lextypes.BotImportSpecification
	draft          map[string]lextypes.BotLocaleStatus
	draftOf        string // what the draft's export says it is
	versions       []string
	aliases        []lexmodelsv2.CreateBotAliasInput
	testAlias      *lexmodelsv2.UpdateBotAliasInput
	pending        int
}

const testNewBotID = "NEWBOT"

var errLexNotFound = &lextypes.ResourceNotFoundException{Message: aws.String("not there")}

func (f *fakeLexTarget) call(name, detail string, optFns []func(*lexmodelsv2.Options)) error {
	var o lexmodelsv2.Options
	for _, fn := range optFns {
		fn(&o)
	}
	f.regions = append(f.regions, o.Region)
	if detail != "" {
		f.calls = append(f.calls, strings.TrimSpace(name+" "+detail))
		f.pending = 2
	}
	return f.errs[name]
}

// ready reports whether what was made last is there: not at the first two looks
func (f *fakeLexTarget) ready() bool {
	f.pending--
	return f.pending < 0
}

func (f *fakeLexTarget) ListBots(_ context.Context, in *lexmodelsv2.ListBotsInput, optFns ...func(*lexmodelsv2.Options)) (*lexmodelsv2.ListBotsOutput, error) {
	out := &lexmodelsv2.ListBotsOutput{}
	for _, name := range f.bots {
		if slices.Contains(in.Filters[0].Values, name) {
			out.BotSummaries = append(out.BotSummaries, lextypes.BotSummary{BotName: aws.String(name), BotId: aws.String("THEIRBOT")})
		}
	}
	return out, f.call("ListBots", "", optFns)
}

func (f *fakeLexTarget) CreateUploadUrl(_ context.Context, _ *lexmodelsv2.CreateUploadUrlInput, optFns ...func(*lexmodelsv2.Options)) (*lexmodelsv2.CreateUploadUrlOutput, error) {
	return &lexmodelsv2.CreateUploadUrlOutput{ImportId: aws.String("IMPORT"),
		UploadUrl: aws.String("https://" + testAudioHost + "/import.zip?X-Amz-Signature=" + testSignature)}, f.call("CreateUploadUrl", "", optFns)
}

func (f *fakeLexTarget) StartImport(_ context.Context, in *lexmodelsv2.StartImportInput, optFns ...func(*lexmodelsv2.Options)) (*lexmodelsv2.StartImportOutput, error) {
	a, err := readLexArchive(f.uploaded)
	if err != nil {
		f.t.Errorf("StartImport without an export uploaded: %v", err)
	}
	if first := f.draft == nil; first != (in.MergeStrategy == lextypes.MergeStrategyFailOnConflict) {
		f.t.Errorf("StartImport with %s, and a bot made already: %t", in.MergeStrategy, !first)
	}
	if len(f.draft) > 0 {
		f.t.Errorf("StartImport into a draft that still has %v", f.draft)
	}
	f.draft, f.draftOf, f.imported = map[string]lextypes.BotLocaleStatus{}, a.arns[0].Resource, in.ResourceSpecification.BotImportSpecification
	for _, locale := range a.locales {
		f.draft[locale] = lextypes.BotLocaleStatusNotBuilt
	}
	f.imports++
	return &lexmodelsv2.StartImportOutput{}, f.call("StartImport", f.draftOf, optFns)
}

func (f *fakeLexTarget) DescribeImport(_ context.Context, _ *lexmodelsv2.DescribeImportInput, optFns ...func(*lexmodelsv2.Options)) (*lexmodelsv2.DescribeImportOutput, error) {
	out := &lexmodelsv2.DescribeImportOutput{ImportStatus: lextypes.ImportStatusInProgress}
	if f.ready() {
		out.ImportStatus, out.ImportedResourceId = lextypes.ImportStatusCompleted, aws.String(testNewBotID)
		if f.strays && f.imports > 1 {
			out.ImportedResourceId = aws.String("THEIRBOT")
		}
		if f.failed["StartImport"] {
			out.ImportStatus, out.FailureReasons = lextypes.ImportStatusFailed, []string{"example reason"}
		}
	}
	return out, f.call("DescribeImport", "", optFns)
}

func (f *fakeLexTarget) BuildBotLocale(_ context.Context, in *lexmodelsv2.BuildBotLocaleInput, optFns ...func(*lexmodelsv2.Options)) (*lexmodelsv2.BuildBotLocaleOutput, error) {
	f.draft[*in.LocaleId] = lextypes.BotLocaleStatusBuilding
	return &lexmodelsv2.BuildBotLocaleOutput{}, f.call("BuildBotLocale", *in.LocaleId, optFns)
}

func (f *fakeLexTarget) DescribeBotLocale(_ context.Context, in *lexmodelsv2.DescribeBotLocaleInput, optFns ...func(*lexmodelsv2.Options)) (*lexmodelsv2.DescribeBotLocaleOutput, error) {
	err := f.call("DescribeBotLocale", "", optFns)
	out := &lexmodelsv2.DescribeBotLocaleOutput{BotLocaleStatus: f.draft[*in.LocaleId]}
	if f.ready() {
		switch out.BotLocaleStatus {
		case lextypes.BotLocaleStatusBuilding:
			out.BotLocaleStatus = lextypes.BotLocaleStatusBuilt
			if f.failed["BuildBotLocale"] {
				out.BotLocaleStatus, out.FailureReasons = lextypes.BotLocaleStatusFailed, []string{"example reason"}
			}
			f.draft[*in.LocaleId] = out.BotLocaleStatus
		case lextypes.BotLocaleStatusDeleting:
			delete(f.draft, *in.LocaleId)
			return nil, errLexNotFound
		}
	}
	return out, err
}

func (f *fakeLexTarget) DeleteBotLocale(_ context.Context, in *lexmodelsv2.DeleteBotLocaleInput, optFns ...func(*lexmodelsv2.Options)) (*lexmodelsv2.DeleteBotLocaleOutput, error) {
	if *in.BotId != testNewBotID || *in.BotVersion != lexDraft {
		f.t.Errorf("DeleteBotLocale of version %s of bot %s", *in.BotVersion, *in.BotId)
	}
	f.draft[*in.LocaleId] = lextypes.BotLocaleStatusDeleting
	return &lexmodelsv2.DeleteBotLocaleOutput{}, f.call("DeleteBotLocale", *in.LocaleId, optFns)
}

func (f *fakeLexTarget) CreateBotVersion(_ context.Context, in *lexmodelsv2.CreateBotVersionInput, optFns ...func(*lexmodelsv2.Options)) (*lexmodelsv2.CreateBotVersionOutput, error) {
	if len(in.BotVersionLocaleSpecification) != len(f.draft) {
		f.t.Errorf("CreateBotVersion of %d languages, and the draft has %d", len(in.BotVersionLocaleSpecification), len(f.draft))
	}
	for locale := range in.BotVersionLocaleSpecification {
		if f.draft[locale] != lextypes.BotLocaleStatusBuilt {
			f.t.Errorf("CreateBotVersion with %s %s", locale, f.draft[locale])
		}
	}
	f.versions = append(f.versions, f.draftOf)
	return &lexmodelsv2.CreateBotVersionOutput{BotVersion: aws.String(fmt.Sprint(len(f.versions)))}, f.call("CreateBotVersion", f.draftOf, optFns)
}

func (f *fakeLexTarget) DescribeBotVersion(_ context.Context, _ *lexmodelsv2.DescribeBotVersionInput, optFns ...func(*lexmodelsv2.Options)) (*lexmodelsv2.DescribeBotVersionOutput, error) {
	if err := f.call("DescribeBotVersion", "", optFns); err != nil {
		return nil, err
	}
	if !f.ready() {
		return nil, errLexNotFound
	}
	if f.failed["CreateBotVersion"] {
		return &lexmodelsv2.DescribeBotVersionOutput{BotStatus: lextypes.BotStatusFailed}, nil
	}
	return &lexmodelsv2.DescribeBotVersionOutput{BotStatus: lextypes.BotStatusAvailable}, nil
}

func (f *fakeLexTarget) CreateBotAlias(_ context.Context, in *lexmodelsv2.CreateBotAliasInput, optFns ...func(*lexmodelsv2.Options)) (*lexmodelsv2.CreateBotAliasOutput, error) {
	f.aliases = append(f.aliases, *in)
	return &lexmodelsv2.CreateBotAliasOutput{BotAliasId: aws.String("NEW" + *in.BotAliasName)},
		f.call("CreateBotAlias", *in.BotAliasName+" on "+*in.BotVersion, optFns)
}

func (f *fakeLexTarget) UpdateBotAlias(_ context.Context, in *lexmodelsv2.UpdateBotAliasInput, optFns ...func(*lexmodelsv2.Options)) (*lexmodelsv2.UpdateBotAliasOutput, error) {
	f.testAlias = in
	return &lexmodelsv2.UpdateBotAliasOutput{}, f.call("UpdateBotAlias", *in.BotAliasId+" on "+*in.BotVersion, optFns)
}

func (f *fakeLexTarget) DescribeBotAlias(_ context.Context, _ *lexmodelsv2.DescribeBotAliasInput, optFns ...func(*lexmodelsv2.Options)) (*lexmodelsv2.DescribeBotAliasOutput, error) {
	status := lextypes.BotAliasStatusCreating
	if f.ready() {
		status = lextypes.BotAliasStatusAvailable
		if f.failed["CreateBotAlias"] {
			status = lextypes.BotAliasStatusFailed
		}
	}
	return &lexmodelsv2.DescribeBotAliasOutput{BotAliasStatus: status}, f.call("DescribeBotAlias", "", optFns)
}

// testLexExport is a version's export, with these languages. Its first ARN ends with what: how a fake knows which it is.
func testLexExport(t *testing.T, what string, locales ...string) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	add := func(name, content string) {
		w, err := z.Create(name)
		if err == nil {
			_, err = w.Write([]byte(content))
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	add("manifest.json", `{}`)
	add("ExampleV2Bot/Bot.json", `{"kendra":"arn:aws:kendra:us-east-1:000000000000:`+what+`"}`)
	for _, l := range locales {
		add("ExampleV2Bot/BotLocales/"+l+"/BotLocale.json", `{}`)
		add("ExampleV2Bot/BotLocales/"+l+"/Intents/Example/Intent.json", `{}`)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// testLexDefinition is a bot with an alias on version 10, one on version 9 and the test alias
func testLexDefinition() lexV2BotDefinition {
	alias := func(id, name, version string) lexV2AliasDefinition {
		return lexV2AliasDefinition{AliasArn: aws.String(lexV2ArnPrefix + "BOTA/" + id), BotAliasId: aws.String(id),
			BotAliasName: aws.String(name), BotVersion: aws.String(version)}
	}
	live := alias("ONE", "live", "10")
	live.Description = aws.String("an example")
	live.BotAliasLocaleSettings = map[string]lextypes.BotAliasLocaleSettings{"en_US": {Enabled: true,
		CodeHookSpecification: &lextypes.CodeHookSpecification{LambdaCodeHook: &lextypes.LambdaCodeHook{
			CodeHookInterfaceVersion: aws.String("1.0"), LambdaARN: aws.String(testFunctionA)}}}}
	live.ConversationLogSettings = &lextypes.ConversationLogSettings{AudioLogSettings: []lextypes.AudioLogSetting{{Enabled: true,
		Destination: &lextypes.AudioLogDestination{S3Bucket: &lextypes.S3BucketLogDestination{LogPrefix: aws.String("example"),
			S3BucketArn: aws.String("arn:aws:s3:::example-bucket")}}}}}
	live.SentimentAnalysisSettings = &lextypes.SentimentAnalysisSettings{DetectSentiment: true}
	return lexV2BotDefinition{BotId: aws.String("BOTA"), BotName: aws.String("ExampleV2Bot"), Region: aws.String("us-east-1"),
		RoleArn: aws.String(testLexRoleArn), DataPrivacy: &lextypes.DataPrivacy{ChildDirected: true},
		IdleSessionTTLInSeconds: aws.Int32(300),
		Aliases:                 []lexV2AliasDefinition{live, alias("TWO", "old", "9"), alias(lexTestAlias, "TestBotAlias", lexDraft)}}
}

// lexRestore is a restore of d, written as a backup writes it, of the instance with the ID instance, into the fakes
func lexRestore(t *testing.T, d lexV2BotDefinition, instance string, lex *fakeLexTarget) (*ConnectRestore, *fakeConnect) {
	t.Helper()
	out := t.TempDir()
	fw := &FileWriter{BasePath: out}
	if err := fw.init(instance); err != nil {
		t.Fatal(err)
	}
	if err := fw.write(d); err != nil {
		t.Fatal(err)
	}
	stem := d.fileStem()
	for v, locales := range map[string][]string{"10": {"en_US", "fr_FR"}, "9": {"en_US"}, lexDraft: {"en_US"}} {
		if err := fw.writeArchive(LexV2Definitions, safeName(stem+"-"+v, zipExtn), "application/zip",
			testLexExport(t, "version-"+v, locales...)); err != nil {
			t.Fatal(err)
		}
	}
	info := `{"Id":"` + instance + `"}`
	if err := os.WriteFile(filepath.Join(out, instance, "common", "instance.json"), []byte(info), 0o600); err != nil {
		t.Fatal(err)
	}
	lex.t = t
	old := promptAudioHTTP.Transport
	promptAudioHTTP.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodPut {
			t.Errorf("the export was sent with %s", r.Method)
		}
		if err := lex.errs["upload"]; err != nil {
			return nil, err
		}
		var err error
		lex.uploaded, err = io.ReadAll(r.Body)
		lex.uploads++
		status := http.StatusOK
		if lex.failed["upload"] || lex.uploads <= lex.uploadFails {
			status = http.StatusForbidden
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(r.URL.String())), Request: r}, err
	})
	t.Cleanup(func() { promptAudioHTTP.Transport = old })
	dst := &fakeConnect{}
	return &ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Element: LexV2Definitions, ConnectSvc: dst, LexSvc: lex,
		Source: filepath.Join(out, instance, string(LexV2Definitions), safeName(stem, jsonExtn)),
		sleep:  func(ctx context.Context, _ time.Duration) error { return ctx.Err() }}, dst
}

// TestRestoreLexDefinition checks a bot with aliases on two versions and the draft is made with each version in turn,
// oldest first, its aliases on the new versions with their settings, and those associated with the instance
func TestRestoreLexDefinition(t *testing.T) {
	logs := captureLog(t)
	lex := &fakeLexTarget{bots: []string{"ExampleV2Bot2"}}
	d := testLexDefinition()
	cr, dst := lexRestore(t, d, testInstanceID, lex)
	if err := cr.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"StartImport version-9", "BuildBotLocale en_US", "CreateBotVersion version-9",
		"DeleteBotLocale en_US", "StartImport version-10", "BuildBotLocale en_US", "BuildBotLocale fr_FR", "CreateBotVersion version-10",
		"DeleteBotLocale en_US", "DeleteBotLocale fr_FR", "StartImport version-DRAFT", "BuildBotLocale en_US",
		"CreateBotAlias live on 2", "CreateBotAlias old on 1", "UpdateBotAlias TSTALIASID on DRAFT",
	}
	if !slices.Equal(lex.calls, want) {
		t.Errorf("calls:\ngot:  %q\nwant: %q", lex.calls, want)
	}
	for _, region := range lex.regions {
		if region != "us-east-1" {
			t.Fatalf("a call to Region %q", region)
		}
	}
	if got := lex.imported; aws.ToString(got.BotName) != "ExampleV2Bot" || aws.ToString(got.RoleArn) != testLexRoleArn ||
		!got.DataPrivacy.ChildDirected || aws.ToInt32(got.IdleSessionTTLInSeconds) != 300 {
		t.Errorf("imported with %+v", got)
	}
	live, backedUp := lex.aliases[0], d.Aliases[0]
	if !reflect.DeepEqual(live.BotAliasLocaleSettings, backedUp.BotAliasLocaleSettings) ||
		!reflect.DeepEqual(live.ConversationLogSettings, backedUp.ConversationLogSettings) ||
		!reflect.DeepEqual(live.SentimentAnalysisSettings, backedUp.SentimentAnalysisSettings) ||
		aws.ToString(live.Description) != "an example" {
		t.Errorf("alias live's settings are %+v, want %+v", live, backedUp)
	}
	var associated []string
	for _, c := range dst.calls {
		associated = append(associated, aws.ToString(c.(*connect.AssociateBotInput).LexV2Bot.AliasArn))
	}
	if want := []string{lexV2ArnPrefix + "NEWBOT/NEWlive", lexV2ArnPrefix + "NEWBOT/NEWold", lexV2ArnPrefix + "NEWBOT/TSTALIASID"}; !slices.Equal(associated, want) {
		t.Errorf("associated %q, want %q", associated, want)
	}
	for _, want := range []string{
		`alias "live": backup ` + lexV2ArnPrefix + `BOTA/ONE → made as ` + lexV2ArnPrefix + `NEWBOT/NEWlive`,
		testFunctionA + ", which must exist and let lexv2.amazonaws.com invoke it for " + lexV2ArnPrefix + "NEWBOT/NEWlive",
	} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("the log doesn't say %q:\n%s", want, logs)
		}
	}
	if strings.Contains(logs.String(), "kendra") {
		t.Errorf("a warning of an ARN that's right where the bot is made:\n%s", logs)
	}
}

// TestRestoreLexDefinitionRefused checks what can't be restored is refused before Lex or Connect is asked to change
// anything
func TestRestoreLexDefinitionRefused(t *testing.T) {
	otherAccount := func(d *lexV2BotDefinition) {
		for i, a := range d.Aliases {
			d.Aliases[i].AliasArn = aws.String(strings.ReplaceAll(*a.AliasArn, "000000000000", "222222222222"))
		}
	}
	for name, tt := range map[string]struct {
		change func(*lexV2BotDefinition)
		setup  func(*ConnectRestore)
		lex    fakeLexTarget
		want   string
	}{
		"its name is taken":       {lex: fakeLexTarget{bots: []string{"ExampleV2Bot"}}, want: `already (THEIRBOT)`},
		"the new name is taken":   {lex: fakeLexTarget{bots: []string{"Copy"}}, setup: func(cr *ConnectRestore) { cr.NewName = "Copy" }, want: "already"},
		"the names can't be read": {lex: fakeLexTarget{errs: map[string]error{"ListBots": errLexDenied}}, want: "could not check whether"},
		"not a bot's file":        {change: func(d *lexV2BotDefinition) { d.Region = nil }, want: "isn't a Lex V2 bot's file"},
		"a network": {change: func(d *lexV2BotDefinition) { d.BotType = lextypes.BotTypeBotNetwork },
			want: "network of bots"},
		"no data privacy": {change: func(d *lexV2BotDefinition) { d.DataPrivacy = nil }, want: "directed at children"},
		"no aliases":      {change: func(d *lexV2BotDefinition) { d.Aliases = []lexV2AliasDefinition{} }, want: "no aliases"},
		"no export": {change: func(d *lexV2BotDefinition) { d.Aliases[1].BotVersion = aws.String("8") },
			want: "version 8 of bot"},
		"an odd version": {change: func(d *lexV2BotDefinition) { d.Aliases[1].BotVersion = aws.String("../9") },
			want: "isn't a number"},
		"no role":           {change: func(d *lexV2BotDefinition) { d.RoleArn = nil }, want: "--lex-role"},
		"another account's": {change: otherAccount, want: "--lex-role"},
		"another account's role": {change: otherAccount, setup: func(cr *ConnectRestore) {
			cr.LexRoleArn = "arn:aws:iam::222222222222:role/example"
		}, want: "isn't in the instance's account"},
		"not a role": {setup: func(cr *ConnectRestore) { cr.LexRoleArn = "arn:aws:iam::000000000000:user/example" },
			want: "isn't an IAM role's ARN"},
	} {
		t.Run(name, func(t *testing.T) {
			d := testLexDefinition()
			if tt.change != nil {
				tt.change(&d)
			}
			lex := tt.lex
			// A bot's file without its Region is named as the others are
			cr, dst := lexRestore(t, d, testInstanceID, &lex)
			if tt.setup != nil {
				tt.setup(cr)
			}
			err := cr.Restore(context.Background())
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Restore() = %v, want it to say %q", err, tt.want)
			}
			if len(lex.calls)+len(dst.calls) > 0 || lex.uploaded != nil {
				t.Errorf("it changed something first: %q, %s", lex.calls, describeCalls(dst.calls))
			}
		})
	}
}

// TestRestoreLexDefinitionNotAnExport checks a zip that isn't a bot's is refused before anything changes
func TestRestoreLexDefinitionNotAnExport(t *testing.T) {
	for name, data := range map[string][]byte{"not a zip": []byte("not a zip"), "no languages": testLexExport(t, "version-9")} {
		t.Run(name, func(t *testing.T) {
			lex := &fakeLexTarget{}
			cr, _ := lexRestore(t, testLexDefinition(), testInstanceID, lex)
			if err := os.WriteFile(filepath.Join(filepath.Dir(cr.Source), "ExampleV2Bot-BOTA-us-east-1-9.zip"), data, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := cr.Restore(context.Background()); err == nil || !strings.Contains(err.Error(), "isn't a bot's export") {
				t.Errorf("Restore() = %v, want the export refused", err)
			}
			if len(lex.calls) > 0 {
				t.Errorf("it changed something first: %q", lex.calls)
			}
		})
	}
}

// TestReadLexArchiveLocales checks an export's languages are found whatever its bot is called, and under another folder
func TestReadLexArchiveLocales(t *testing.T) {
	for _, folder := range []string{"ExampleV2Bot", "BotLocales", "export/ExampleV2Bot"} {
		var b bytes.Buffer
		z := zip.NewWriter(&b)
		_, err := z.Create(folder + "/BotLocales/en_US/BotLocale.json")
		if err = errors.Join(err, z.Close()); err != nil {
			t.Fatal(err)
		}
		if a, err := readLexArchive(b.Bytes()); err != nil || !slices.Equal(a.locales, []string{"en_US"}) {
			t.Errorf("in %s: languages %q, %v, want en_US", folder, a.locales, err)
		}
	}
}

// TestRestoreLexDefinitionUnknownInstance checks a bot from another Region, in a backup that doesn't say which instance it's
// from, is refused before anything is made, unless it's said to be another's
func TestRestoreLexDefinitionUnknownInstance(t *testing.T) {
	captureLog(t)
	d := testLexDefinition()
	d.Region = aws.String("eu-west-2")
	lex := &fakeLexTarget{}
	cr, _ := lexRestore(t, d, testInstanceID, lex)
	if err := os.Remove(filepath.Join(filepath.Dir(filepath.Dir(cr.Source)), "common", "instance.json")); err != nil {
		t.Fatal(err)
	}
	if err := cr.Restore(context.Background()); err == nil || !strings.Contains(err.Error(), "--into-another-instance") || len(lex.calls) > 0 {
		t.Errorf("Restore() = %v with calls %q, want it refused", err, lex.calls)
	}
	cr.IntoAnotherInstance, cr.m = true, nil
	if err := cr.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if lex.regions[0] != "us-east-1" {
		t.Errorf("made in %s, want the instance's Region", lex.regions[0])
	}
}

// TestRestoreLexDefinitionElsewhere checks a bot from another account and Region is made in the instance's, with the role
// given, its Lambda function the one of the same name there, and a warning of what can't come across
func TestRestoreLexDefinitionElsewhere(t *testing.T) {
	logs := captureLog(t)
	d := testLexDefinition()
	moved := strings.NewReplacer("us-east-1", "eu-west-2", "000000000000", "222222222222")
	d.Region = aws.String("eu-west-2")
	d.RoleArn = aws.String(moved.Replace(testLexRoleArn))
	for i, a := range d.Aliases {
		d.Aliases[i].AliasArn = aws.String(moved.Replace(*a.AliasArn))
	}
	hook := d.Aliases[0].BotAliasLocaleSettings["en_US"].CodeHookSpecification.LambdaCodeHook
	hook.LambdaARN = aws.String(moved.Replace(testFunctionA) + ":live")
	d.Aliases = d.Aliases[:1]
	lex := &fakeLexTarget{}
	cr, dst := lexRestore(t, d, targetInstanceID, lex)
	zipFile := filepath.Join(filepath.Dir(cr.Source), "ExampleV2Bot-BOTA-eu-west-2-10.zip")
	var export bytes.Buffer
	z := zip.NewWriter(&export)
	w, err := z.Create("ExampleV2Bot/BotLocales/en_US/Intents/Example/Intent.json")
	if err == nil {
		_, err = w.Write([]byte(`{"kendra":"arn:aws:kendra:eu-west-2:222222222222:index/example","bucket":"arn:aws:s3:::example-bucket"}`))
	}
	if err = errors.Join(err, z.Close(), os.WriteFile(zipFile, export.Bytes(), 0o600)); err != nil {
		t.Fatal(err)
	}
	const role = "arn:aws:iam::000000000000:role/other-role"
	cr.LexRoleArn, cr.NewName = role, "Copy"
	if err := cr.Restore(context.Background()); !errors.Is(err, ErrOtherInstance) {
		t.Errorf("without IntoAnotherInstance, Restore() = %v, want %v", err, ErrOtherInstance)
	}
	cr.IntoAnotherInstance = true
	if err := cr.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, region := range lex.regions {
		if region != "us-east-1" {
			t.Fatalf("a call to Region %q", region)
		}
	}
	if aws.ToString(lex.imported.RoleArn) != role || aws.ToString(lex.imported.BotName) != "Copy" {
		t.Errorf("imported with %+v", lex.imported)
	}
	alias := lex.aliases[0]
	if got := aws.ToString(alias.BotAliasLocaleSettings["en_US"].CodeHookSpecification.LambdaCodeHook.LambdaARN); got != testFunctionA+":live" {
		t.Errorf("the alias calls %s, want %s", got, testFunctionA+":live")
	}
	if alias.ConversationLogSettings != nil {
		t.Errorf("the alias logs to the other account: %+v", alias.ConversationLogSettings)
	}
	if got := len(dst.calls); got != 1 {
		t.Errorf("%d aliases associated, want 1", got)
	}
	for _, want := range []string{"conversation logs are left out", "names arn:aws:kendra:eu-west-2:222222222222:index/example"} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("the log doesn't say %q:\n%s", want, logs)
		}
	}
	if strings.Contains(logs.String(), "example-bucket") {
		t.Errorf("a warning of an ARN with no account or Region:\n%s", logs)
	}
}

// TestRestoreLexDefinitionFails checks a restore that fails part way says why and what's left, and never the upload's URL
func TestRestoreLexDefinitionFails(t *testing.T) {
	const unfinished, maybe = "is left unfinished: delete it", "Lex may have made bot"
	for name, tt := range map[string]struct {
		lex  fakeLexTarget
		want []string
		not  string
	}{
		"no upload URL": {fakeLexTarget{errs: map[string]error{"CreateUploadUrl": errLexDenied}}, []string{"AccessDenied"}, "may have"},
		"the upload":    {fakeLexTarget{failed: map[string]bool{"upload": true}}, []string{"HTTP status 403"}, "may have"},
		"the network":   {fakeLexTarget{errs: map[string]error{"upload": errBoom}}, []string{"upload it"}, "may have"},
		"the import":    {fakeLexTarget{failed: map[string]bool{"StartImport": true}}, []string{"example reason", maybe}, "delete it"},
		"a build":       {fakeLexTarget{failed: map[string]bool{"BuildBotLocale": true}}, []string{"build en_US", "example reason", unfinished}, maybe},
		"a version":     {fakeLexTarget{failed: map[string]bool{"CreateBotVersion": true}}, []string{"publish it", unfinished}, maybe},
		"an alias":      {fakeLexTarget{failed: map[string]bool{"CreateBotAlias": true}}, []string{`alias "live"`, unfinished}, maybe},
	} {
		t.Run(name, func(t *testing.T) {
			logs := captureLog(t)
			lex := tt.lex
			cr, dst := lexRestore(t, testLexDefinition(), testInstanceID, &lex)
			err := cr.Restore(context.Background())
			if err == nil {
				t.Fatal("Restore() gave no error")
			}
			for _, want := range tt.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("Restore() = %v, want it to say %q", err, want)
				}
			}
			if strings.Contains(err.Error(), tt.not) {
				t.Errorf("Restore() = %v, which shouldn't say %q", err, tt.not)
			}
			if s := err.Error() + logs.String(); strings.Contains(s, testSignature) || strings.Contains(s, testAudioHost) {
				t.Errorf("the upload's URL is in %s", s)
			}
			if len(dst.calls) > 0 {
				t.Errorf("an unfinished bot was associated: %s", describeCalls(dst.calls))
			}
		})
	}
}

// TestRestoreLexDefinitionNotAssociated checks an alias Connect refuses fails the restore, without calling the bot
// unfinished, and the others are still associated
func TestRestoreLexDefinitionNotAssociated(t *testing.T) {
	captureLog(t)
	cr, dst := lexRestore(t, testLexDefinition(), testInstanceID, &fakeLexTarget{})
	dst.errs = map[string]error{"AssociateBot": errBoom}
	err := cr.Restore(context.Background())
	if !errors.Is(err, errBoom) || !strings.Contains(err.Error(), "is restored, but its alias") || strings.Contains(err.Error(), "delete it") {
		t.Errorf("Restore() = %v", err)
	}
	if len(dst.calls) != 3 {
		t.Errorf("%d aliases tried, want 3", len(dst.calls))
	}
}

// TestRestoreLexDefinitionAnotherBot checks a later import that Lex made into another bot than the restore's stops it there
func TestRestoreLexDefinitionAnotherBot(t *testing.T) {
	captureLog(t)
	lex := &fakeLexTarget{strays: true}
	cr, dst := lexRestore(t, testLexDefinition(), testInstanceID, lex)
	err := cr.Restore(context.Background())
	if err == nil || !strings.Contains(err.Error(), `as bot "THEIRBOT"`) || !strings.Contains(err.Error(), testNewBotID+" in us-east-1, is left unfinished") {
		t.Errorf("Restore() = %v, want it to name both bots", err)
	}
	if last := lex.calls[len(lex.calls)-1]; last != "StartImport version-10" || len(dst.calls) > 0 {
		t.Errorf("it went on after the import: %q, %s", lex.calls, describeCalls(dst.calls))
	}
}

// TestRestoreLexDefinitionUploadsAgain checks an upload that fails is tried again
func TestRestoreLexDefinitionUploadsAgain(t *testing.T) {
	captureLog(t)
	lex := &fakeLexTarget{uploadFails: lexUploadTries - 1}
	cr, _ := lexRestore(t, testLexDefinition(), testInstanceID, lex)
	if err := cr.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if want := 3 + lex.uploadFails; lex.uploads != want {
		t.Errorf("%d uploads, want %d: three versions, and the failed ones again", lex.uploads, want)
	}
}

// TestRestoreLexDefinitionFromS3 checks the bot's file and its exports are read from a backup in S3
func TestRestoreLexDefinitionFromS3(t *testing.T) {
	captureLog(t)
	lex := &fakeLexTarget{}
	cr, dst := lexRestore(t, testLexDefinition(), testInstanceID, lex)
	bucket := newFakeS3()
	root := filepath.Dir(filepath.Dir(cr.Source))
	for _, file := range []string{"common/instance.json", string(LexV2Definitions) + "/ExampleV2Bot-BOTA-us-east-1.json",
		string(LexV2Definitions) + "/ExampleV2Bot-BOTA-us-east-1-9.zip", string(LexV2Definitions) + "/ExampleV2Bot-BOTA-us-east-1-10.zip",
		string(LexV2Definitions) + "/ExampleV2Bot-BOTA-us-east-1-DRAFT.zip"} {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(file)))
		if err != nil {
			t.Fatal(err)
		}
		bucket.objects[testBucket+"\x00prefix/"+testInstanceID+"/"+file] = data
	}
	cr.S3Svc = bucket
	cr.Source = "s3://" + testBucket + "/prefix/" + testInstanceID + "/" + string(LexV2Definitions) + "/ExampleV2Bot-BOTA-us-east-1.json"
	if err := cr.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(lex.versions) != 2 || len(dst.calls) != 3 {
		t.Errorf("%d versions made and %d aliases associated, want 2 and 3", len(lex.versions), len(dst.calls))
	}
}

// TestLexRestoreWaitEnds checks a wait for something Lex never finishes ends
func TestLexRestoreWaitEnds(t *testing.T) {
	waited := time.Duration(0)
	r := &lexBotRestore{cr: &ConnectRestore{sleep: func(_ context.Context, d time.Duration) error {
		waited += d
		return nil
	}}}
	err := r.wait(context.Background(), func() (bool, error) { return false, nil })
	if err == nil || waited != lexRestoreWait {
		t.Errorf("wait() = %v after %s, want an error after %s", err, waited, lexRestoreWait)
	}
}

// TestRestoreLexDefinitionStopped checks a restore that's stopped as Lex works ends there
func TestRestoreLexDefinitionStopped(t *testing.T) {
	captureLog(t)
	lex := &fakeLexTarget{}
	cr, _ := lexRestore(t, testLexDefinition(), testInstanceID, lex)
	cr.sleep = func(context.Context, time.Duration) error { return context.Canceled }
	if err := cr.Restore(context.Background()); !errors.Is(err, context.Canceled) {
		t.Errorf("Restore() = %v, want %v", err, context.Canceled)
	}
	if want := []string{"StartImport version-9"}; !slices.Equal(lex.calls, want) {
		t.Errorf("calls %q, want %q", lex.calls, want)
	}
}

// TestRestoreLexDefinitionDryRun checks a dry run says what it would make and changes nothing
func TestRestoreLexDefinitionDryRun(t *testing.T) {
	var out bytes.Buffer
	lex := &fakeLexTarget{}
	cr, dst := lexRestore(t, testLexDefinition(), testInstanceID, lex)
	cr.DryRun, cr.Out = true, &out
	if err := cr.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(lex.calls)+len(dst.calls) > 0 || lex.uploaded != nil {
		t.Errorf("a dry run changed something: %q, %s", lex.calls, describeCalls(dst.calls))
	}
	for _, want := range []string{`Lex V2 bot "ExampleV2Bot": backup BOTA in us-east-1 → would be made in us-east-1 with role ` + testLexRoleArn,
		"would import version 10, build en_US, fr_FR and publish it as a new version", "would import version DRAFT, build en_US and leave it as the draft",
		`would make alias "live" on what was version 10`, "calls Lambda function " + testFunctionA} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the dry run doesn't say %q:\n%s", want, &out)
		}
	}
}

// TestRestoreLexPolicy checks the restore's IAM policy in the docs allows each Lex call a bot's restore can make
// (LexRestoreAPI's methods), and what Lex's import needs besides
func TestRestoreLexPolicy(t *testing.T) {
	policy, err := os.ReadFile(filepath.Join("docs", "iam-policy.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, restore, _ := strings.Cut(string(policy), "\n## For a restore")
	i := strings.Index(restore, "| `restore --type "+string(LexV2Definitions)+"` |")
	if i < 0 {
		t.Fatalf("docs/iam-policy.md has no row for restore --type %s", LexV2Definitions)
	}
	row, _, _ := strings.Cut(restore[i:], "\n")
	var allowed []string
	for _, m := range regexp.MustCompile("`lex:([A-Za-z]+)`").FindAllStringSubmatch(row, -1) {
		allowed = append(allowed, m[1])
	}
	api := reflect.TypeFor[LexRestoreAPI]()
	// AWS's example policy for importing a bot
	want := []string{"CreateBot", "UpdateBot", "DeleteBot", "CreateBotLocale", "UpdateBotLocale", "CreateIntent", "UpdateIntent",
		"DeleteIntent", "CreateSlotType", "UpdateSlotType", "DeleteSlotType", "CreateSlot", "UpdateSlot", "DeleteSlot",
		"CreateCustomVocabulary", "UpdateCustomVocabulary", "DeleteCustomVocabulary"}
	for i := range api.NumMethod() {
		if name := api.Method(i).Name; name != "DescribeBot" { // only to map what names a bot, which has its own row
			want = append(want, name)
		}
	}
	for _, name := range want {
		if !slices.Contains(allowed, name) {
			t.Errorf("docs/iam-policy.md doesn't allow lex:%s, which the restore needs", name)
		}
	}
	if !strings.Contains(row, "`iam:PassRole`") || !strings.Contains(row, "`connect:AssociateBot`") {
		t.Error("docs/iam-policy.md's row doesn't have iam:PassRole and connect:AssociateBot")
	}
}

// TestLexDefinitionsNotInRestoreAll checks a whole-backup restore passes over bots' definitions, and says so only for a
// backup that has any
func TestLexDefinitionsNotInRestoreAll(t *testing.T) {
	for _, s := range backupSteps {
		if s.element == LexV2Definitions {
			t.Errorf("restore --all restores %s", LexV2Definitions)
		}
	}
	logs := captureLog(t)
	one, _ := lexRestore(t, testLexDefinition(), testInstanceID, &fakeLexTarget{})
	for source, want := range map[string]int{filepath.Dir(filepath.Dir(one.Source)): 1, t.TempDir(): 0} {
		logs.Reset()
		cr := &ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: source, ConnectSvc: &fakeConnect{}, all: true}
		if err := cr.leaveLexDefinitions(context.Background(), cr.mapper(nil)); err != nil {
			t.Fatal(err)
		}
		if n := strings.Count(logs.String(), "Skipped lex-v2-bot-definitions"); n != want {
			t.Errorf("said %d times that bots' definitions are left, want %d: %s", n, want, logs)
		}
	}
}
