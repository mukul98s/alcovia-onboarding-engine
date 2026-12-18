// Package onboarding owns the student pipeline: enrollment (Stage 1), the
// parent onboarding link and CRO notification (Stage 2), and reminders with
// escalation (Stage 3).
package onboarding

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mukul98s/alcovia/backend/internal/jobs"
	"github.com/mukul98s/alcovia/backend/internal/notify"
	"github.com/mukul98s/alcovia/backend/internal/settings"
)

// Pipeline stages. students.stage only ever changes together with a stage_events row.
const (
	StageAwaitingParentForm = "awaiting_parent_form"
	StageAwaitingFirstLogin = "awaiting_first_login"
	StageOnboardingQuiz     = "onboarding_quiz"
	StageActive             = "active"
)

type Service struct {
	Pool           *pgxpool.Pool
	Now            func() time.Time
	Dispatcher     *notify.Dispatcher
	PublicBaseURL  string
	AppDownloadURL string
	TokenSecret    []byte
	Log            *slog.Logger
}

var ErrInvalidInput = errors.New("invalid input")

type EnrollInput struct {
	Source       string `json:"-"` // payment | trial
	SourceRef    string `json:"-"` // gateway payment id, or the admin request id
	Actor        string `json:"-"`
	StudentName  string `json:"student_name"`
	StudentPhone string `json:"student_phone"`
	ParentName   string `json:"parent_name"`
	ParentPhone  string `json:"parent_phone"`
	ParentEmail  string `json:"parent_email"`
	CROID        string `json:"cro_id"` // optional; otherwise the least-loaded CRO
}

type EnrollResult struct {
	StudentID string `json:"student_id"`
	Created   bool   `json:"created"`
}

func (in *EnrollInput) normalize() error {
	in.StudentName = strings.TrimSpace(in.StudentName)
	in.ParentName = strings.TrimSpace(in.ParentName)
	in.ParentEmail = strings.ToLower(strings.TrimSpace(in.ParentEmail))
	in.StudentPhone = NormalizePhone(in.StudentPhone)
	in.ParentPhone = NormalizePhone(in.ParentPhone)
	in.CROID = strings.TrimSpace(in.CROID)

	switch {
	case in.SourceRef == "":
		return fmt.Errorf("%w: missing source reference", ErrInvalidInput)
	case in.StudentName == "" || in.ParentName == "":
		return fmt.Errorf("%w: student_name and parent_name are required", ErrInvalidInput)
	case in.ParentPhone == "" && in.ParentEmail == "":
		return fmt.Errorf("%w: parent_phone or parent_email is required", ErrInvalidInput)
	}
	return nil
}

// NormalizePhone strips formatting and assumes India (+91) for bare 10-digit
// numbers. It does not reject bad numbers: those are recorded as invalid when
// a send fails and listed under "needs attention".
func NormalizePhone(p string) string {
	p = strings.NewReplacer(" ", "", "-", "", "(", "", ")", "").Replace(strings.TrimSpace(p))
	if len(p) == 10 && !strings.HasPrefix(p, "+") {
		return "+91" + p
	}
	return p
}

// Enroll is the single entry point for both triggers (payment and trial). It
// creates the student and schedules Stage 2 in one transaction. Calling it
// again with the same (source, source_ref) returns the existing student and
// schedules nothing, which is what makes duplicate webhooks and double clicks safe.
func (s *Service) Enroll(ctx context.Context, in EnrollInput) (EnrollResult, error) {
	if err := in.normalize(); err != nil {
		return EnrollResult{}, err
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return EnrollResult{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	now := s.Now()

	var croID *string
	if in.CROID != "" {
		croID = &in.CROID
	} else {
		var id string
		err := tx.QueryRow(ctx, `
			SELECT c.id FROM cros c
			LEFT JOIN students st ON st.cro_id = c.id AND st.stage <> $1
			GROUP BY c.id, c.name
			ORDER BY count(st.id), c.name
			LIMIT 1`, StageActive).Scan(&id)
		switch {
		case err == nil:
			croID = &id
		case !errors.Is(err, pgx.ErrNoRows):
			return EnrollResult{}, err
		}
	}

	var studentID string
	err = tx.QueryRow(ctx, `
		INSERT INTO students (name, phone, parent_name, parent_phone, parent_email, cro_id,
		                      stage, stage_entered_at, source, source_ref, created_at)
		VALUES ($1, NULLIF($2, ''), $3, NULLIF($4, ''), NULLIF($5, ''), $6, $7, $8, $9, $10, $8)
		ON CONFLICT (source, source_ref) DO NOTHING
		RETURNING id`,
		in.StudentName, in.StudentPhone, in.ParentName, in.ParentPhone, in.ParentEmail, croID,
		StageAwaitingParentForm, now, in.Source, in.SourceRef).Scan(&studentID)
	if errors.Is(err, pgx.ErrNoRows) {
		// Already enrolled by an earlier delivery of the same event.
		if err := tx.QueryRow(ctx,
			`SELECT id FROM students WHERE source = $1 AND source_ref = $2`,
			in.Source, in.SourceRef).Scan(&studentID); err != nil {
			return EnrollResult{}, err
		}
		return EnrollResult{StudentID: studentID, Created: false}, tx.Commit(ctx)
	}
	if err != nil {
		return EnrollResult{}, err
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO stage_events (student_id, from_stage, to_stage, reason, actor, created_at)
		VALUES ($1, NULL, $2, $3, $4, $5)`,
		studentID, StageAwaitingParentForm, "enrolled via "+in.Source, in.Actor, now); err != nil {
		return EnrollResult{}, err
	}

	set, err := settings.Load(ctx, tx)
	if err != nil {
		return EnrollResult{}, err
	}
	// Respect quiet hours from the very first message: a payment at 11 PM gets its link at 8 AM.
	runAt := set.QuietHours.NextAllowed(now)
	for _, j := range []jobs.EnqueueParams{
		{Kind: jobs.KindSendParentFormLink, IdempotencyKey: "parent_form_link:" + studentID},
		{Kind: jobs.KindNotifyCRONewStudent, IdempotencyKey: "cro_new_student:" + studentID},
	} {
		j.StudentID, j.RunAt = &studentID, runAt
		if _, err := jobs.Enqueue(ctx, tx, j); err != nil {
			return EnrollResult{}, err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return EnrollResult{}, err
	}
	s.Log.Info("student enrolled", "student", studentID, "source", in.Source, "first_send_at", runAt)
	return EnrollResult{StudentID: studentID, Created: true}, nil
}
