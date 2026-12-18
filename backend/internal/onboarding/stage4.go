package onboarding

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

var (
	ErrTokenNotFound = errors.New("link not found")
	ErrTokenExpired  = errors.New("link expired")
	ErrNotRegistered = errors.New("this number is not registered with Alcovia")
	ErrNotReady      = errors.New("onboarding form not completed yet")
	ErrBadOTP        = errors.New("incorrect OTP")
)

// MockOTP is the one-time password the mock app accepts. A real build would
// send an OTP over SMS and verify it.
const MockOTP = "123456"

// FormView is what the parent form page may see: only this one student's
// name and the fields to pre-fill. No ids, no other students.
type FormView struct {
	Status       string     `json:"status"` // pending | completed
	StudentName  string     `json:"student_name"`
	ParentName   string     `json:"parent_name,omitempty"`
	StudentPhone string     `json:"student_phone,omitempty"`
	ExpiresAt    *time.Time `json:"expires_at,omitempty"`
}

func (s *Service) LookupForm(ctx context.Context, rawToken string) (FormView, error) {
	var v FormView
	var stage string
	var expiresAt time.Time
	err := s.Pool.QueryRow(ctx, `
		SELECT t.expires_at, st.name, st.parent_name, COALESCE(st.phone, ''), st.stage
		FROM onboarding_tokens t JOIN students st ON st.id = t.student_id
		WHERE t.token_hash = $1`, HashToken(rawToken)).Scan(
		&expiresAt, &v.StudentName, &v.ParentName, &v.StudentPhone, &stage)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, ErrTokenNotFound
	}
	if err != nil {
		return v, err
	}
	if stage != StageAwaitingParentForm {
		return FormView{Status: "completed", StudentName: v.StudentName}, nil
	}
	if !s.Now().Before(expiresAt) {
		return v, ErrTokenExpired
	}
	v.Status, v.ExpiresAt = "pending", &expiresAt
	return v, nil
}

type ParentForm struct {
	StudentPhone string `json:"student_phone"`
	Grade        string `json:"grade"`
	School       string `json:"school"`
	City         string `json:"city"`
	Goals        string `json:"goals"`
	Consent      bool   `json:"consent"`
}

type FormResult struct {
	AlreadyCompleted   bool       `json:"already_completed"`
	AppLinkScheduledAt *time.Time `json:"app_link_scheduled_at,omitempty"`
	StudentPhoneGiven  bool       `json:"student_phone_given"`
}

// CompleteParentForm records the parent's answers and moves the student to
// Stage 4 in one transaction: stage change, stop form reminders, schedule the
// app link. This endpoint *is* the "system is notified immediately" signal:
// the form is ours, so submission is a state change, not something to poll for.
// Submitting twice (double click, back button) is a no-op.
func (s *Service) CompleteParentForm(ctx context.Context, rawToken string, f ParentForm) (FormResult, error) {
	f.StudentPhone = NormalizePhone(f.StudentPhone)
	f.Grade, f.School, f.City, f.Goals = strings.TrimSpace(f.Grade), strings.TrimSpace(f.School),
		strings.TrimSpace(f.City), strings.TrimSpace(f.Goals)
	if f.Grade == "" || !f.Consent {
		return FormResult{}, fmt.Errorf("%w: grade and consent are required", ErrInvalidInput)
	}

	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return FormResult{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	now := s.Now()
	hash := HashToken(rawToken)

	var studentID string
	var expiresAt time.Time
	err = tx.QueryRow(ctx,
		`SELECT student_id, expires_at FROM onboarding_tokens WHERE token_hash = $1`, hash,
	).Scan(&studentID, &expiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return FormResult{}, ErrTokenNotFound
	}
	if err != nil {
		return FormResult{}, err
	}

	// Lock the student row so two concurrent submits serialize here.
	var stage string
	if err := tx.QueryRow(ctx,
		`SELECT stage FROM students WHERE id = $1 FOR UPDATE`, studentID).Scan(&stage); err != nil {
		return FormResult{}, err
	}
	if stage != StageAwaitingParentForm {
		return FormResult{AlreadyCompleted: true}, tx.Commit(ctx)
	}
	if !now.Before(expiresAt) {
		return FormResult{}, ErrTokenExpired
	}

	data, _ := json.Marshal(f)
	if _, err := tx.Exec(ctx, `
		INSERT INTO parent_forms (student_id, data, submitted_at) VALUES ($1, $2, $3)
		ON CONFLICT (student_id) DO NOTHING`, studentID, data, now); err != nil {
		return FormResult{}, err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE students
		SET stage = $2, stage_entered_at = $3, form_completed_at = $3, escalated = FALSE,
		    phone = COALESCE(NULLIF($4, ''), phone)
		WHERE id = $1`, studentID, StageAwaitingFirstLogin, now, f.StudentPhone); err != nil {
		return FormResult{}, err
	}
	if _, err := tx.Exec(ctx,
		`UPDATE onboarding_tokens SET used_at = $2 WHERE token_hash = $1`, hash, now); err != nil {
		return FormResult{}, err
	}
	if err := s.recordStage(ctx, tx, studentID, StageAwaitingParentForm, StageAwaitingFirstLogin,
		"parent submitted onboarding form", "parent", now); err != nil {
		return FormResult{}, err
	}
	if err := jobs.CancelPending(ctx, tx, studentID,
		jobs.KindSendParentFormLink, jobs.KindParentFormReminder, jobs.KindEscalateToCRO); err != nil {
		return FormResult{}, err
	}

	set, err := settings.Load(ctx, tx)
	if err != nil {
		return FormResult{}, err
	}
	runAt := set.QuietHours.NextAllowed(now)
	if _, err := jobs.Enqueue(ctx, tx, jobs.EnqueueParams{
		Kind: jobs.KindSendAppLink, StudentID: &studentID, RunAt: runAt,
		IdempotencyKey: "app_link:" + studentID,
	}); err != nil {
		return FormResult{}, err
	}

	var hasStudentPhone bool
	if err := tx.QueryRow(ctx, `SELECT phone IS NOT NULL FROM students WHERE id = $1`, studentID).
		Scan(&hasStudentPhone); err != nil {
		return FormResult{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return FormResult{}, err
	}
	s.Log.Info("parent form completed", "student", studentID, "app_link_at", runAt)
	return FormResult{AppLinkScheduledAt: &runAt, StudentPhoneGiven: hasStudentPhone}, nil
}

type LoginResult struct {
	StudentID  string `json:"student_id"`
	Name       string `json:"name"`
	Stage      string `json:"stage"`
	FirstLogin bool   `json:"first_login"`
	Token      string `json:"token"` // session for the app's next calls (the quiz)
}

// Login is the mock app's login (phone + OTP). The first successful login is
// how we know the app is installed and in use: Android gives no reliable
// "installed" signal to a server, so the app's first authenticated call is the
// event. It stamps first_login_at once, moves the student to the onboarding
// quiz and stops app-install reminders.
//
// A student can log in with their own number, or with the parent's number if
// no student number was given.
func (s *Service) Login(ctx context.Context, phone, otp string) (LoginResult, error) {
	phone = NormalizePhone(phone)
	if strings.TrimSpace(otp) != MockOTP {
		return LoginResult{}, ErrBadOTP
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return LoginResult{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	now := s.Now()

	var r LoginResult
	var firstLoginAt *time.Time
	err = tx.QueryRow(ctx, `
		SELECT id, name, stage, first_login_at FROM students
		WHERE phone = $1 OR (phone IS NULL AND parent_phone = $1)
		ORDER BY (phone = $1) DESC NULLS LAST, created_at DESC
		LIMIT 1
		FOR UPDATE`, phone).Scan(&r.StudentID, &r.Name, &r.Stage, &firstLoginAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, ErrNotRegistered
	}
	if err != nil {
		return r, err
	}
	if r.Stage == StageAwaitingParentForm {
		return r, ErrNotReady
	}

	if firstLoginAt == nil {
		r.FirstLogin = true
		if _, err := tx.Exec(ctx, `
			UPDATE students SET first_login_at = $2, stage = $3, stage_entered_at = $2, escalated = FALSE
			WHERE id = $1`, r.StudentID, now, StageOnboardingQuiz); err != nil {
			return r, err
		}
		if err := s.recordStage(ctx, tx, r.StudentID, r.Stage, StageOnboardingQuiz,
			"first login in app", "student", now); err != nil {
			return r, err
		}
		if err := jobs.CancelPending(ctx, tx, r.StudentID,
			jobs.KindSendAppLink, jobs.KindAppInstallReminder, jobs.KindEscalateToCRO); err != nil {
			return r, err
		}
		r.Stage = StageOnboardingQuiz
	}
	r.Token = s.SessionToken(r.StudentID)
	return r, tx.Commit(ctx)
}

func (s *Service) recordStage(ctx context.Context, tx pgx.Tx, studentID, from, to, reason, actor string, at time.Time) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO stage_events (student_id, from_stage, to_stage, reason, actor, created_at)
		VALUES ($1, $2, $3, $4, $5, $6)`, studentID, from, to, reason, actor, at)
	if err != nil {
		return err
	}
	// An escalation was about the stage the student just left.
	_, err = tx.Exec(ctx, `UPDATE students SET escalated = FALSE WHERE id = $1 AND escalated`, studentID)
	return err
}
