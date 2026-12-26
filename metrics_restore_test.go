package connect_backup

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// goldenFile is the golden backup's file of element named name
func goldenFile(element ConnectElement, name string) string {
	return filepath.Join(goldenBackup, string(element), name+jsonExtn)
}

// accessDenied is Connect refusing a call the role may not make
var accessDenied = &types.AccessDeniedException{Message: aws.String("fake: not authorized")}

// filterMetric gives a metric's first component a filter on values
func filterMetric(d *types.MetricDefinition, values ...string) {
	d.MetricCalculation.CalculationComponents[0].MetricFilters = []types.MetricFilter{{
		MetricFilterKey: aws.String("QUEUE"), StringCondition: &types.MetricFilterStringCondition{Values: values}}}
}

// TestRestoreMetricIntoAnotherInstance restores the golden edited metric, given a filter on a queue, over the metric of
// its name: its published definition, then its saved one, each filtering on the target's queue and given the newest name
func TestRestoreMetricIntoAnotherInstance(t *testing.T) {
	source := copyBackupWith(t, Metrics, testEditedMetricID, func(b *metricBackup) {
		for _, d := range []*types.MetricDefinition{&b.MetricDefinition, b.Published} {
			filterMetric(d, testQueueID, testInstanceArn+"/queue/"+testQueueID, "example")
		}
		b.Published.Name = aws.String("example-old-name")
	})
	target := targetFrom(t, Metrics, Queues)
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, ConnectSvc: target,
		Element: Metrics, Source: source}
	if err := cr.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	noSourceIDs(t, target.writes)
	if got, want := target.writeNames(), []string{"UpdateMetricContent", "UpdateMetricMetadata", "UpdateMetricContent",
		"UpdateMetricMetadata", "TagResource"}; !slices.Equal(got, want) {
		t.Fatalf("calls %q, want %q", got, want)
	}
	id := targetID(testEditedMetricID)
	for i, wantID := range []string{id, id, id + metricSaved, id + metricSaved} {
		switch in := target.writes[i].(type) {
		case *connect.UpdateMetricContentInput:
			got := in.MetricCalculation.CalculationComponents[0].MetricFilters[0].StringCondition.Values
			want := []string{targetID(testQueueID), targetInstanceArn + "/queue/" + targetID(testQueueID), "example"}
			if aws.ToString(in.MetricId) != wantID || !slices.Equal(got, want) {
				t.Errorf("call %d: metric %s filtering on %q, want %s and %q", i, aws.ToString(in.MetricId), got, wantID, want)
			}
		case *connect.UpdateMetricMetadataInput:
			if aws.ToString(in.MetricId) != wantID || aws.ToString(in.Name) != "example-edited-metric" {
				t.Errorf("call %d: metric %s named %q, want %s and the newest name", i, aws.ToString(in.MetricId),
					aws.ToString(in.Name), wantID)
			}
		}
	}
	if tag := target.writes[4].(*connect.TagResourceInput); aws.ToString(tag.ResourceArn) != targetInstanceArn+"/metric/"+id {
		t.Errorf("tagged %s, want the target's metric", aws.ToString(tag.ResourceArn))
	}
}

// TestRestoreNewerTypeRefused refuses, before anything changes, each item another instance has no single match for or
// that names what it can't map, saying what
func TestRestoreNewerTypeRefused(t *testing.T) {
	const unknown = "00000000-0000-0000-0000-0000000000ff"
	filtered := func(value string) string {
		return copyBackupWith(t, Metrics, testMetricID, func(b *metricBackup) { filterMetric(&b.MetricDefinition, value) })
	}
	tests := map[string]struct {
		element ConnectElement
		source  string
		has     []ConnectElement // what the target has; twice for two of the type
		create  string
		want    string
	}{
		"metric filter, unknown ID": {Metrics, filtered(unknown), []ConnectElement{Metrics}, "", unknown},
		"metric filter, queue not in the target": {Metrics, filtered(testQueueID), []ConnectElement{Metrics}, "",
			`no queues "example-queue"`},
		"new metric, unknown ID": {Metrics, filtered(unknown), nil, "example-copy", unknown},
		"metric missing":         {Metrics, goldenFile(Metrics, testMetricID), nil, "", `--create "example-metric"`},
		"metric twice": {Metrics, goldenFile(Metrics, testMetricID), []ConnectElement{Metrics, Metrics}, "",
			`2 of metrics "example-metric"`},
		"test case flow not in the target": {TestCases, goldenFile(TestCases, testCaseID), []ConnectElement{TestCases}, "",
			`no flows "example-flow"`},
		"test case missing": {TestCases, goldenFile(TestCases, testCaseID), []ConnectElement{Flows}, "", `--create "example-test"`},
		"test case twice": {TestCases, goldenFile(TestCases, testCaseID), []ConnectElement{Flows, TestCases, TestCases}, "",
			`2 of test cases "example-test"`},
		"extraction definition missing": {ExtractionDefinitions, goldenFile(ExtractionDefinitions, "example-extraction"), nil, "",
			`--create "example-extraction"`},
		"extraction definition twice": {ExtractionDefinitions, goldenFile(ExtractionDefinitions, "example-extraction"),
			[]ConnectElement{ExtractionDefinitions, ExtractionDefinitions}, "", `2 of extraction definitions "example-extraction"`},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			target := targetFrom(t, tt.has...)
			cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, ConnectSvc: target,
				Element: tt.element, Source: tt.source, NewName: tt.create}
			err := cr.Restore(context.Background())
			if !errors.Is(err, ErrUnmapped) || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Restore() = %v, want ErrUnmapped saying %q", err, tt.want)
			}
			if len(target.writes) != 0 {
				t.Errorf("changed the instance: %q", target.writeNames())
			}
		})
	}
}

// TestRestoreNewerTypePartFails checks a restore whose second write fails, after the published definition or content
// went back, fails saying only that part is restored, and writes nothing after it
func TestRestoreNewerTypePartFails(t *testing.T) {
	for _, tt := range []struct {
		element     ConnectElement
		id, call    string
		what, title string
	}{
		{Metrics, testEditedMetricID, "UpdateMetricContent saved", "definition", "metric"},
		{Metrics, testEditedMetricID, "UpdateMetricMetadata saved", "definition", "metric"},
		{TestCases, testEditedCaseID, "UpdateTestCase SAVED", "content", "test case"},
	} {
		for newName, want := range map[string]string{
			"":             ": only its published " + tt.what + " is restored, its newer saved " + tt.what + " isn't",
			"example-copy": tt.title + ` "example-copy" made, but only its published ` + tt.what + " is restored",
		} {
			t.Run(tt.call+"/"+newName, func(t *testing.T) {
				dst := failing(tt.call, errBoom)
				cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), ConnectSvc: dst, Element: tt.element,
					NewName: newName, Source: goldenFile(tt.element, tt.id)}
				if err := cr.Restore(context.Background()); !errors.Is(err, errBoom) || !strings.Contains(err.Error(), want) {
					t.Errorf("Restore() = %v, want %q", err, want)
				}
				method, _, _ := strings.Cut(tt.call, " ")
				if last := reflect.TypeOf(dst.calls[len(dst.calls)-1]).Elem().Name(); last != method+"Input" {
					t.Errorf("calls %s, want the failed one last", describeCalls(dst.calls))
				}
			})
		}
	}
}

// TestRestoreNewerTypeDenied checks a write the role is denied fails the restore, as itself, and nothing is written
// after it; and so does a create whose answer has no ID
func TestRestoreNewerTypeDenied(t *testing.T) {
	for _, tt := range []struct {
		element    ConnectElement
		file, call string
		newName    string
	}{
		{Metrics, testMetricID, "CreateMetric", "example-copy"},
		{Metrics, testMetricID, "UpdateMetricContent", ""},
		{TestCases, testCaseID, "CreateTestCase", "example-copy"},
		{TestCases, testCaseID, "UpdateTestCase", ""},
		{ExtractionDefinitions, "example-extraction", "CreateExtractionDefinition", "example-copy"},
		{ExtractionDefinitions, "example-extraction", "UpdateExtractionDefinition", ""},
	} {
		t.Run(tt.call, func(t *testing.T) {
			dst := failing(tt.call, accessDenied)
			cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), ConnectSvc: dst, Element: tt.element,
				NewName: tt.newName, Source: goldenFile(tt.element, tt.file)}
			if err := cr.Restore(context.Background()); !errors.Is(err, accessDenied) {
				t.Errorf("Restore() = %v, want it denied", err)
			}
			if len(dst.calls) != 1 {
				t.Errorf("calls %s, want the denied one alone", describeCalls(dst.calls))
			}
			if tt.newName == "" {
				return
			}
			cr.ConnectSvc, cr.svc, cr.m = &fakeConnect{noNewerTypeInAnswer: true}, nil, nil
			if err := cr.Restore(context.Background()); err == nil || !strings.Contains(err.Error(), "Connect returned no") {
				t.Errorf("no ID in the answer: Restore() = %v, want an error saying so", err)
			}
		})
	}
}

// TestRestoreNewerTypeAgain restores items over themselves twice, with nothing to change: the same updates each time,
// and nothing made
func TestRestoreNewerTypeAgain(t *testing.T) {
	for element, file := range map[ConnectElement]string{Metrics: testEditedMetricID, TestCases: testEditedCaseID,
		ExtractionDefinitions: "example-extraction"} {
		t.Run(string(element), func(t *testing.T) {
			target := targetFrom(t, element, Flows)
			restore := func() []any {
				target.writes = nil
				cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, ConnectSvc: target,
					Element: element, Source: goldenFile(element, file)}
				if err := cr.Restore(context.Background()); err != nil {
					t.Fatal(err)
				}
				return target.writes
			}
			first, second := restore(), restore()
			if len(first) == 0 || !reflect.DeepEqual(first, second) {
				t.Errorf("restored again with %s, want the first restore's calls: %s", describeCalls(second), describeCalls(first))
			}
			for _, name := range target.writeNames() {
				if strings.HasPrefix(name, "Create") {
					t.Errorf("%s: an item the instance has was made again", name)
				}
			}
		})
	}
}

// TestRestoreNewerTypeDryRun prints each call and makes none, in place and as a new item
func TestRestoreNewerTypeDryRun(t *testing.T) {
	for _, tt := range []struct {
		element       ConnectElement
		file, newName string
		want          []string
	}{
		{Metrics, testEditedMetricID, "", []string{"UpdateMetricContent", "UpdateMetricMetadata", metricSaved, "TagResource"}},
		{Metrics, testEditedMetricID, "example-copy", []string{"CreateMetric", "UpdateMetricContent", dryRunIDPrefix + "1" + metricSaved}},
		{TestCases, testEditedCaseID, "", []string{"UpdateTestCase", `"Status":"PUBLISHED"`, `"Status":"SAVED"`, "TagResource"}},
		{TestCases, testEditedCaseID, "example-copy", []string{"CreateTestCase", "UpdateTestCase"}},
		{ExtractionDefinitions, "example-extraction", "", []string{"UpdateExtractionDefinition"}},
		{ExtractionDefinitions, "example-extraction", "example-copy", []string{"CreateExtractionDefinition"}},
	} {
		t.Run(string(tt.element)+"/"+tt.newName, func(t *testing.T) {
			var out bytes.Buffer
			dst := &fakeConnect{}
			cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), ConnectSvc: dst, Element: tt.element,
				Source: goldenFile(tt.element, tt.file), NewName: tt.newName, DryRun: true, Out: &out}
			if err := cr.Restore(context.Background()); err != nil {
				t.Fatal(err)
			}
			if len(dst.calls) != 0 {
				t.Errorf("a dry run made calls: %s", describeCalls(dst.calls))
			}
			for _, want := range tt.want {
				if !strings.Contains(out.String(), want) {
					t.Errorf("dry run output has no %q:\n%s", want, out.String())
				}
			}
		})
	}
}

// TestRestoreMetricLeavesConnectsOwn checks a file of one of Connect's own metrics changes nothing, and one without a
// calculation is refused
func TestRestoreMetricLeavesConnectsOwn(t *testing.T) {
	for want, edit := range map[string]func(*metricBackup){
		"":                                  func(b *metricBackup) { b.Type = types.MetricTypeAwsManaged },
		"no Id, Name and MetricCalculation": func(b *metricBackup) { b.MetricCalculation = nil },
	} {
		dst := &fakeConnect{}
		cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), ConnectSvc: dst, Element: Metrics,
			Source: copyBackupWith(t, Metrics, testMetricID, edit)}
		err := cr.Restore(context.Background())
		if (err == nil) != (want == "") || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("Restore() = %v, want %q", err, want)
		}
		if len(dst.calls) != 0 {
			t.Errorf("calls %s, want none", describeCalls(dst.calls))
		}
	}
}

// TestRestoreRuleExtractionDefinitions maps the extraction definitions a rule names, by ID and by ARN, to the target's,
// and refuses a rule naming one the target hasn't
func TestRestoreRuleExtractionDefinitions(t *testing.T) {
	source := copyBackupWith(t, Rules, "example-rule", func(r *types.Rule) {
		r.Actions = []types.RuleAction{{ActionType: types.ActionTypeExtractInformation,
			ExtractInformationAction: &types.ExtractInformationActionDefinition{
				RulesExtractionDefinitions: []types.RulesExtractionDefinitionIdentifier{{Identifier: aws.String(testExtractionID)},
					{Identifier: aws.String(testInstanceArn + "/extraction-definition/" + testExtractionID)}}}}}
	})
	restore := func(elements ...ConnectElement) (*fakeTarget, error) {
		target := targetFrom(t, elements...)
		cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, ConnectSvc: target,
			Element: Rules, Source: source}
		return target, cr.Restore(context.Background())
	}
	target, err := restore(Rules, ExtractionDefinitions, Queues, Flows, Users)
	if err != nil {
		t.Fatal(err)
	}
	noSourceIDs(t, target.writes)
	got := target.writes[0].(*connect.UpdateRuleInput).Actions[0].ExtractInformationAction.RulesExtractionDefinitions
	id := targetID(testExtractionID)
	if len(got) != 2 || aws.ToString(got[0].Identifier) != id ||
		aws.ToString(got[1].Identifier) != targetInstanceArn+"/extraction-definition/"+id {
		t.Errorf("rule's extraction definitions %s, want the target's", dump(reflect.ValueOf(got)))
	}
	target, err = restore(Rules, Queues, Flows, Users)
	if !errors.Is(err, ErrUnmapped) || !strings.Contains(err.Error(), "example-extraction") || len(target.writes) != 0 {
		t.Errorf("Restore() = %v with writes %q, want ErrUnmapped naming the definition, and none", err, target.writeNames())
	}
}
