// Package jobs is a durable, Postgres-backed job queue.
//
// Why a table instead of in-memory timers or Redis:
//   - restart-safe: a scheduled reminder is a row, so a crash loses nothing;
//   - idempotent: every job has a unique idempotency_key, so scheduling the same
//     reminder twice is a no-op;
//   - safe with several workers: jobs are claimed with FOR UPDATE SKIP LOCKED;
//   - one fewer piece of infrastructure to run.
package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Job kinds. Add one constant per kind of scheduled work.
const (
	KindSendParentFormLink  = "send_parent_form_link"
	KindNotifyCRONewStudent = "notify_cro_new_student"
	KindParentFormReminder  = "parent_form_reminder"
	KindSendAppLink         = "send_app_link"
	KindAppInstallReminder  = "app_install_reminder"
	KindEscalateToCRO       = "escalate_to_cro"
	// Stage 6: one chain per active student per IST day.
	KindStudyLogNudge   = "study_log_nudge"
	KindStudyLogParent  = "study_log_parent_nudge"
	KindInactivityToCRO = "inactivity_escalation"
	// Admin override: resend the current step's link once.
	KindManualResend = "manual_resend"
)

type Job struct {
	ID             int64
	Kind           string
	StudentID      *string
	Payload        json.RawMessage
	RunAt          time.Time
	Attempts       int
	MaxAttempts    int
	IdempotencyKey string
}

// Querier is satisfied by *pgxpool.Pool and pgx.Tx, so jobs can be enqueued
// inside the same transaction as the state change that causes them.
type Querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

type EnqueueParams struct {
	Kind           string
	StudentID      *string
	Payload        any
	RunAt          time.Time
	IdempotencyKey string
	MaxAttempts    int // 0 means default (10: with backoff, about 4 hours of retrying)
}

// Enqueue schedules a job. If a job with the same idempotency key already
// exists it does nothing and returns created=false.
func Enqueue(ctx context.Context, q Querier, p EnqueueParams) (created bool, err error) {
	payload, err := json.Marshal(p.Payload)
	if err != nil {
		return false, err
	}
	if p.Payload == nil {
		payload = []byte(`{}`)
	}
	maxAttempts := p.MaxAttempts
	if maxAttempts == 0 {
		maxAttempts = 10
	}
	tag, err := q.Exec(ctx, `
		INSERT INTO jobs (kind, student_id, payload, run_at, idempotency_key, max_attempts)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (idempotency_key) DO NOTHING`,
		p.Kind, p.StudentID, payload, p.RunAt, p.IdempotencyKey, maxAttempts)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// RescheduleError tells the worker to run the job again at At without counting
// an attempt. Used for quiet hours ("not now, at 8 AM") and paused students.
type RescheduleError struct{ At time.Time }

func (e *RescheduleError) Error() string { return "rescheduled to " + e.At.Format(time.RFC3339) }

func RescheduleAt(t time.Time) error { return &RescheduleError{At: t} }

// PermanentError tells the worker that retrying cannot help (e.g. every channel
// has an invalid address). The job is marked failed at once and shows up in
// the admin "needs attention" list.
type PermanentError struct{ Err error }

func (e *PermanentError) Error() string { return e.Err.Error() }
func (e *PermanentError) Unwrap() error { return e.Err }

func Permanent(err error) error {
	if err == nil || IsPermanent(err) {
		return err
	}
	return &PermanentError{Err: err}
}

func IsPermanent(err error) bool {
	var p *PermanentError
	return errors.As(err, &p)
}

// CancelPending cancels a student's pending jobs of the given kinds, e.g. stop
// form reminders once the parent submits the form.
func CancelPending(ctx context.Context, q Querier, studentID string, kinds ...string) error {
	_, err := q.Exec(ctx, `
		UPDATE jobs SET status = 'cancelled', updated_at = now()
		WHERE student_id = $1 AND status = 'pending' AND kind = ANY($2)`,
		studentID, kinds)
	return err
}
