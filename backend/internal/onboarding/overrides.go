package onboarding

// Admin overrides: pause / resume automation, resend the current step, and
// mark a student's issues resolved. Every action is written to admin_actions,
// so the student page shows who changed the normal flow and when.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mukul98s/alcovia/backend/internal/jobs"
	"github.com/mukul98s/alcovia/backend/internal/settings"
)

var ErrNothingToResend = errors.New("nothing to resend: the student is past the parent form and app install steps")

type ActionResult struct {
	Changed bool       `json:"changed"` // false: it was already in that state (repeat click)
	Message string     `json:"message"`
	SendAt  *time.Time `json:"send_at,omitempty"`
}

func (s *Service) logAction(ctx context.Context, q jobs.Querier, studentID, action, detail string) error {
	_, err := q.Exec(ctx, `
		INSERT INTO admin_actions (student_id, action, detail, created_at) VALUES ($1, $2, $3, $4)`,
		studentID, action, detail, s.Now())
	return err
}

// inTx runs fn in a transaction after checking the student exists.
func (s *Service) inTx(ctx context.Context, studentID string, fn func(pgx.Tx) (ActionResult, error)) (ActionResult, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return ActionResult{}, err
	}
	defer tx.Rollback(ctx)
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM students WHERE id::text = $1)`, studentID).Scan(&exists); err != nil {
		return ActionResult{}, err
	}
	if !exists {
		return ActionResult{}, ErrUnknownStudent
	}
	r, err := fn(tx)
	if err != nil {
		return r, err
	}
	return r, tx.Commit(ctx)
}

// Pause stops every automated message for this student. Their scheduled jobs
// stay in the queue (the worker skips them), so nothing is lost.
func (s *Service) Pause(ctx context.Context, studentID, reason string) (ActionResult, error) {
	reason = strings.TrimSpace(reason)
	return s.inTx(ctx, studentID, func(tx pgx.Tx) (ActionResult, error) {
		tag, err := tx.Exec(ctx, `
			UPDATE students SET paused = TRUE, paused_at = $2, paused_reason = NULLIF($3, '')
			WHERE id = $1 AND NOT paused`, studentID, s.Now(), reason)
		if err != nil || tag.RowsAffected() == 0 {
			return ActionResult{Message: "Already paused."}, err
		}
		return ActionResult{Changed: true, Message: "Automation paused. No messages will go out until you resume."},
			s.logAction(ctx, tx, studentID, "paused", reason)
	})
}

// Resume turns automation back on. Steps that fell due while paused run once,
// right away (or when the sending window opens); they are not sent repeatedly.
func (s *Service) Resume(ctx context.Context, studentID string) (ActionResult, error) {
	return s.inTx(ctx, studentID, func(tx pgx.Tx) (ActionResult, error) {
		var paused bool
		var pausedAt *time.Time
		if err := tx.QueryRow(ctx, `SELECT paused, paused_at FROM students WHERE id = $1 FOR UPDATE`,
			studentID).Scan(&paused, &pausedAt); err != nil {
			return ActionResult{}, err
		}
		if !paused {
			return ActionResult{Message: "Automation was not paused."}, nil
		}
		if _, err := tx.Exec(ctx, `
			UPDATE students SET paused = FALSE, paused_at = NULL, paused_reason = NULL WHERE id = $1`,
			studentID); err != nil {
			return ActionResult{}, err
		}
		var overdue int
		if err := tx.QueryRow(ctx, `
			SELECT count(*) FROM jobs WHERE student_id = $1 AND status = 'pending' AND run_at <= $2`,
			studentID, s.Now()).Scan(&overdue); err != nil {
			return ActionResult{}, err
		}
		detail := ""
		if pausedAt != nil {
			detail = "paused for " + s.Now().Sub(*pausedAt).Round(time.Minute).String()
		}
		msg := "Automation resumed."
		if overdue > 0 {
			msg += fmt.Sprintf(" %d step(s) that fell due while paused will run now (within the sending window).", overdue)
		}
		return ActionResult{Changed: true, Message: msg}, s.logAction(ctx, tx, studentID, "resumed", detail)
	})
}

type resendPayload struct {
	Stage string `json:"stage"`
}

// Resend sends the current step's link once more: the onboarding form link
// (a fresh link with a new expiry) or the app download link. It is an
// override, so it goes out even while automation is paused, but never in
// quiet hours. requestID makes a double click send one message, not two.
func (s *Service) Resend(ctx context.Context, studentID, requestID string) (ActionResult, error) {
	if requestID == "" {
		return ActionResult{}, fmt.Errorf("%w: request_id is required", ErrInvalidInput)
	}
	return s.inTx(ctx, studentID, func(tx pgx.Tx) (ActionResult, error) {
		var stage string
		if err := tx.QueryRow(ctx, `SELECT stage FROM students WHERE id = $1`, studentID).Scan(&stage); err != nil {
			return ActionResult{}, err
		}
		var what string
		switch stage {
		case StageAwaitingParentForm:
			what = "onboarding form link"
		case StageAwaitingFirstLogin:
			what = "app download link"
		default:
			return ActionResult{}, ErrNothingToResend
		}
		set, err := settings.Load(ctx, tx)
		if err != nil {
			return ActionResult{}, err
		}
		at := set.QuietHours.NextAllowed(s.Now())
		created, err := jobs.Enqueue(ctx, tx, jobs.EnqueueParams{
			Kind:           jobs.KindManualResend,
			StudentID:      &studentID,
			Payload:        resendPayload{Stage: stage},
			RunAt:          at,
			IdempotencyKey: fmt.Sprintf("%s:%s:%s", jobs.KindManualResend, studentID, requestID),
		})
		if err != nil {
			return ActionResult{}, err
		}
		if !created {
			return ActionResult{Message: "This resend was already requested.", SendAt: &at}, nil
		}
		msg := "Resending the " + what + " now."
		if at.After(s.Now()) {
			msg = "The " + what + " will be resent when the sending window opens."
		}
		return ActionResult{Changed: true, Message: msg, SendAt: &at},
			s.logAction(ctx, tx, studentID, "resend", what)
	})
}

// Resolve clears the escalation flag and hides the current issues from the
// needs-attention list. Anything that goes wrong afterwards shows up again.
func (s *Service) Resolve(ctx context.Context, studentID, note string) (ActionResult, error) {
	note = strings.TrimSpace(note)
	return s.inTx(ctx, studentID, func(tx pgx.Tx) (ActionResult, error) {
		if _, err := tx.Exec(ctx, `
			UPDATE students SET escalated = FALSE, attention_cleared_at = $2 WHERE id = $1`,
			studentID, s.Now()); err != nil {
			return ActionResult{}, err
		}
		return ActionResult{Changed: true, Message: "Marked as resolved."},
			s.logAction(ctx, tx, studentID, "resolved", note)
	})
}

func (s *Service) handleManualResend(ctx context.Context, job jobs.Job) error {
	var p resendPayload
	if err := json.Unmarshal(job.Payload, &p); err != nil || job.StudentID == nil {
		return jobs.Permanent(fmt.Errorf("bad payload: %s", job.Payload))
	}
	// Not prepare(): a resend is sent even while paused. Quiet hours still apply.
	st, err := s.loadStudent(ctx, *job.StudentID)
	if err != nil {
		return err
	}
	set, err := settings.Load(ctx, s.Pool)
	if err != nil {
		return err
	}
	if !set.QuietHours.IsAllowed(s.Now()) {
		return jobs.RescheduleAt(set.QuietHours.NextAllowed(s.Now()))
	}
	if st.Stage != p.Stage {
		return nil // the parent / student acted before it went out
	}
	vars := st.vars()
	switch p.Stage {
	case StageAwaitingParentForm:
		link, err := s.issueLink(ctx, job, st.ID, set.LinkTTL)
		if err != nil {
			return err
		}
		vars["link"] = link
		if err := s.send(ctx, job, st, set, st.parent(), "parent_form_link", vars); err != nil {
			return err
		}
		// If the original link never went out (e.g. every provider was down),
		// the reminder loop never started: start it now. A no-op otherwise.
		return s.scheduleReminder(ctx, jobs.KindParentFormReminder, st.ID, 1, set)
	case StageAwaitingFirstLogin:
		vars["link"] = s.AppDownloadURL
		parentErr := s.send(ctx, job, st, set, st.parent(), "app_download", vars)
		var studentErr error
		if st.Phone != "" {
			studentErr = s.send(ctx, job, st, set, st.student(), "app_download_student", vars)
		}
		if err := firstTransient(parentErr, studentErr); err != nil {
			return err
		}
		if parentErr != nil && (st.Phone == "" || studentErr != nil) {
			return parentErr
		}
		return s.scheduleReminder(ctx, jobs.KindAppInstallReminder, st.ID, 1, set)
	}
	return nil
}
