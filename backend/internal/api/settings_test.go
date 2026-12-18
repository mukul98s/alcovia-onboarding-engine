package api

import "testing"

func TestTemplateProblems(t *testing.T) {
	cases := []struct {
		key, body string
		problems  int
	}{
		{"cro_inactivity", "{{student_name}} missed {{missed_days}} days (last {{ last_log }})", 0},
		{"cro_inactivity", "{{studnet_name}} missed", 1},
		{"cro_new_student", "{{link}}", 1}, // link exists elsewhere, not in this message
		{"cro_inactivity", "{{mi Urgent: {{studnet_name}}ssed_days}}", 2},
		{"cro_inactivity", "Hi {{student_name}", 1},
		{"cro_inactivity", "", 1},
	}
	for _, c := range cases {
		if got := templateProblems(c.key, c.body); len(got) != c.problems {
			t.Errorf("%q: want %d problems, got %v", c.body, c.problems, got)
		}
	}
}
