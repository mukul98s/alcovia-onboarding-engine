package quiz

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// A small tree with the same shape as the seeded one.
const treeJSON = `[
  {"id": "exam_prep", "prompt": "Preparing for a competitive exam?", "kind": "single_choice",
   "options": [{"value": "yes", "label": "Yes"}, {"value": "no", "label": "No"}]},
  {"id": "exam_name", "prompt": "Which exam?", "kind": "single_choice", "show_if": {"exam_prep": "yes"},
   "options": [{"value": "jee", "label": "JEE"}, {"value": "neet", "label": "NEET"}]},
  {"id": "interests", "prompt": "Interests?", "kind": "multi_choice",
   "options": [{"value": "business", "label": "Business"}, {"value": "tech", "label": "Tech"}]},
  {"id": "business_idea", "prompt": "Have an idea?", "kind": "single_choice", "show_if": {"interests": ["business"]},
   "options": [{"value": "yes", "label": "Yes"}, {"value": "no", "label": "No"}]},
  {"id": "business_desc", "prompt": "Describe it", "kind": "text", "show_if": {"business_idea": "yes"}, "options": []},
  {"id": "mentor_focus", "prompt": "Mentor focus?", "kind": "single_choice",
   "options": [
     {"value": "exam_strategy", "label": "Exam strategy", "show_if": {"exam_prep": "yes"}},
     {"value": "launch", "label": "Launch my business", "show_if": {"interests": "business"}},
     {"value": "habits", "label": "Study habits"}]}
]`

func tree(t *testing.T) []Question {
	t.Helper()
	var qs []Question
	if err := json.Unmarshal([]byte(treeJSON), &qs); err != nil {
		t.Fatal(err)
	}
	if p := Validate(qs); len(p) > 0 {
		t.Fatalf("test tree invalid: %v", p)
	}
	return qs
}

func values(q Question) []string {
	var out []string
	for _, o := range q.Options {
		out = append(out, o.Value)
	}
	return out
}

// sequence answers questions in order using pick, returning the ids asked.
func sequence(qs []Question, pick func(Question) []string) ([]string, Answers) {
	a := Answers{}
	var asked []string
	for {
		q, ok := Next(qs, a)
		if !ok {
			return asked, a
		}
		asked = append(asked, q.ID)
		a[q.ID] = pick(q)
	}
}

func TestNotPreparingNeverSeesExamContent(t *testing.T) {
	qs := tree(t)
	var mentorOptions []string
	asked, _ := sequence(qs, func(q Question) []string {
		switch q.ID {
		case "exam_prep":
			return []string{"no"}
		case "interests":
			return []string{"tech"}
		case "mentor_focus":
			mentorOptions = values(q)
		}
		if q.Kind == Text {
			return []string{"text"}
		}
		return []string{q.Options[0].Value}
	})
	want := []string{"exam_prep", "interests", "mentor_focus"}
	if !slices.Equal(asked, want) {
		t.Fatalf("asked %v, want %v", asked, want)
	}
	if !slices.Equal(mentorOptions, []string{"habits"}) {
		t.Fatalf("mentor options %v, want only [habits]", mentorOptions)
	}
}

func TestExamAndBusinessPath(t *testing.T) {
	qs := tree(t)
	var mentorOptions []string
	asked, _ := sequence(qs, func(q Question) []string {
		switch q.ID {
		case "exam_prep", "business_idea":
			return []string{"yes"}
		case "interests":
			return []string{"tech", "business"} // multi-choice: any match counts
		case "business_desc":
			return []string{"A tutoring app"}
		case "mentor_focus":
			mentorOptions = values(q)
		}
		return []string{q.Options[0].Value}
	})
	want := []string{"exam_prep", "exam_name", "interests", "business_idea", "business_desc", "mentor_focus"}
	if !slices.Equal(asked, want) {
		t.Fatalf("asked %v, want %v", asked, want)
	}
	if !slices.Equal(mentorOptions, []string{"exam_strategy", "launch", "habits"}) {
		t.Fatalf("mentor options %v", mentorOptions)
	}
}

// Exhaustively walk every path through the tree and check that no question or
// option shown ever has a condition that the answers so far contradict.
func TestNoContradictionOnAnyPath(t *testing.T) {
	qs := tree(t)
	var walk func(a Answers, depth int)
	paths := 0
	walk = func(a Answers, depth int) {
		q, ok := Next(qs, a)
		if !ok {
			paths++
			return
		}
		if !q.ShowIf.Holds(a) {
			t.Fatalf("question %s shown although its condition fails for %v", q.ID, a)
		}
		for _, o := range q.Options {
			if !o.ShowIf.Holds(a) {
				t.Fatalf("option %s/%s shown although its condition fails for %v", q.ID, o.Value, a)
			}
		}
		choices := [][]string{{"free text"}}
		if q.Kind != Text {
			choices = nil
			for _, o := range q.Options {
				choices = append(choices, []string{o.Value})
			}
			if q.Kind == MultiChoice && len(q.Options) > 1 {
				choices = append(choices, values(q))
			}
		}
		for _, c := range choices {
			next := Answers{}
			for k, v := range a {
				next[k] = v
			}
			next[q.ID] = c
			walk(next, depth+1)
		}
	}
	walk(Answers{}, 0)
	if paths == 0 {
		t.Fatal("no paths walked")
	}
	t.Logf("checked %d complete paths", paths)
}

func TestParseAnswerRejectsHiddenOption(t *testing.T) {
	qs := tree(t)
	shown := Visible(qs[5], Answers{"exam_prep": {"no"}, "interests": {"tech"}})
	if _, err := ParseAnswer(shown, json.RawMessage(`"exam_strategy"`)); err == nil {
		t.Fatal("accepted an option that was not shown")
	}
	if v, err := ParseAnswer(shown, json.RawMessage(`"habits"`)); err != nil || v[0] != "habits" {
		t.Fatalf("rejected a visible option: %v", err)
	}
	multi := qs[2]
	if v, err := ParseAnswer(multi, json.RawMessage(`["tech","tech","business"]`)); err != nil || len(v) != 2 {
		t.Fatalf("multi-choice dedupe failed: %v %v", v, err)
	}
	if _, err := ParseAnswer(multi, json.RawMessage(`[]`)); err == nil {
		t.Fatal("accepted empty multi-choice")
	}
	if _, err := ParseAnswer(qs[4], json.RawMessage(`"   "`)); err == nil {
		t.Fatal("accepted blank text")
	}
}

func TestValidateCatchesBadTrees(t *testing.T) {
	cases := map[string]string{
		"forward reference": `[{"id":"a","prompt":"A","kind":"single_choice","show_if":{"b":"x"},
			"options":[{"value":"x","label":"X"},{"value":"y","label":"Y"}]},
			{"id":"b","prompt":"B","kind":"single_choice","options":[{"value":"x","label":"X"},{"value":"y","label":"Y"}]}]`,
		"unknown value": `[{"id":"a","prompt":"A","kind":"single_choice","options":[{"value":"x","label":"X"},{"value":"y","label":"Y"}]},
			{"id":"b","prompt":"B","kind":"text","show_if":{"a":"z"},"options":[]}]`,
		"depends on text": `[{"id":"a","prompt":"A","kind":"text","options":[]},
			{"id":"b","prompt":"B","kind":"text","show_if":{"a":"z"},"options":[]}]`,
		"duplicate id": `[{"id":"a","prompt":"A","kind":"text","options":[]},{"id":"a","prompt":"B","kind":"text","options":[]}]`,
		"one option":   `[{"id":"a","prompt":"A","kind":"single_choice","options":[{"value":"x","label":"X"}]}]`,
		"self option condition": `[{"id":"a","prompt":"A","kind":"single_choice",
			"options":[{"value":"x","label":"X","show_if":{"a":"x"}},{"value":"y","label":"Y"}]}]`,
	}
	for name, js := range cases {
		t.Run(name, func(t *testing.T) {
			var qs []Question
			if err := json.Unmarshal([]byte(js), &qs); err != nil {
				t.Fatal(err)
			}
			p := Validate(qs)
			if len(p) == 0 {
				t.Fatal("expected a validation problem")
			}
			t.Log(strings.Join(p, "; "))
		})
	}
}
