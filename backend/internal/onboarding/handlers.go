package onboarding

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/mukul98s/alcovia/backend/internal/jobs"
	"github.com/mukul98s/alcovia/backend/internal/notify"
	"github.com/mukul98s/alcovia/backend/internal/settings"
)

// Register wires this package's job handlers into the worker.
func (s *Service) Register(w *jobs.Worker) {
	w.Register(jobs.KindSendParentFormLink, s.handleParentFormLink)
	w.Register(jobs.KindNotifyCRONewStudent, s.handleCRONewStudent)
	w.Register(jobs.KindParentFormReminder, s.reminderHandler(s.formReminder()))
	w.Register(jobs.KindSendAppLink, s.handleAppLink)
	w.Register(jobs.KindAppInstallReminder, s.reminderHandler(s.appReminder()))
	w.Register(jobs.KindEscalateToCRO, s.handleEscalation)
	s.registerEngagement(w)
	w.Register(jobs.KindManualResend, s.handleManualResend)
}

type student struct {
	ID, Name, Phone                      string
	ParentName, ParentPhone, ParentEmail string
	Stage                                string
	Paused, Escalated                    bool
	CROID                                *string
	CROName, CROPhone, CROEmail          string
}

func (st student) parent() notify.Recipient {
	return notify.Recipient{Role: "parent", Phone: st.ParentPhone, Email: st.ParentEmail}
}

func (st student) student() notify.Recipient {
	return notify.Recipient{Role: "student", Phone: st.Phone}
}

func (st student) cro() notify.Recipient {
	return notify.Recipient{Role: "cro", Phone: st.CROPhone, Email: st.CROEmail}
}

func (st student) vars() map[string]string {
	return map[string]string{
		"student_name": st.Name,
		"parent_name":  st.ParentName,
		"parent_phone": st.ParentPhone,
		"parent_email": st.ParentEmail,
		"stage":        st.Stage,
	}
}

func (s *Service) loadStudent(ctx context.Context, id string) (student, error) {
	var st student
	err := s.Pool.QueryRow(ctx, `
		SELECT s.id, s.name, COALESCE(s.phone, ''), s.parent_name, COALESCE(s.parent_phone, ''),
		       COALESCE(s.parent_email, ''), s.stage, s.paused, s.escalated,
		       c.id, COALESCE(c.name, ''), COALESCE(c.phone, ''), COALESCE(c.email, '')
		FROM students s LEFT JOIN cros c ON c.id = s.cro_id
		WHERE s.id = $1`, id).Scan(
		&st.ID, &st.Name, &st.Phone, &st.ParentName, &st.ParentPhone,
		&st.ParentEmail, &st.Stage, &st.Paused, &st.Escalated,
		&st.CROID, &st.CROName, &st.CROPhone, &st.CROEmail)
	return st, err
}

// prepare loads the student and settings and applies the rules every
// notification job shares: paused students and quiet hours postpone the job
// (without using up a retry attempt).
func (s *Service) prepare(ctx context.Context, job jobs.Job) (student, settings.Settings, error) {
	if job.StudentID == nil {
		return student{}, settings.Settings{}, jobs.Permanent(errors.New("job has no student"))
	}
	st, err := s.loadStudent(ctx, *job.StudentID)
	if err != nil {
		return st, settings.Settings{}, err
	}
	set, err := settings.Load(ctx, s.Pool)
	if err != nil {
		return st, set, err
	}
	now := s.Now()
	if st.Paused {
		return st, set, jobs.RescheduleAt(set.QuietHours.NextAllowed(now.Add(set.ReminderInterval)))
	}
	if !set.QuietHours.IsAllowed(now) {
		return st, set, jobs.RescheduleAt(set.QuietHours.NextAllowed(now))
	}
	return st, set, nil
}

func (s *Service) send(ctx context.Context, job jobs.Job, st student, set settings.Settings,
	to notify.Recipient, template string, vars map[string]string) error {
	chs := make([]notify.Channel, len(set.PhoneChannels))
	for i, c := range set.PhoneChannels {
		chs[i] = notify.Channel(c)
	}
	return s.Dispatcher.Send(ctx, notify.SendRequest{
		JobKey: job.IdempotencyKey, JobID: job.ID, StudentID: st.ID,
		Recipient: to, TemplateKey: template, Vars: vars, PhoneChannels: chs,
	})
}

// firstTransient returns the first error that a retry could fix, if any.
// Sends that already succeeded are skipped on retry, so retrying is safe.
func firstTransient(errs ...error) error {
	for _, e := range errs {
		if e != nil && !jobs.IsPermanent(e) {
			return e
		}
	}
	return nil
}

// Stage 2: send the parent their onboarding link, then schedule reminder #1.
func (s *Service) handleParentFormLink(ctx context.Context, job jobs.Job) error {
	st, set, err := s.prepare(ctx, job)
	if err != nil {
		return err
	}
	if st.Stage != StageAwaitingParentForm {
		return nil // parent already moved on
	}
	link, err := s.issueLink(ctx, job, st.ID, set.LinkTTL)
	if err != nil {
		return err
	}
	vars := st.vars()
	vars["link"] = link
	if err := s.send(ctx, job, st, set, st.parent(), "parent_form_link", vars); err != nil {
		if jobs.IsPermanent(err) {
			// Parent cannot be reached on any channel: hand straight to the CRO.
			_ = s.scheduleEscalation(ctx, st.ID, StageAwaitingParentForm,
				"Onboarding link could not be delivered to the parent (invalid number / bounced email).", s.Now())
		}
		return err
	}
	return s.scheduleReminder(ctx, jobs.KindParentFormReminder, st.ID, 1, set)
}

// Stage 2: tell the assigned CRO a new student entered onboarding.
func (s *Service) handleCRONewStudent(ctx context.Context, job jobs.Job) error {
	st, set, err := s.prepare(ctx, job)
	if err != nil {
		return err
	}
	if st.CROID == nil {
		return jobs.Permanent(errors.New("no CRO assigned"))
	}
	return s.send(ctx, job, st, set, st.cro(), "cro_new_student", st.vars())
}

// Stage 4: send the app download link to the parent and, if we have their
// number, the student. Then schedule app-install reminder #1.
func (s *Service) handleAppLink(ctx context.Context, job jobs.Job) error {
	st, set, err := s.prepare(ctx, job)
	if err != nil {
		return err
	}
	if st.Stage != StageAwaitingFirstLogin {
		return nil // already logged in
	}
	vars := st.vars()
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
		_ = s.scheduleEscalation(ctx, st.ID, StageAwaitingFirstLogin,
			"App download link could not be delivered to the parent or student.", s.Now())
		return parentErr
	}
	return s.scheduleReminder(ctx, jobs.KindAppInstallReminder, st.ID, 1, set)
}

// reminderSpec describes one reminder loop: what stage it waits on, who gets
// what message, and what link to include. Stage 3 (parent form) and Stage 4
// (app install / first login) share the same loop and escalation rules.
type reminderSpec struct {
	Kind, Stage      string
	ParentTemplate   string
	StudentTemplate  string // empty: student not messaged
	CROTemplate      string
	EscalationReason string // %d is the number of reminders sent
	Link             func(ctx context.Context, job jobs.Job, st student, set settings.Settings) (string, error)
}

func (s *Service) formReminder() reminderSpec {
	return reminderSpec{
		Kind: jobs.KindParentFormReminder, Stage: StageAwaitingParentForm,
		ParentTemplate: "parent_form_reminder", CROTemplate: "cro_form_reminder",
		EscalationReason: "Parent has not completed the onboarding form after %d reminders.",
		Link: func(ctx context.Context, job jobs.Job, st student, set settings.Settings) (string, error) {
			return s.issueLink(ctx, job, st.ID, set.LinkTTL)
		},
	}
}

func (s *Service) appReminder() reminderSpec {
	return reminderSpec{
		Kind: jobs.KindAppInstallReminder, Stage: StageAwaitingFirstLogin,
		ParentTemplate: "app_install_reminder", StudentTemplate: "app_install_reminder_student",
		CROTemplate:      "cro_app_reminder",
		EscalationReason: "Student has not logged in to the app after %d reminders.",
		Link: func(context.Context, jobs.Job, student, settings.Settings) (string, error) {
			return s.AppDownloadURL, nil
		},
	}
}

type reminderPayload struct {
	N int `json:"n"`
}

// reminderHandler sends reminder #n to parent (and student), copies the CRO,
// then chains reminder #n+1, or escalates after the configured maximum.
// It stops by itself once the student leaves spec.Stage.
func (s *Service) reminderHandler(spec reminderSpec) jobs.Handler {
	return func(ctx context.Context, job jobs.Job) error {
		var p reminderPayload
		if err := json.Unmarshal(job.Payload, &p); err != nil || p.N < 1 {
			return jobs.Permanent(fmt.Errorf("bad reminder payload: %s", job.Payload))
		}
		st, set, err := s.prepare(ctx, job)
		if err != nil {
			return err
		}
		if st.Stage != spec.Stage {
			return nil // the student moved on; the loop ends here
		}

		link, err := spec.Link(ctx, job, st, set)
		if err != nil {
			return err
		}
		vars := st.vars()
		vars["link"] = link
		vars["n"] = strconv.Itoa(p.N)

		parentErr := s.send(ctx, job, st, set, st.parent(), spec.ParentTemplate, vars)
		var studentErr, croErr error
		if spec.StudentTemplate != "" && st.Phone != "" {
			studentErr = s.send(ctx, job, st, set, st.student(), spec.StudentTemplate, vars)
		}
		if st.CROID != nil {
			croErr = s.send(ctx, job, st, set, st.cro(), spec.CROTemplate, vars)
		}
		if err := firstTransient(parentErr, studentErr, croErr); err != nil {
			return err
		}
		if jobs.IsPermanent(parentErr) {
			_ = s.scheduleEscalation(ctx, st.ID, spec.Stage,
				"Reminder could not be delivered to the parent (invalid number / bounced email).", s.Now())
			return parentErr
		}

		if p.N < set.MaxReminders {
			return s.scheduleReminder(ctx, spec.Kind, st.ID, p.N+1, set)
		}
		return s.scheduleEscalation(ctx, st.ID, spec.Stage,
			fmt.Sprintf(spec.EscalationReason, p.N), s.Now().Add(set.ReminderInterval))
	}
}

type escalationPayload struct {
	Stage  string `json:"stage"`
	Reason string `json:"reason"`
}

// handleEscalation stops automated parent messages for that stage (the reminder
// chain already ended), flags the student and asks the CRO to call, with the
// context they need.
func (s *Service) handleEscalation(ctx context.Context, job jobs.Job) error {
	var p escalationPayload
	if err := json.Unmarshal(job.Payload, &p); err != nil {
		return jobs.Permanent(err)
	}
	st, set, err := s.prepare(ctx, job)
	if err != nil {
		return err
	}
	if st.Stage != p.Stage {
		return nil // student progressed in the meantime
	}
	if _, err := s.Pool.Exec(ctx, `UPDATE students SET escalated = TRUE WHERE id = $1`, st.ID); err != nil {
		return err
	}
	if st.CROID == nil {
		return jobs.Permanent(errors.New("escalation needed but no CRO assigned"))
	}
	vars := st.vars()
	vars["reason"] = p.Reason
	return s.send(ctx, job, st, set, st.cro(), "cro_escalation", vars)
}

// scheduleReminder enqueues reminder #n one interval from now, pushed out of
// quiet hours. Idempotent thanks to the per-kind, per-student, per-n key.
func (s *Service) scheduleReminder(ctx context.Context, kind, studentID string, n int, set settings.Settings) error {
	_, err := jobs.Enqueue(ctx, s.Pool, jobs.EnqueueParams{
		Kind:           kind,
		StudentID:      &studentID,
		Payload:        reminderPayload{N: n},
		RunAt:          set.QuietHours.NextAllowed(s.Now().Add(set.ReminderInterval)),
		IdempotencyKey: fmt.Sprintf("%s:%s:%d", kind, studentID, n),
	})
	return err
}

// scheduleEscalation enqueues at most one escalation per student per stage.
func (s *Service) scheduleEscalation(ctx context.Context, studentID, stage, reason string, at time.Time) error {
	_, err := jobs.Enqueue(ctx, s.Pool, jobs.EnqueueParams{
		Kind:           jobs.KindEscalateToCRO,
		StudentID:      &studentID,
		Payload:        escalationPayload{Stage: stage, Reason: reason},
		RunAt:          at,
		IdempotencyKey: "escalate:" + stage + ":" + studentID,
	})
	return err
}

// issueLink returns the onboarding URL for this job. The token is derived from
// the job key with an HMAC, so a retried job produces the same link instead of
// a new one. Only its SHA-256 hash is stored.
func (s *Service) issueLink(ctx context.Context, job jobs.Job, studentID string, ttl time.Duration) (string, error) {
	mac := hmac.New(sha256.New, s.TokenSecret)
	mac.Write([]byte("onboard:" + job.IdempotencyKey))
	raw := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	now := s.Now()
	_, err := s.Pool.Exec(ctx, `
		INSERT INTO onboarding_tokens (student_id, token_hash, expires_at, created_at)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (token_hash) DO NOTHING`,
		studentID, HashToken(raw), now.Add(ttl), now)
	return s.PublicBaseURL + "/onboard/" + raw, err
}

func HashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}
