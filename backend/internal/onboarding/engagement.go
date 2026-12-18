package onboarding

// Stage 6: ongoing engagement. The working example is the daily study log.
//
// Every active student has one chain of jobs per IST day:
//
//	study_log_nudge (at study_nudge_at)        -> nudge the student if today has no log,
//	                                              and schedule tomorrow's check first
//	study_log_parent_nudge (+ delay)           -> still no log and missed >= N days: nudge the parent;
//	                                              missed = M (or a multiple of M): escalate
//	inactivity_escalation                      -> flag the student, tell the CRO with context
//
// Each step is a job row with a per-student, per-day idempotency key, so the
// ladder reuses everything onboarding already has: quiet hours, pause,
// retries, channel fallback, the outbox, and restart safety.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mukul98s/alcovia/backend/internal/jobs"
	"github.com/mukul98s/alcovia/backend/internal/settings"
)

var ErrNotActive = errors.New("study logs open once onboarding is complete")

const dateLayout = "2006-01-02"

type dayPayload struct {
	Date string `json:"date"` // IST calendar day this step is about
}

type inactivityPayload struct {
	Date       string `json:"date"`
	MissedDays int    `json:"missed_days"`
	LastLog    string `json:"last_log"`
}

func (s *Service) registerEngagement(w *jobs.Worker) {
	w.Register(jobs.KindStudyLogNudge, s.handleStudyNudge)
	w.Register(jobs.KindStudyLogParent, s.handleStudyParentNudge)
	w.Register(jobs.KindInactivityToCRO, s.handleInactivity)
}

// localDay returns midnight of t's calendar day in the settings timezone.
func localDay(t time.Time, set settings.Settings) time.Time {
	l := t.In(set.QuietHours.Location)
	return time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, l.Location())
}

func parseDay(date string, set settings.Settings) (time.Time, error) {
	return time.ParseInLocation(dateLayout, date, set.QuietHours.Location)
}

// daysBetween counts calendar days from a to b (both local midnights). It
// compares dates, not durations, so it is unaffected by DST anywhere.
func daysBetween(a, b time.Time) int {
	ua := time.Date(a.Year(), a.Month(), a.Day(), 0, 0, 0, 0, time.UTC)
	ub := time.Date(b.Year(), b.Month(), b.Day(), 0, 0, 0, 0, time.UTC)
	return int(ub.Sub(ua).Hours() / 24)
}

// scheduleStudyCheck enqueues the daily check for the first day after `after`
// whose nudge time is still in the future. Starting the day after activation
// means a student who finishes onboarding at 4 PM is not nagged at 5 PM.
func (s *Service) scheduleStudyCheck(ctx context.Context, q jobs.Querier, studentID string, after time.Time, set settings.Settings) error {
	now := s.Now()
	day := after.AddDate(0, 0, 1)
	at := day.Add(time.Duration(set.StudyNudgeMinute) * time.Minute)
	for !at.After(now) {
		day = day.AddDate(0, 0, 1)
		at = day.Add(time.Duration(set.StudyNudgeMinute) * time.Minute)
	}
	date := day.Format(dateLayout)
	_, err := jobs.Enqueue(ctx, q, jobs.EnqueueParams{
		Kind:           jobs.KindStudyLogNudge,
		StudentID:      &studentID,
		Payload:        dayPayload{Date: date},
		RunAt:          set.QuietHours.NextAllowed(at),
		IdempotencyKey: fmt.Sprintf("%s:%s:%s", jobs.KindStudyLogNudge, studentID, date),
	})
	return err
}

// startEngagement is called in the transaction that makes the student active.
func (s *Service) startEngagement(ctx context.Context, tx pgx.Tx, studentID string, now time.Time) error {
	set, err := settings.Load(ctx, tx)
	if err != nil {
		return err
	}
	return s.scheduleStudyCheck(ctx, tx, studentID, localDay(now, set), set)
}

func (s *Service) hasLog(ctx context.Context, studentID, date string) (bool, error) {
	var ok bool
	err := s.Pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM study_logs WHERE student_id = $1 AND log_date = $2)`,
		studentID, date).Scan(&ok)
	return ok, err
}

// missedDays is how many days in a row, ending on `day`, have no log. Counting
// starts after the later of the last log and the day the student became active.
func (s *Service) missedDays(ctx context.Context, studentID string, day time.Time, set settings.Settings) (int, string, error) {
	var lastLog *time.Time
	var activeAt *time.Time
	err := s.Pool.QueryRow(ctx, `
		SELECT (SELECT max(log_date) FROM study_logs WHERE student_id = $1 AND log_date <= $2),
		       (SELECT max(created_at) FROM stage_events WHERE student_id = $1 AND to_stage = $3)`,
		studentID, day.Format(dateLayout), StageActive).Scan(&lastLog, &activeAt)
	if err != nil {
		return 0, "", err
	}
	base := day.AddDate(0, 0, -1)
	if activeAt != nil {
		base = localDay(*activeAt, set)
	}
	last := "never"
	if lastLog != nil {
		l := time.Date(lastLog.Year(), lastLog.Month(), lastLog.Day(), 0, 0, 0, 0, set.QuietHours.Location)
		last = l.Format("2 Jan")
		if l.After(base) {
			base = l
		}
	}
	return daysBetween(base, day), last, nil
}

// Step 1, at study_nudge_at: chain tomorrow, then nudge the student if today
// has no log yet, and schedule the parent step.
func (s *Service) handleStudyNudge(ctx context.Context, job jobs.Job) error {
	var p dayPayload
	if err := json.Unmarshal(job.Payload, &p); err != nil || p.Date == "" {
		return jobs.Permanent(fmt.Errorf("bad payload: %s", job.Payload))
	}
	st, set, err := s.prepare(ctx, job)
	if err != nil {
		return err
	}
	if st.Stage != StageActive {
		return nil
	}
	day, err := parseDay(p.Date, set)
	if err != nil {
		return jobs.Permanent(err)
	}
	// Tomorrow is scheduled before anything is sent, so a crash or a failed
	// send today can never end the daily chain.
	if err := s.scheduleStudyCheck(ctx, s.Pool, st.ID, day, set); err != nil {
		return err
	}
	// A check for an earlier day (the student was paused through it) only
	// keeps the chain going: "you haven't logged today" would be wrong.
	if day.Before(localDay(s.Now(), set)) {
		return nil
	}
	logged, err := s.hasLog(ctx, st.ID, p.Date)
	if err != nil || logged {
		return err
	}

	var studentErr error
	if st.Phone != "" {
		vars := st.vars()
		vars["link"] = s.AppDownloadURL
		studentErr = s.send(ctx, job, st, set, st.student(), "study_log_nudge_student", vars)
		if studentErr != nil && !jobs.IsPermanent(studentErr) {
			return studentErr
		}
	}
	_, err = jobs.Enqueue(ctx, s.Pool, jobs.EnqueueParams{
		Kind:           jobs.KindStudyLogParent,
		StudentID:      &st.ID,
		Payload:        p,
		RunAt:          set.QuietHours.NextAllowed(s.Now().Add(set.ParentNudgeDelay)),
		IdempotencyKey: fmt.Sprintf("%s:%s:%s", jobs.KindStudyLogParent, st.ID, p.Date),
	})
	if err != nil {
		return err
	}
	return studentErr // permanent failure: shows as failed, the ladder goes on
}

// Step 2: still no log. Nudge the parent once the streak is long enough, and
// escalate to the CRO when it reaches the configured number of days.
func (s *Service) handleStudyParentNudge(ctx context.Context, job jobs.Job) error {
	var p dayPayload
	if err := json.Unmarshal(job.Payload, &p); err != nil || p.Date == "" {
		return jobs.Permanent(fmt.Errorf("bad payload: %s", job.Payload))
	}
	st, set, err := s.prepare(ctx, job)
	if err != nil {
		return err
	}
	if st.Stage != StageActive {
		return nil
	}
	logged, err := s.hasLog(ctx, st.ID, p.Date)
	if err != nil || logged {
		return err
	}
	day, err := parseDay(p.Date, set)
	if err != nil {
		return jobs.Permanent(err)
	}
	// Quiet hours can push this to the next morning; older than that is stale.
	if daysBetween(day, localDay(s.Now(), set)) > 1 {
		return nil
	}
	missed, lastLog, err := s.missedDays(ctx, st.ID, day, set)
	if err != nil {
		return err
	}

	var parentErr error
	if set.ParentNudgeAfterMissed > 0 && missed >= set.ParentNudgeAfterMissed {
		vars := st.vars()
		vars["missed_days"] = strconv.Itoa(missed)
		parentErr = s.send(ctx, job, st, set, st.parent(), "study_log_nudge_parent", vars)
		if parentErr != nil && !jobs.IsPermanent(parentErr) {
			return parentErr
		}
	}
	n := set.InactivityEscalateAfter
	if n > 0 && missed >= n && missed%n == 0 {
		_, err := jobs.Enqueue(ctx, s.Pool, jobs.EnqueueParams{
			Kind:           jobs.KindInactivityToCRO,
			StudentID:      &st.ID,
			Payload:        inactivityPayload{Date: p.Date, MissedDays: missed, LastLog: lastLog},
			RunAt:          s.Now(),
			IdempotencyKey: fmt.Sprintf("%s:%s:%s", jobs.KindInactivityToCRO, st.ID, p.Date),
		})
		if err != nil {
			return err
		}
	}
	return parentErr
}

// Step 3: flag the student and give the CRO what they need for the call.
func (s *Service) handleInactivity(ctx context.Context, job jobs.Job) error {
	var p inactivityPayload
	if err := json.Unmarshal(job.Payload, &p); err != nil {
		return jobs.Permanent(err)
	}
	st, set, err := s.prepare(ctx, job)
	if err != nil {
		return err
	}
	if st.Stage != StageActive {
		return nil
	}
	if logged, err := s.hasLog(ctx, st.ID, p.Date); err != nil || logged {
		return err
	}
	if _, err := s.Pool.Exec(ctx, `UPDATE students SET escalated = TRUE WHERE id = $1`, st.ID); err != nil {
		return err
	}
	if st.CROID == nil {
		return jobs.Permanent(errors.New("inactivity escalation needed but no CRO assigned"))
	}
	vars := st.vars()
	vars["missed_days"] = strconv.Itoa(p.MissedDays)
	vars["last_log"] = p.LastLog
	return s.send(ctx, job, st, set, st.cro(), "cro_inactivity", vars)
}

// --- Student-facing study log ---

type StudyLog struct {
	Date    string `json:"date"`
	Minutes int    `json:"minutes"`
	Note    string `json:"note"`
}

type StudyLogView struct {
	Today       string     `json:"today"`
	LoggedToday bool       `json:"logged_today"`
	Streak      int        `json:"streak"` // consecutive days with a log, ending today or yesterday
	Logs        []StudyLog `json:"logs"`   // newest first, last 14
}

// StudyLogs is shared by the app and the admin student page.
func (s *Service) StudyLogs(ctx context.Context, studentID string) (StudyLogView, error) {
	set, err := settings.Load(ctx, s.Pool)
	if err != nil {
		return StudyLogView{}, err
	}
	today := localDay(s.Now(), set)
	v := StudyLogView{Today: today.Format(dateLayout), Logs: []StudyLog{}}
	rows, err := s.Pool.Query(ctx, `
		SELECT log_date, minutes, note FROM study_logs
		WHERE student_id = $1 ORDER BY log_date DESC LIMIT 60`, studentID)
	if err != nil {
		return v, err
	}
	defer rows.Close()
	logged := map[string]bool{}
	for rows.Next() {
		var d time.Time
		var l StudyLog
		if err := rows.Scan(&d, &l.Minutes, &l.Note); err != nil {
			return v, err
		}
		l.Date = d.Format(dateLayout) // DATE column: already a calendar day
		logged[l.Date] = true
		if len(v.Logs) < 14 {
			v.Logs = append(v.Logs, l)
		}
	}
	if err := rows.Err(); err != nil {
		return v, err
	}
	v.LoggedToday = logged[v.Today]
	// Streak: today may still be open, so a run ending yesterday still counts.
	day := today
	if !v.LoggedToday {
		day = today.AddDate(0, 0, -1)
	}
	for logged[day.Format(dateLayout)] {
		v.Streak++
		day = day.AddDate(0, 0, -1)
	}
	return v, nil
}

// SubmitStudyLog records today's study (IST day). Submitting again the same day
// updates the entry. Logging clears an inactivity flag.
func (s *Service) SubmitStudyLog(ctx context.Context, studentID string, minutes int, note string) (StudyLogView, error) {
	note = strings.TrimSpace(note)
	if minutes < 1 || minutes > 1440 {
		return StudyLogView{}, fmt.Errorf("%w: minutes must be between 1 and 1440", ErrInvalidInput)
	}
	if len(note) > 500 {
		return StudyLogView{}, fmt.Errorf("%w: note is too long (max 500 characters)", ErrInvalidInput)
	}
	var stage string
	err := s.Pool.QueryRow(ctx, `SELECT stage FROM students WHERE id = $1`, studentID).Scan(&stage)
	if errors.Is(err, pgx.ErrNoRows) {
		return StudyLogView{}, ErrUnknownStudent
	}
	if err != nil {
		return StudyLogView{}, err
	}
	if stage != StageActive {
		return StudyLogView{}, ErrNotActive
	}
	set, err := settings.Load(ctx, s.Pool)
	if err != nil {
		return StudyLogView{}, err
	}
	now := s.Now()
	if _, err := s.Pool.Exec(ctx, `
		INSERT INTO study_logs (student_id, log_date, minutes, note, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $5)
		ON CONFLICT (student_id, log_date) DO UPDATE
		SET minutes = EXCLUDED.minutes, note = EXCLUDED.note, updated_at = EXCLUDED.updated_at`,
		studentID, localDay(now, set).Format(dateLayout), minutes, note, now); err != nil {
		return StudyLogView{}, err
	}
	if _, err := s.Pool.Exec(ctx,
		`UPDATE students SET escalated = FALSE WHERE id = $1 AND escalated`, studentID); err != nil {
		return StudyLogView{}, err
	}
	return s.StudyLogs(ctx, studentID)
}
