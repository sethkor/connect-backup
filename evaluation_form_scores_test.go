package connect_backup

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// formHTTPClient stands in for Connect's evaluation form API: it answers DescribeEvaluationForm with an unlocked
// draft, version 1, and records the body of each create or update it's sent
type formHTTPClient struct{ bodies []string }

func (c *formHTTPClient) Do(r *http.Request) (*http.Response, error) {
	body := ""
	if r.Body != nil {
		b, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		body = string(b)
	}
	answer := `{}`
	switch {
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/evaluation-forms/"):
		answer = `{"EvaluationForm":{"EvaluationFormId":"` + testEvaluationFormID + `","EvaluationFormVersion":1,` +
			`"Locked":false,"Status":"DRAFT","Title":"example","Items":[]}}`
	case strings.HasSuffix(r.URL.Path, "/activate"):
		answer = `{"EvaluationFormId":"` + testEvaluationFormID + `","EvaluationFormArn":"arn","EvaluationFormVersion":1}`
	case strings.HasPrefix(r.URL.Path, "/evaluation-forms/"):
		c.bodies = append(c.bodies, body)
		answer = `{"EvaluationFormId":"` + testEvaluationFormID + `","EvaluationFormArn":"arn","EvaluationFormVersion":1}`
	}
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(answer)), Request: r}, nil
}

// optionScores lists the score each answer option in a request body has, in order: -1 for none
func optionScores(t *testing.T, body string) []int {
	t.Helper()
	var form struct {
		Items []struct {
			Section struct {
				Items []struct {
					Question struct {
						QuestionTypeProperties map[string]struct {
							Options []map[string]any
						}
					}
				}
			}
		}
	}
	if err := json.Unmarshal([]byte(body), &form); err != nil {
		t.Fatalf("request body %s: %v", body, err)
	}
	var out []int
	for _, item := range form.Items {
		for _, q := range item.Section.Items {
			for _, kind := range []string{"Numeric", "SingleSelect", "MultiSelect"} {
				for _, o := range q.Question.QuestionTypeProperties[kind].Options {
					score, ok := o["Score"].(float64)
					if !ok {
						score = -1
					}
					out = append(out, int(score))
				}
			}
		}
	}
	return out
}

// TestRestoreEvaluationFormZeroScores restores, through the SDK's own client, a scored form whose "No" answer scores
// 0, like Connect's "Agent Interaction Outcomes" form that Connect refused with "Answer options must define a score"
// (https://github.com/sethkor/connect-backup/issues/199): the SDK leaves a score of 0 out, and the restore puts it
// back, in place and with --create. An unscored form's options get no score, and a points-based one's none either.
func TestRestoreEvaluationFormZeroScores(t *testing.T) {
	for _, tt := range []struct {
		name    string
		scoring *types.EvaluationFormScoringStrategy
		create  string
		want    []int
	}{
		{name: "scored", want: []int{10, 10, 0}},
		{name: "scored, --create", create: "example-copy", want: []int{10, 10, 0}},
		{name: "unscored", scoring: &types.EvaluationFormScoringStrategy{Mode: types.EvaluationFormScoringModeQuestionOnly,
			Status: types.EvaluationFormScoringStatusDisabled}, want: []int{10, 10, -1}},
		{name: "points-based", scoring: &types.EvaluationFormScoringStrategy{Mode: types.EvaluationFormScoringModePointsBased,
			Status: types.EvaluationFormScoringStatusEnabled}, want: []int{10, 10, -1}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// The golden form scores its numeric option and its single-select "yes" 10, and its "no" 0
			source := copyBackupWith(t, EvaluationForms, testEvaluationFormID, func(f *types.EvaluationForm) {
				if tt.scoring != nil {
					f.ScoringStrategy = tt.scoring
				}
				f.Tags = nil
			})
			httpClient := &formHTTPClient{}
			svc := connect.New(connect.Options{
				Region:      "eu-west-1",
				Credentials: credentials.NewStaticCredentialsProvider("AKIDEXAMPLE", "SECRETEXAMPLE", ""),
				HTTPClient:  httpClient,
				Retryer:     aws.NopRetryer{},
			})
			cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: source, Element: EvaluationForms,
				NewName: tt.create, ConnectSvc: svc}
			if err := cr.Restore(context.Background()); err != nil {
				t.Fatal(err)
			}
			if len(httpClient.bodies) != 1 {
				t.Fatalf("%d creates or updates sent, want 1", len(httpClient.bodies))
			}
			got := optionScores(t, httpClient.bodies[0])
			if len(got) != len(tt.want) {
				t.Fatalf("options' scores %v, want %v", got, tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Errorf("options' scores %v, want %v (-1: none)", got, tt.want)
					break
				}
			}
		})
	}
}

// TestAddZeroScores checks the body rewrite on its own: options in a form's own items and in nested sections, of each
// question kind, get a score of 0 when they have no score or points; the rest of the body is kept, numbers as written
// and text unescaped
func TestAddZeroScores(t *testing.T) {
	in := `{"Title":"t","Items":[{"Question":{"QuestionTypeProperties":{"MultiSelect":{"Options":[{"RefId":"a"}]}}}},` +
		`{"Section":{"Weight":0.1234567890123,"Items":[{"Section":{"Items":[{"Question":{"QuestionTypeProperties":{` +
		`"SingleSelect":{` +
		`"Options":[{"RefId":"b","Score":5,"Text":"<a & b>"},{"RefId":"c","PointsConfiguration":{"PointValue":1}},{"RefId":"d"}],` +
		`"Automation":{"Options":[{"RuleCategory":{"Category":"x"}}]}}}}}]}}]}}]}`
	out, err := addZeroScores([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"Items":[{"Question":{"QuestionTypeProperties":{"MultiSelect":{"Options":[{"RefId":"a","Score":0}]}}}},` +
		`{"Section":{"Items":[{"Section":{"Items":[{"Question":{"QuestionTypeProperties":{"SingleSelect":{` +
		`"Automation":{"Options":[{"RuleCategory":{"Category":"x"}}]},"Options":[{"RefId":"b","Score":5,"Text":"<a & b>"},` +
		`{"PointsConfiguration":{"PointValue":1},"RefId":"c"},{"RefId":"d","Score":0}]}}}}]}}],"Weight":0.1234567890123}}],"Title":"t"}`
	if string(out) != want {
		t.Errorf("got:  %s\nwant: %s", out, want)
	}
	if _, err := addZeroScores([]byte("not json")); err == nil {
		t.Error("no error for a body that isn't JSON")
	}
}

// TestAddItemWeights checks a section or question with no weight gets a weight of 0 when another beside it has one,
// and that none is added where no sibling has one, to one excluded from scoring or to a text or date question
func TestAddItemWeights(t *testing.T) {
	for _, tt := range []struct{ name, in, want string }{
		{"sections", `{"Items":[{"Section":{"Weight":100}},{"Section":{}},{"Section":{"IsExcludedFromScoring":true}}]}`,
			`{"Items":[{"Section":{"Weight":100}},{"Section":{"Weight":0}},{"Section":{"IsExcludedFromScoring":true}}]}`},
		{"questions", `{"Items":[{"Section":{"Items":[{"Question":{"QuestionType":"NUMERIC","Weight":100}},` +
			`{"Question":{"QuestionType":"SINGLESELECT"}},{"Question":{"QuestionType":"TEXT"}},` +
			`{"Question":{"QuestionType":"DATETIME"}}]}}]}`,
			`{"Items":[{"Section":{"Items":[{"Question":{"QuestionType":"NUMERIC","Weight":100}},` +
				`{"Question":{"QuestionType":"SINGLESELECT","Weight":0}},{"Question":{"QuestionType":"TEXT"}},` +
				`{"Question":{"QuestionType":"DATETIME"}}]}}]}`},
		{"excluded question", `{"Items":[{"Question":{"QuestionType":"NUMERIC","Weight":100}},` +
			`{"Question":{"QuestionType":"NUMERIC","ScoringConfiguration":{"IsExcludedFromScoring":true}}}]}`,
			`{"Items":[{"Question":{"QuestionType":"NUMERIC","Weight":100}},` +
				`{"Question":{"QuestionType":"NUMERIC","ScoringConfiguration":{"IsExcludedFromScoring":true}}}]}`},
		{"none weighted", `{"Items":[{"Section":{"Items":[{"Question":{"QuestionType":"NUMERIC"}}]}},{"Section":{}}]}`,
			`{"Items":[{"Section":{"Items":[{"Question":{"QuestionType":"NUMERIC"}}]}},{"Section":{}}]}`},
	} {
		got, err := addZeroScores([]byte(tt.in))
		if err != nil {
			t.Fatalf("%s: %v", tt.name, err)
		}
		if string(got) != tt.want {
			t.Errorf("%s\ngot:  %s\nwant: %s", tt.name, got, tt.want)
		}
	}
}
