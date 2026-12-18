package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/mukul98s/alcovia/backend/internal/settings"
)

// --- Settings ---

type settingsResponse struct {
	Config    settings.Config `json:"config"`
	Warnings  []string        `json:"warnings"`
	UpdatedAt *time.Time      `json:"updated_at"`
}

func (s *Server) settingsState(r *http.Request) (settingsResponse, error) {
	c, err := settings.LoadConfig(r.Context(), s.Pool)
	if err != nil {
		return settingsResponse{}, err
	}
	var updated *time.Time
	if err := s.Pool.QueryRow(r.Context(), `SELECT max(updated_at) FROM settings`).Scan(&updated); err != nil {
		return settingsResponse{}, err
	}
	w := c.Warnings()
	if w == nil {
		w = []string{}
	}
	return settingsResponse{Config: c, Warnings: w, UpdatedAt: updated}, nil
}

func (s *Server) getSettings(w http.ResponseWriter, r *http.Request) {
	out, err := s.settingsState(r)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// saveSettings replaces the whole configuration in one transaction. It is
// validated as a whole, since some rules span fields (window start < end).
// Changes apply to the next job that runs; jobs already scheduled keep their time.
func (s *Server) saveSettings(w http.ResponseWriter, r *http.Request) {
	var c settings.Config
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if problems := c.Validate(); len(problems) > 0 {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": "the settings have problems", "problems": problems})
		return
	}
	tx, err := s.Pool.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer tx.Rollback(r.Context())
	if err := settings.Save(r.Context(), tx, c, s.Clock.Now()); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.Log.Info("settings updated")
	s.getSettings(w, r)
}

// --- Message templates ---

// templateInfo documents each template for the admin: who receives it, when,
// and which {{variables}} the code fills in. Saving a body that uses any other
// variable is rejected, so a typo can't send "{{studnet_name}}" to a parent.
type templateInfo struct {
	Audience string
	When     string
	Vars     []string
}

var baseVars = []string{"student_name", "parent_name", "parent_phone", "parent_email", "stage"}

var templateCatalog = map[string]templateInfo{
	"parent_form_link":             {"parent", "Stage 2: onboarding form link, right after enrollment", []string{"link"}},
	"cro_new_student":              {"cro", "Stage 2: a new student entered onboarding", nil},
	"parent_form_reminder":         {"parent", "Stage 3: form still not completed, every reminder interval", []string{"link", "n"}},
	"cro_form_reminder":            {"cro", "Stage 3: copy of each form reminder", []string{"link", "n"}},
	"app_download":                 {"parent", "Stage 4: app link after the form is submitted", []string{"link"}},
	"app_download_student":         {"student", "Stage 4: app link to the student's own number", []string{"link"}},
	"app_install_reminder":         {"parent", "Stage 4: student has not logged in yet", []string{"link", "n"}},
	"app_install_reminder_student": {"student", "Stage 4: student has not logged in yet", []string{"link", "n"}},
	"cro_app_reminder":             {"cro", "Stage 4: copy of each app reminder", []string{"link", "n"}},
	"cro_escalation":               {"cro", "Stage 3/4: reminders ran out, or the parent is unreachable", []string{"reason"}},
	"study_log_nudge_student":      {"student", "Stage 6: no study log today, at the daily nudge time", []string{"link"}},
	"study_log_nudge_parent":       {"parent", "Stage 6: still no log after the delay, once missed days reach the threshold", []string{"missed_days"}},
	"cro_inactivity":               {"cro", "Stage 6: missed days reached the escalation threshold", []string{"missed_days", "last_log"}},
}

var varPattern = regexp.MustCompile(`\{\{\s*([^{}]*?)\s*\}\}`)

type templateRow struct {
	Key       string    `json:"key"`
	Body      string    `json:"body"`
	Audience  string    `json:"audience"`
	When      string    `json:"when"`
	Vars      []string  `json:"vars"`
	UpdatedAt time.Time `json:"updated_at"`
}

func describe(key string) templateInfo {
	info, ok := templateCatalog[key]
	if !ok {
		info = templateInfo{Audience: "unknown", When: "Not used by the current code"}
	}
	info.Vars = append(slices.Clone(baseVars), info.Vars...)
	return info
}

// templateProblems lists variables in body that the code will not fill in.
func templateProblems(key, body string) []string {
	if len(body) == 0 {
		return []string{"The message can't be empty."}
	}
	if len(body) > 1000 {
		return []string{"The message is too long (max 1000 characters)."}
	}
	allowed := describe(key).Vars
	var p []string
	for _, m := range varPattern.FindAllStringSubmatch(body, -1) {
		if !slices.Contains(allowed, m[1]) {
			p = append(p, fmt.Sprintf("{{%s}} is not available in this message. Available: %v.", m[1], allowed))
		}
	}
	// Braces left after removing well-formed {{variables}} would reach the
	// recipient as literal text.
	if rest := varPattern.ReplaceAllString(body, ""); strings.Contains(rest, "{{") || strings.Contains(rest, "}}") {
		p = append(p, "There is an unmatched {{ or }}. Variables look like {{student_name}}.")
	}
	return p
}

func (s *Server) listTemplates(w http.ResponseWriter, r *http.Request) {
	rows, err := s.Pool.Query(r.Context(), `SELECT key, body, updated_at FROM message_templates ORDER BY key`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	out := []templateRow{}
	for rows.Next() {
		var t templateRow
		if err := rows.Scan(&t.Key, &t.Body, &t.UpdatedAt); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		info := describe(t.Key)
		t.Audience, t.When, t.Vars = info.Audience, info.When, info.Vars
		out = append(out, t)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) saveTemplate(w http.ResponseWriter, r *http.Request) {
	key := chi.URLParam(r, "key")
	var body struct {
		Body string `json:"body"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, `body must be {"body": "..."}`)
		return
	}
	if p := templateProblems(key, body.Body); len(p) > 0 {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": "the message has problems", "problems": p})
		return
	}
	var t templateRow
	err := s.Pool.QueryRow(r.Context(), `
		UPDATE message_templates SET body = $2, updated_at = $3 WHERE key = $1
		RETURNING key, body, updated_at`, key, body.Body, s.Clock.Now()).Scan(&t.Key, &t.Body, &t.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "no such template")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	info := describe(t.Key)
	t.Audience, t.When, t.Vars = info.Audience, info.When, info.Vars
	s.Log.Info("template updated", "key", key)
	writeJSON(w, http.StatusOK, t)
}
