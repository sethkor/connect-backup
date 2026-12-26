package connect_backup

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// IDs in a test case's content that aren't objects': one of its own steps, and one only its designer uses
const (
	testStepID     = "33333333-3333-3333-3333-333333333333"
	testDesignerID = "44444444-4444-4444-4444-444444444444"
)

// testCaseNaming is a test case's content naming a queue by ID, and hours by ARN, of the instance whose ARN is given, id
// giving each object's ID there; with a step of its own, an ID only in its Metadata, an escape and a phone number
func testCaseNaming(instanceArn string, id func(string) string) string {
	return `{"Version": "2019-10-30", "Metadata": {"` + testStepID + `": {"note": "` + testDesignerID + `"}},` +
		` "Observations": [{"Identifier": "` + testStepID + `", "Event": {"Properties": {"Text": "caf\u00e9 \/ <b>"}},` +
		` "Actions": [{"Parameters": {"QueueId": "` + id(testQueueID) + `", "HoursOfOperationId": "` + instanceArn +
		`/operating-hours/` + id(testHoursID) + `", "Number": "` + testPhoneNumber + `", "Wait": 1.50}}],` +
		` "Transitions": {"NextObservations": ["` + testStepID + `"]}}]}`
}

// voiceTestCase is the golden edited test case made a voice one, whose contents name the source's objects
func voiceTestCase(t *testing.T, edit func(*testCaseBackup)) string {
	t.Helper()
	return copyBackupWith(t, TestCases, testEditedCaseID, func(b *testCaseBackup) {
		for _, c := range []*types.TestCase{&b.TestCase, b.Published} {
			c.Content = aws.String(testCaseNaming(testInstanceArn, func(id string) string { return id }))
			c.EntryPoint = &types.TestCaseEntryPoint{Type: types.TestCaseEntryPointTypeVoiceCall,
				VoiceCallEntryPointParameters: &types.VoiceCallEntryPointParameters{FlowId: aws.String(testInstanceArn + "/contact-flow/" + testFlowID),
					SourcePhoneNumber: aws.String(testPhoneNumber), DestinationPhoneNumber: aws.String(testPhoneNumber)}}
			c.InitializationData = aws.String(`{"Attributes":{"customer":"` + testDesignerID + `","mobile":"+19999999999"}}`)
		}
		if edit != nil {
			edit(b)
		}
	})
}

// TestRestoreTestCaseIntoAnotherInstance restores an edited voice test case over the target's of its name: published,
// then saved, with its flow and what its content names the target's, and all else in the content byte for byte
func TestRestoreTestCaseIntoAnotherInstance(t *testing.T) {
	target := targetFrom(t, TestCases, Flows, Queues, HoursOfOperation, PhoneNumbers)
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, ConnectSvc: target,
		Element: TestCases, Source: voiceTestCase(t, nil)}
	if err := cr.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	noSourceIDs(t, target.writes)
	if got, want := target.writeNames(), []string{"UpdateTestCase", "UpdateTestCase", "TagResource"}; !slices.Equal(got, want) {
		t.Fatalf("calls %q, want %q", got, want)
	}
	want := testCaseNaming(targetInstanceArn, targetID)
	for i, status := range []types.TestCaseStatus{types.TestCaseStatusPublished, types.TestCaseStatusSaved} {
		in := target.writes[i].(*connect.UpdateTestCaseInput)
		if in.Status != status || aws.ToString(in.TestCaseId) != targetID(testEditedCaseID) {
			t.Errorf("call %d writes test case %s as %s, want the target's as %s", i, aws.ToString(in.TestCaseId), in.Status, status)
		}
		if got := aws.ToString(in.Content); got != want {
			t.Errorf("content\ngot:  %s\nwant: %s", got, want)
		}
		if got := aws.ToString(in.EntryPoint.VoiceCallEntryPointParameters.FlowId); got !=
			targetInstanceArn+"/contact-flow/"+targetID(testFlowID) {
			t.Errorf("starts at flow %s, want the target's", got)
		}
		if got := aws.ToString(in.InitializationData); !strings.Contains(got, testDesignerID) || !strings.Contains(got, "+19999999999") {
			t.Errorf("initialization data %s, want its own ID and number kept", got)
		}
	}
}

// TestRestoreTestCaseUnmapped stops a test case, before anything changes, whose phone numbers or content name what the
// other instance hasn't, without printing a number
func TestRestoreTestCaseUnmapped(t *testing.T) {
	entry := func(b *testCaseBackup) *types.VoiceCallEntryPointParameters {
		return b.EntryPoint.VoiceCallEntryPointParameters
	}
	const other = "+19999999999"
	for want, edit := range map[string]func(*testCaseBackup){
		"destination phone number":   func(b *testCaseBackup) { entry(b).DestinationPhoneNumber = aws.String(other) },
		"source phone number":        func(b *testCaseBackup) { entry(b).SourcePhoneNumber = aws.String(other) },
		"content's phone number":     func(b *testCaseBackup) { b.Content = aws.String(`{"Number":"` + other + `"}`) },
		"it names " + testDesignerID: func(b *testCaseBackup) { b.Content = aws.String(`{"QueueId":"` + testDesignerID + `"}`) },
		`no users "example.user"`:    func(b *testCaseBackup) { b.Content = aws.String(`{"AgentId":"` + testUserID + `"}`) },
		"its content isn't JSON":     func(b *testCaseBackup) { b.Content = aws.String(`{`) },
	} {
		t.Run(want, func(t *testing.T) {
			target := targetFrom(t, TestCases, Flows, Queues, HoursOfOperation, PhoneNumbers)
			cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, ConnectSvc: target,
				Element: TestCases, Source: voiceTestCase(t, edit)}
			err := cr.Restore(context.Background())
			if !errors.Is(err, ErrUnmapped) || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), other) {
				t.Errorf("Restore() = %v, want ErrUnmapped saying %q, without the number", err, want)
			}
			if len(target.writes) != 0 {
				t.Errorf("changed the instance: %q", target.writeNames())
			}
		})
	}
}

// TestRestoreTestCaseSameInstance sends a test case back to its own instance as it was backed up, whatever it names, and
// a dry run of it shows no phone number and nothing the synthetic customer knows
func TestRestoreTestCaseSameInstance(t *testing.T) {
	const content = `{"Number":"+19999999999","QueueId":"` + testDesignerID + `"}`
	source := voiceTestCase(t, func(b *testCaseBackup) {
		b.Content = aws.String(content)
		b.SyntheticCustomerConfiguration = &types.SyntheticCustomerConfiguration{Enabled: aws.Bool(true),
			Scenario: &types.SyntheticCustomerScenario{Name: aws.String("example-scenario"), InitialQuery: aws.String("example secret")}}
	})
	dst := &fakeConnect{}
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), ConnectSvc: dst, Element: TestCases, Source: source}
	if err := cr.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if in, ok := dst.calls[1].(*connect.UpdateTestCaseInput); !ok || aws.ToString(in.Content) != content ||
		in.SyntheticCustomerConfiguration == nil ||
		aws.ToString(in.SyntheticCustomerConfiguration.Scenario.InitialQuery) != "example secret" {
		t.Errorf("calls %s, want the saved content and synthetic customer as backed up", describeCalls(dst.calls))
	}

	var out bytes.Buffer
	cr = ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), ConnectSvc: dst, Element: TestCases, Source: source,
		DryRun: true, Out: &out}
	if err := cr.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, hidden := range []string{"+19999999999", testPhoneNumber, "example secret"} {
		if strings.Contains(out.String(), hidden) {
			t.Errorf("dry run output holds %q:\n%s", hidden, out.String())
		}
	}
	if !strings.Contains(out.String(), "example-scenario") || !strings.Contains(out.String(), redacted) {
		t.Errorf("dry run output doesn't show the test case, redacted:\n%s", out.String())
	}
}

// TestRestoreBackupSkipsMetricAndTestCase restores a whole backup holding a metric and a test case that can't go into the
// other instance: each is passed over, whole, the rest is restored, and it ends with ErrSkipped naming both
func TestRestoreBackupSkipsMetricAndTestCase(t *testing.T) {
	root := filepath.Dir(filepath.Dir(voiceTestCase(t, func(b *testCaseBackup) {
		b.EntryPoint.VoiceCallEntryPointParameters.DestinationPhoneNumber = aws.String("+19999999999")
	})))
	metric := copyBackupWith(t, Metrics, testMetricID, func(b *metricBackup) { filterMetric(&b.MetricDefinition, testDesignerID) })
	copyFile(t, metric, filepath.Join(root, string(Metrics), testMetricID+jsonExtn))
	for _, createMissing := range []bool{false, true} {
		target := targetFrom(t, append(slices.Clone(restorable), notRestorable...)...)
		update, bad := "Update", []string{targetID(testEditedCaseID), targetID(testMetricID)}
		if createMissing {
			target.objects[Metrics], target.objects[TestCases] = nil, nil
			update, bad = "Create", []string{"example-edited-test", "Name:example-metric "}
		}
		cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: root,
			ConnectSvc: target, CreateMissing: createMissing}
		err := cr.RestoreBackup(context.Background())
		if !errors.Is(err, ErrSkipped) || !strings.Contains(err.Error(), `test case "example-edited-test"`) ||
			!strings.Contains(err.Error(), `metric "example-metric"`) || strings.Contains(err.Error(), "+19999999999") {
			t.Fatalf("CreateMissing %v: RestoreBackup() = %v, want ErrSkipped naming both, without the number", createMissing, err)
		}
		names := target.writeNames()
		for _, want := range []string{update + "TestCase", "UpdateRule", "UpdatePhoneNumberMetadata"} {
			if !slices.Contains(names, want) {
				t.Errorf("CreateMissing %v: no %s in %q", createMissing, want, names)
			}
		}
		for _, w := range target.writes {
			for _, b := range bad {
				if strings.Contains(describeCalls([]any{w}), b) {
					t.Errorf("CreateMissing %v: wrote what it passed over: %s", createMissing, describeCalls([]any{w}))
				}
			}
		}
	}
}

// copyFile copies the file from over the file to
func copyFile(t *testing.T, from, to string) {
	t.Helper()
	data, err := os.ReadFile(from)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(to, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestJSONStrings finds each string value with its member and place, and whether it's under Metadata
func TestJSONStrings(t *testing.T) {
	text := `{ "a" : "one", "b":[ "two", {"c":"th\"ree"}, "four" ], "Metadata":{"d":["five"]}, "e":null, "f":"six" }`
	got, err := jsonStrings(text)
	if err != nil {
		t.Fatal(err)
	}
	want := []jsonString{{value: "one", key: "a"}, {value: "two", key: "b"}, {value: `th"ree`, key: "c"}, {value: "four", key: "b"},
		{value: "five", key: "d", metadata: true}, {value: "six", key: "f"}}
	raw := []string{`"one"`, `"two"`, `"th\"ree"`, `"four"`, `"five"`, `"six"`}
	if len(got) != len(want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	for i, g := range got {
		if text[g.start:g.end] != raw[i] {
			t.Errorf("string %d is at %q, want %q", i, text[g.start:g.end], raw[i])
		}
		g.start, g.end = 0, 0
		if g != want[i] {
			t.Errorf("string %d is %+v, want %+v", i, g, want[i])
		}
	}
	if _, err := jsonStrings(`{"a":`); err == nil {
		t.Error("no error for text that isn't JSON")
	}
}
