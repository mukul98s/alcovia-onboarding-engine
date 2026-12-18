// Package quiz is the Stage 5 decision model: given the question tree and a
// student's answers so far, it decides which question comes next and which
// answer options to show.
//
// It is deliberately rule-based, not an LLM. The rule that matters most, never
// show a question or option that contradicts an earlier answer, must hold every
// time, be explainable to a parent, and be testable. Plain conditions give all
// three; a model can only make it likely.
//
// The model:
//   - Questions are ordered. Each may carry a show_if condition, and so may each
//     of its options.
//   - A condition maps earlier question ids to allowed answers:
//     {"exam_prep": ["yes"]} means "only if they answered yes to exam_prep".
//     Several keys must all hold (AND); several values for one key mean any of
//     them (OR). For multi-choice answers, picking any allowed value counts.
//   - The next question is the first unanswered one whose condition holds and
//     that still has at least one visible option.
//   - Conditions may only refer to EARLIER choice questions (Validate enforces
//     it), so the tree cannot loop and a hidden question can never be needed
//     to decide what comes before it.
//
// The package is pure (no database), so the rules are unit-tested directly.
package quiz

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

const (
	SingleChoice = "single_choice"
	MultiChoice  = "multi_choice"
	Text         = "text"

	MaxTextLen = 1000
)

// Condition maps an earlier question id to the answers that make it true.
type Condition map[string][]string

// UnmarshalJSON accepts {"q": "v"} as shorthand for {"q": ["v"]}.
func (c *Condition) UnmarshalJSON(b []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	out := Condition{}
	for k, v := range raw {
		var one string
		if err := json.Unmarshal(v, &one); err == nil {
			out[k] = []string{one}
			continue
		}
		var many []string
		if err := json.Unmarshal(v, &many); err != nil {
			return fmt.Errorf("condition on %q: want a string or a list of strings", k)
		}
		out[k] = many
	}
	*c = out
	return nil
}

type Option struct {
	Value  string    `json:"value"`
	Label  string    `json:"label"`
	ShowIf Condition `json:"show_if,omitempty"`
}

type Question struct {
	ID      string    `json:"id"`
	Prompt  string    `json:"prompt"`
	Kind    string    `json:"kind"`
	Options []Option  `json:"options"`
	ShowIf  Condition `json:"show_if,omitempty"`
}

// Answers maps question id to the chosen values (one for single choice, one or
// more for multi choice, the text itself for free text).
type Answers map[string][]string

// Holds reports whether every clause of the condition is met by the answers.
// A clause about a question that has not been answered is not met.
func (c Condition) Holds(a Answers) bool {
	for qid, allowed := range c {
		given, ok := a[qid]
		if !ok || !intersects(given, allowed) {
			return false
		}
	}
	return true
}

// Visible returns q with only the options whose conditions hold.
func Visible(q Question, a Answers) Question {
	if q.Kind == Text {
		return q
	}
	v := q
	v.Options = nil
	for _, o := range q.Options {
		if o.ShowIf.Holds(a) {
			v.Options = append(v.Options, o)
		}
	}
	return v
}

// Next returns the next question to ask (with only its visible options), or
// false when the quiz is complete.
func Next(qs []Question, a Answers) (Question, bool) {
	for _, q := range qs {
		if _, done := a[q.ID]; done {
			continue
		}
		if !q.ShowIf.Holds(a) {
			continue
		}
		v := Visible(q, a)
		if v.Kind != Text && len(v.Options) == 0 {
			continue // nothing consistent left to offer
		}
		return v, true
	}
	return Question{}, false
}

var ErrBadAnswer = errors.New("invalid answer")

// ParseAnswer checks a submitted answer against the question as it was shown
// (visible options only), so a hidden option can never be recorded.
func ParseAnswer(shown Question, raw json.RawMessage) ([]string, error) {
	switch shown.Kind {
	case SingleChoice:
		var v string
		if err := json.Unmarshal(raw, &v); err != nil || !hasOption(shown, v) {
			return nil, fmt.Errorf("%w: pick one of the options", ErrBadAnswer)
		}
		return []string{v}, nil
	case MultiChoice:
		var vs []string
		if err := json.Unmarshal(raw, &vs); err != nil || len(vs) == 0 {
			return nil, fmt.Errorf("%w: pick at least one option", ErrBadAnswer)
		}
		seen := map[string]bool{}
		var out []string
		for _, v := range vs {
			if !hasOption(shown, v) {
				return nil, fmt.Errorf("%w: %q is not an option", ErrBadAnswer, v)
			}
			if !seen[v] {
				seen[v] = true
				out = append(out, v)
			}
		}
		return out, nil
	case Text:
		var v string
		if err := json.Unmarshal(raw, &v); err != nil {
			return nil, fmt.Errorf("%w: expected text", ErrBadAnswer)
		}
		v = strings.TrimSpace(v)
		if v == "" || len(v) > MaxTextLen {
			return nil, fmt.Errorf("%w: answer must be 1-%d characters", ErrBadAnswer, MaxTextLen)
		}
		return []string{v}, nil
	}
	return nil, fmt.Errorf("%w: unknown question kind %q", ErrBadAnswer, shown.Kind)
}

var idRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)

// Validate checks a question tree before it is saved and returns every problem
// in plain language, so an ops person can fix the tree without an engineer.
func Validate(qs []Question) []string {
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	seen := map[string]Question{}

	for i, q := range qs {
		name := fmt.Sprintf("Question %d (%s)", i+1, q.ID)
		if !idRe.MatchString(q.ID) {
			add("%s: id must be lowercase letters, digits or _ and start with a letter", name)
		}
		if _, dup := seen[q.ID]; dup {
			add("%s: id is used twice", name)
		}
		if strings.TrimSpace(q.Prompt) == "" {
			add("%s: question text is empty", name)
		}
		switch q.Kind {
		case SingleChoice, MultiChoice:
			if len(q.Options) < 2 {
				add("%s: needs at least two options", name)
			}
			values := map[string]bool{}
			for _, o := range q.Options {
				if !idRe.MatchString(o.Value) {
					add("%s: option %q has an invalid value %q", name, o.Label, o.Value)
				}
				if values[o.Value] {
					add("%s: option value %q is used twice", name, o.Value)
				}
				values[o.Value] = true
				if strings.TrimSpace(o.Label) == "" {
					add("%s: an option has no label", name)
				}
			}
		case Text:
			if len(q.Options) > 0 {
				add("%s: free-text questions cannot have options", name)
			}
		default:
			add("%s: unknown type %q", name, q.Kind)
		}

		check := func(c Condition, where string) {
			for ref, vals := range c {
				prev, ok := seen[ref]
				switch {
				case !ok:
					add("%s%s: condition refers to %q, which must be an earlier question", name, where, ref)
				case prev.Kind == Text:
					add("%s%s: cannot depend on the free-text question %q", name, where, ref)
				case len(vals) == 0:
					add("%s%s: condition on %q lists no answers", name, where, ref)
				default:
					for _, v := range vals {
						if !hasOption(prev, v) {
							add("%s%s: %q is not an option of %q", name, where, v, ref)
						}
					}
				}
			}
		}
		check(q.ShowIf, "")
		for _, o := range q.Options {
			check(o.ShowIf, fmt.Sprintf(", option %q", o.Label))
		}
		seen[q.ID] = q
	}
	return problems
}

// Labels turns stored answer values into their option labels for display.
func Labels(q Question, vals []string) []string {
	if q.Kind == Text {
		return vals
	}
	out := make([]string, 0, len(vals))
	for _, v := range vals {
		label := v
		for _, o := range q.Options {
			if o.Value == v {
				label = o.Label
			}
		}
		out = append(out, label)
	}
	return out
}

func hasOption(q Question, v string) bool {
	for _, o := range q.Options {
		if o.Value == v {
			return true
		}
	}
	return false
}

func intersects(a, b []string) bool {
	for _, x := range a {
		for _, y := range b {
			if x == y {
				return true
			}
		}
	}
	return false
}
