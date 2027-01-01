package connect_backup

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
	"github.com/aws/smithy-go/middleware"
)

// recordingConnect is Connect's real client with fake answering in place of AWS: names gets each call's, once
func recordingConnect(fake ConnectAPI, names map[string]bool) *connect.Client {
	answer := middleware.InitializeMiddlewareFunc("fake", func(ctx context.Context, in middleware.InitializeInput,
		_ middleware.InitializeHandler) (out middleware.InitializeOutput, md middleware.Metadata, err error) {
		name := strings.TrimSuffix(reflect.TypeOf(in.Parameters).Elem().Name(), "Input")
		names[name] = true
		method := reflect.ValueOf(fake).MethodByName(name)
		if !method.IsValid() {
			return out, md, fmt.Errorf("no %s in the fake", name)
		}
		got := method.Call([]reflect.Value{reflect.ValueOf(ctx), reflect.ValueOf(in.Parameters)})
		out.Result = got[0].Interface()
		err, _ = got[1].Interface().(error)
		return out, md, err
	})
	return connect.New(connect.Options{Region: "us-east-1", APIOptions: []func(*middleware.Stack) error{
		func(s *middleware.Stack) error { return s.Initialize.Add(answer, middleware.After) },
	}})
}

var connectAction = regexp.MustCompile(`(?m)^ +- connect:([A-Za-z0-9]+)`)

// TestTemplateActions checks the Lambda's role allows the Connect calls a backup makes and no others, and the IAM policy in
// the docs the same
func TestTemplateActions(t *testing.T) {
	made := map[string]bool{}
	client := recordingConnect(&fakeConnect{}, made)
	cb := ConnectBackup{Svc: client, TheWriter: &FileWriter{BasePath: t.TempDir()}, AllVersions: true,
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)}}
	if err := cb.Backup(context.Background()); err != nil {
		t.Fatal(err)
	}
	var want []string
	for name := range made {
		want = append(want, name)
	}
	slices.Sort(want)

	policy, err := os.ReadFile(filepath.Join("docs", "iam-policy.md"))
	if err != nil {
		t.Fatal(err)
	}
	backup, _, ok := strings.Cut(string(policy), "\n## For a restore")
	if !ok {
		t.Fatal("docs/iam-policy.md has no section for a restore after the backup's")
	}
	template, err := os.ReadFile(filepath.Join("lambda", "template.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for file, text := range map[string]string{"docs/iam-policy.md": backup, "lambda/template.yaml": string(template)} {
		var allowed []string
		for _, m := range connectAction.FindAllStringSubmatch(text, -1) {
			allowed = append(allowed, m[1])
		}
		slices.Sort(allowed)
		allowed = slices.Compact(allowed)
		for _, name := range want {
			if !slices.Contains(allowed, name) {
				t.Errorf("%s doesn't allow connect:%s, which a backup calls", file, name)
			}
		}
		for _, name := range allowed {
			if !slices.Contains(want, name) {
				t.Errorf("%s allows connect:%s, which a backup doesn't call", file, name)
			}
		}
	}
}

var lexAction = regexp.MustCompile(`(?m)^ +- lex:([A-Za-z0-9]+)`)

// TestTemplateLexActions checks the Lambda's role, and the backup's IAM policy in the docs, allow each Lex call a backup can
// make (LexAPI's methods), with what Lex itself needs to
// export a bot, and no others. The template allows an export only under its condition
func TestTemplateLexActions(t *testing.T) {
	api := reflect.TypeFor[LexAPI]()
	var want []string
	for i := range api.NumMethod() {
		want = append(want, api.Method(i).Name)
	}
	// What Lex reads to make an export, with the caller's permissions: AWS's example policy for exporting a bot
	want = append(want, "DescribeBotLocale", "ListBotLocales", "DescribeIntent", "ListIntents", "DescribeSlotType",
		"ListSlotTypes", "DescribeSlot", "ListSlots", "DescribeCustomVocabulary")
	slices.Sort(want)
	policy, err := os.ReadFile(filepath.Join("docs", "iam-policy.md"))
	if err != nil {
		t.Fatal(err)
	}
	backup, _, ok := strings.Cut(string(policy), "\n## For a restore")
	if !ok {
		t.Fatal("docs/iam-policy.md has no section for a restore after the backup's")
	}
	template, err := os.ReadFile(filepath.Join("lambda", "template.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	// A Windows checkout's lines end in CRLF
	_, conditional, _ := strings.Cut(strings.ReplaceAll(string(template), "\r\n", "\n"), "            - !If\n              - BackUpLexBots\n")
	conditional, _, ok = strings.Cut(conditional, "              - !Ref AWS::NoValue\n")
	if got := len(lexAction.FindAllString(conditional, -1)); !ok || got != len(want)-2 {
		t.Errorf("lambda/template.yaml allows %d Lex actions only with lexBots, want %d: all but DescribeBot and DescribeBotAlias",
			got, len(want)-2)
	}
	for file, text := range map[string]string{"docs/iam-policy.md": backup, "lambda/template.yaml": string(template)} {
		var allowed []string
		for _, m := range lexAction.FindAllStringSubmatch(text, -1) {
			allowed = append(allowed, m[1])
		}
		slices.Sort(allowed)
		if !slices.Equal(allowed, want) {
			t.Errorf("%s allows the Lex actions %q, want %q", file, allowed, want)
		}
		// In any Region: a bot is looked up in its own
		for _, resource := range []string{"bot/*", "bot-alias/*"} {
			if want := `"arn:aws:lex:*:${AWS::AccountId}:` + resource + `"`; !strings.Contains(text, want) {
				t.Errorf("%s doesn't allow the Lex actions on %s", file, want)
			}
		}
	}
}

// TestDeployQuotesParameters checks make sam-deploy and its example give SAM each value in both kinds of quotes: it takes
// an empty one without them as no value, which leaves the stack's old one, and cuts one at a space
func TestDeployQuotesParameters(t *testing.T) {
	for _, file := range []string{"Makefile", "env.mk.example"} {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		parts := strings.Split(string(data), "ParameterValue=")
		if len(parts) < 3 {
			t.Errorf("%s: %d values given, want two or more", file, len(parts)-1)
		}
		for _, value := range parts[1:] {
			if !strings.HasPrefix(value, `'"`) {
				t.Errorf("%s: a value isn't in both kinds of quotes: %.30s", file, value)
			}
		}
	}
}
