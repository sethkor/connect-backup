package connect_backup

import (
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// A scored evaluation form's answer options each need a score, and Connect refuses the form ("Answer options must
// define a score") when one has none. A score of 0 is a score, but the SDK's option types hold it as a plain int32
// and leave a zero out of the request, so a form with an option scored 0 (a "No" answer, typically) can't be written
// back as it was described. sendZeroScores puts the zeros back into the request body: the score of every answer
// option the body has none for, in a form whose scoring is enabled and not points-based (where options carry a
// PointsConfiguration instead). The integration tests check that Connect takes them in both other modes, QUESTION_ONLY
// and SECTION_ONLY. https://github.com/sethkor/connect-backup/issues/199
//
// A section's or question's weight of 0 is left out the same way, and is put back where it can only be a 0: on one
// whose siblings (the sections, or questions, beside it) have weights, but for one excluded from scoring and a text
// or date question, which has no score to weigh. The API reference gives Weight as optional, with no range: the
// integration tests check that Connect takes a 0, but whether it tells one from a missing weight isn't known.

// scoresOptions reports whether the answer options of a form with scoring strategy s need a score each
func scoresOptions(s *types.EvaluationFormScoringStrategy) bool {
	return s != nil && s.Status == types.EvaluationFormScoringStatusEnabled &&
		s.Mode != types.EvaluationFormScoringModePointsBased
}

// sendZeroScores is a request option for CreateEvaluationForm and UpdateEvaluationForm: it adds "Score": 0 to every
// answer option the request's body has no score for, and "Weight": 0 to every item that needs one. Use it only for a
// form scoresOptions is true for.
func sendZeroScores(o *connect.Options) { editBody(o, "connectBackupZeroScores", addZeroScores) }

// addZeroScores adds "Score": 0 to each answer option in body, an evaluation form request's JSON, that has no
// score or points: the options of every single-select, multi-select and numeric question in its items, sections
// included; and "Weight": 0 to each section and question with none whose siblings have one (addItemWeights)
func addZeroScores(body []byte) ([]byte, error) {
	return editJSON(body, func(form map[string]any) { addItemScores(form["Items"]) })
}

// addItemScores is addZeroScores for items, a form's or a section's items
func addItemScores(items any) {
	list, _ := items.([]any)
	addItemWeights(list, "Section")
	addItemWeights(list, "Question")
	for _, item := range list {
		m, _ := item.(map[string]any)
		if section, ok := m["Section"].(map[string]any); ok {
			addItemScores(section["Items"])
		}
		question, _ := m["Question"].(map[string]any)
		props, _ := question["QuestionTypeProperties"].(map[string]any)
		for _, kind := range []string{"SingleSelect", "MultiSelect", "Numeric"} {
			p, _ := props[kind].(map[string]any)
			options, _ := p["Options"].([]any)
			for _, o := range options {
				option, ok := o.(map[string]any)
				if !ok {
					continue
				}
				_, scored := option["Score"]
				_, points := option["PointsConfiguration"]
				if !scored && !points {
					option["Score"] = 0
				}
			}
		}
	}
}

// addItemWeights adds "Weight": 0 to the items of kind ("Section" or "Question") in list that have no weight, when
// another of that kind in list has one: one excluded from scoring, or a question with no score, is left alone
func addItemWeights(list []any, kind string) {
	var unweighted []map[string]any
	weighted := false
	for _, item := range list {
		m, _ := item.(map[string]any)
		v, ok := m[kind].(map[string]any)
		if !ok {
			continue
		}
		if _, ok := v["Weight"]; ok {
			weighted = true
			continue
		}
		scoring, _ := v["ScoringConfiguration"].(map[string]any) // a question's
		if v["IsExcludedFromScoring"] == true || scoring["IsExcludedFromScoring"] == true || v["QuestionType"] == string(types.EvaluationFormQuestionTypeText) ||
			v["QuestionType"] == string(types.EvaluationFormQuestionTypeDatetime) {
			continue
		}
		unweighted = append(unweighted, v)
	}
	if weighted {
		for _, v := range unweighted {
			v["Weight"] = 0
		}
	}
}
