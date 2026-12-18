package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/mukul98s/alcovia/backend/internal/onboarding"
	"github.com/mukul98s/alcovia/backend/internal/settings"
)

// --- Manual overrides ---

type overrideBody struct {
	Reason    string `json:"reason"`
	Note      string `json:"note"`
	RequestID string `json:"request_id"`
}

func (s *Server) override(fn func(r *http.Request, id string, b overrideBody) (onboarding.ActionResult, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var b overrideBody
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
				writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
				return
			}
		}
		res, err := fn(r, chi.URLParam(r, "id"), b)
		switch {
		case errors.Is(err, onboarding.ErrUnknownStudent):
			writeError(w, http.StatusNotFound, "student not found")
		case errors.Is(err, onboarding.ErrNothingToResend):
			writeError(w, http.StatusConflict, err.Error())
		case errors.Is(err, onboarding.ErrInvalidInput):
			writeError(w, http.StatusBadRequest, err.Error())
		case err != nil:
			writeError(w, http.StatusInternalServerError, err.Error())
		default:
			// Run anything now due (a resend) so the outbox shows it at once;
			// the background worker would pick it up within seconds anyway.
			if _, err := s.Worker.RunDue(r.Context()); err != nil {
				s.Log.Error("run due jobs", "err", err)
			}
			writeJSON(w, http.StatusOK, res)
		}
	}
}

func (s *Server) pauseStudent() http.HandlerFunc {
	return s.override(func(r *http.Request, id string, b overrideBody) (onboarding.ActionResult, error) {
		return s.Onboarding.Pause(r.Context(), id, b.Reason)
	})
}

func (s *Server) resumeStudent() http.HandlerFunc {
	return s.override(func(r *http.Request, id string, _ overrideBody) (onboarding.ActionResult, error) {
		return s.Onboarding.Resume(r.Context(), id)
	})
}

func (s *Server) resendStep() http.HandlerFunc {
	return s.override(func(r *http.Request, id string, b overrideBody) (onboarding.ActionResult, error) {
		return s.Onboarding.Resend(r.Context(), id, b.RequestID)
	})
}

func (s *Server) resolveStudent() http.HandlerFunc {
	return s.override(func(r *http.Request, id string, b overrideBody) (onboarding.ActionResult, error) {
		return s.Onboarding.Resolve(r.Context(), id, b.Note)
	})
}

// --- Needs attention ---

type issue struct {
	Kind     string    `json:"kind"`     // escalated | invalid_contact | failed_step | stuck | paused
	Severity string    `json:"severity"` // high | medium | info
	Text     string    `json:"text"`
	At       time.Time `json:"at"`
}

type attentionRow struct {
	ID                 string  `json:"id"`
	Name               string  `json:"name"`
	ParentName         string  `json:"parent_name"`
	Stage              string  `json:"stage"`
	TimeInStageSeconds int64   `json:"time_in_stage_seconds"`
	CROName            string  `json:"cro_name"`
	Paused             bool    `json:"paused"`
	Escalated          bool    `json:"escalated"`
	CanResend          bool    `json:"can_resend"`
	Issues             []issue `json:"issues"`

	stageEnteredAt time.Time
	clearedAt      *time.Time
}

var severityRank = map[string]int{"high": 0, "medium": 1, "info": 2}

// attention lists every student an ops person should look at, with plain
// reasons. Issues from before the last "mark resolved" are left out.
func (s *Server) attention(w http.ResponseWriter, r *http.Request) {
	out, err := s.attentionRows(r)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) attentionRows(r *http.Request) ([]*attentionRow, error) {
	ctx := r.Context()
	now := s.Clock.Now()
	set, err := settings.Load(ctx, s.Pool)
	if err != nil {
		return nil, err
	}

	rows, err := s.Pool.Query(ctx, `
		SELECT s.id, s.name, s.parent_name, s.stage, s.stage_entered_at, s.paused, s.paused_at,
		       COALESCE(s.paused_reason, ''), s.escalated, s.attention_cleared_at, COALESCE(c.name, '')
		FROM students s LEFT JOIN cros c ON c.id = s.cro_id`)
	if err != nil {
		return nil, err
	}
	byID := map[string]*attentionRow{}
	var order []*attentionRow
	for rows.Next() {
		a := &attentionRow{Issues: []issue{}}
		var pausedAt *time.Time
		var pausedReason string
		if err := rows.Scan(&a.ID, &a.Name, &a.ParentName, &a.Stage, &a.stageEnteredAt, &a.Paused, &pausedAt,
			&pausedReason, &a.Escalated, &a.clearedAt, &a.CROName); err != nil {
			rows.Close()
			return nil, err
		}
		a.TimeInStageSeconds = int64(now.Sub(a.stageEnteredAt) / time.Second)
		a.CanResend = a.Stage == onboarding.StageAwaitingParentForm || a.Stage == onboarding.StageAwaitingFirstLogin
		if a.Paused {
			text := "Automation paused"
			if pausedReason != "" {
				text += ": " + pausedReason
			}
			at := a.stageEnteredAt
			if pausedAt != nil {
				at = *pausedAt
			}
			a.Issues = append(a.Issues, issue{"paused", "info", text, at})
		}
		// Stuck: no progress for too long, counted from entering the stage or
		// from the last "mark resolved", whichever is later.
		since := a.stageEnteredAt
		if a.clearedAt != nil && a.clearedAt.After(since) {
			since = *a.clearedAt
		}
		if a.Stage != onboarding.StageActive && now.Sub(since) >= set.StuckAfter {
			a.Issues = append(a.Issues, issue{"stuck", "medium",
				fmt.Sprintf("No progress for %s (threshold %d h)", roundHours(now.Sub(since)), int(set.StuckAfter.Hours())),
				since.Add(set.StuckAfter)})
		}
		byID[a.ID] = a
		order = append(order, a)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Latest escalation reason, for students still flagged.
	rows, err = s.Pool.Query(ctx, `
		SELECT DISTINCT ON (student_id) student_id::text, kind, payload, run_at
		FROM jobs WHERE status = 'done' AND kind IN ('escalate_to_cro', 'inactivity_escalation')
		ORDER BY student_id, run_at DESC`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id, kind string
		var payload []byte
		var at time.Time
		if err := rows.Scan(&id, &kind, &payload, &at); err != nil {
			rows.Close()
			return nil, err
		}
		a := byID[id]
		if a == nil || !a.Escalated {
			continue
		}
		var p struct {
			Reason     string `json:"reason"`
			MissedDays int    `json:"missed_days"`
			LastLog    string `json:"last_log"`
		}
		_ = json.Unmarshal(payload, &p)
		text := "Escalated to CRO: " + p.Reason
		if kind == "inactivity_escalation" {
			text = fmt.Sprintf("Escalated to CRO: no study log for %d days (last log: %s)", p.MissedDays, p.LastLog)
		}
		a.Issues = append(a.Issues, issue{"escalated", "high", text, at})
	}
	rows.Close()

	// Invalid numbers and bounced emails (permanent delivery failures).
	rows, err = s.Pool.Query(ctx, `
		SELECT DISTINCT ON (student_id, recipient_role, to_address)
		       student_id::text, recipient_role, channel, to_address, COALESCE(error, ''), created_at
		FROM notifications WHERE permanent_failure AND student_id IS NOT NULL
		ORDER BY student_id, recipient_role, to_address, created_at DESC`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id, role, channel, to, errText string
		var at time.Time
		if err := rows.Scan(&id, &role, &channel, &to, &errText, &at); err != nil {
			rows.Close()
			return nil, err
		}
		a := byID[id]
		if a == nil || before(at, a.clearedAt) {
			continue
		}
		what := "Invalid " + role + " number " + to
		if channel == "email" {
			what = "Bounced " + role + " email " + to
		}
		a.Issues = append(a.Issues, issue{"invalid_contact", "high", what, at})
	}
	rows.Close()

	// Automation steps that gave up after all retries. Failures caused only by
	// a bad number or email are already listed above as invalid contacts.
	rows, err = s.Pool.Query(ctx, `
		SELECT student_id::text, kind, COALESCE(last_error, ''), run_at, attempts
		FROM jobs j
		WHERE status = 'failed' AND student_id IS NOT NULL
		  AND NOT (EXISTS (SELECT 1 FROM notifications n WHERE n.job_id = j.id AND n.permanent_failure)
		           AND NOT EXISTS (SELECT 1 FROM notifications n WHERE n.job_id = j.id
		                           AND n.status = 'failed' AND NOT n.permanent_failure))
		ORDER BY run_at`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id, kind, errText string
		var at time.Time
		var attempts int
		if err := rows.Scan(&id, &kind, &errText, &at, &attempts); err != nil {
			rows.Close()
			return nil, err
		}
		a := byID[id]
		if a == nil || before(at, a.clearedAt) {
			continue
		}
		a.Issues = append(a.Issues, issue{"failed_step", "high",
			fmt.Sprintf("Step %q gave up after %d attempt(s): %s", kind, attempts, strings.ReplaceAll(errText, "\n", "; ")), at})
	}
	rows.Close()

	out := []*attentionRow{}
	for _, a := range order {
		if len(a.Issues) == 0 {
			continue
		}
		sort.SliceStable(a.Issues, func(i, j int) bool {
			return severityRank[a.Issues[i].Severity] < severityRank[a.Issues[j].Severity]
		})
		out = append(out, a)
	}
	// Most severe first, then the longest-waiting.
	sort.SliceStable(out, func(i, j int) bool {
		si, sj := severityRank[out[i].Issues[0].Severity], severityRank[out[j].Issues[0].Severity]
		if si != sj {
			return si < sj
		}
		return out[i].TimeInStageSeconds > out[j].TimeInStageSeconds
	})
	return out, nil
}

func before(t time.Time, cleared *time.Time) bool { return cleared != nil && !t.After(*cleared) }

func roundHours(d time.Duration) string {
	h := int(d.Hours())
	if h >= 48 {
		return fmt.Sprintf("%d days %d h", h/24, h%24)
	}
	return fmt.Sprintf("%d h", h)
}
