package api

import (
	"errors"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

type studentRow struct {
	ID                 string     `json:"id"`
	Name               string     `json:"name"`
	ParentName         string     `json:"parent_name"`
	Stage              string     `json:"stage"`
	StageEnteredAt     time.Time  `json:"stage_entered_at"`
	TimeInStageSeconds int64      `json:"time_in_stage_seconds"`
	Paused             bool       `json:"paused"`
	Escalated          bool       `json:"escalated"`
	Source             string     `json:"source"`
	CROName            string     `json:"cro_name"`
	FailedSends        int        `json:"failed_sends"`
	NextActionAt       *time.Time `json:"next_action_at"`
	CreatedAt          time.Time  `json:"created_at"`
}

// listStudents is the pipeline view: every student, their stage and how long
// they have been in it (measured on the simulated clock).
func (s *Server) listStudents(w http.ResponseWriter, r *http.Request) {
	rows, err := s.Pool.Query(r.Context(), `
		SELECT s.id, s.name, s.parent_name, s.stage, s.stage_entered_at, s.paused, s.escalated,
		       s.source, COALESCE(c.name, ''),
		       (SELECT count(*) FROM notifications n WHERE n.student_id = s.id AND n.status = 'failed'),
		       (SELECT min(run_at) FROM jobs j WHERE j.student_id = s.id AND j.status = 'pending'),
		       s.created_at
		FROM students s LEFT JOIN cros c ON c.id = s.cro_id
		ORDER BY s.created_at DESC`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	now := s.Clock.Now()
	out := []studentRow{}
	for rows.Next() {
		var st studentRow
		if err := rows.Scan(&st.ID, &st.Name, &st.ParentName, &st.Stage, &st.StageEnteredAt,
			&st.Paused, &st.Escalated, &st.Source, &st.CROName, &st.FailedSends,
			&st.NextActionAt, &st.CreatedAt); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		st.TimeInStageSeconds = int64(now.Sub(st.StageEnteredAt) / time.Second)
		out = append(out, st)
	}
	writeJSON(w, http.StatusOK, out)
}

type notificationRow struct {
	ID               int64      `json:"id"`
	StudentID        *string    `json:"student_id"`
	StudentName      string     `json:"student_name"`
	RecipientRole    string     `json:"recipient_role"`
	Channel          string     `json:"channel"`
	ToAddress        string     `json:"to_address"`
	TemplateKey      string     `json:"template_key"`
	Body             string     `json:"body"`
	Status           string     `json:"status"`
	Error            *string    `json:"error"`
	PermanentFailure bool       `json:"permanent_failure"`
	Attempts         int        `json:"attempts"`
	CreatedAt        time.Time  `json:"created_at"`
	SentAt           *time.Time `json:"sent_at"`
}

const notificationSelect = `
	SELECT n.id, n.student_id, COALESCE(s.name, ''), n.recipient_role, n.channel, n.to_address,
	       n.template_key, n.body, n.status, n.error, n.permanent_failure, n.attempts,
	       n.created_at, n.sent_at
	FROM notifications n LEFT JOIN students s ON s.id = n.student_id`

func (s *Server) queryNotifications(r *http.Request, where string, args ...any) ([]notificationRow, error) {
	rows, err := s.Pool.Query(r.Context(), notificationSelect+" "+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []notificationRow{}
	for rows.Next() {
		var n notificationRow
		if err := rows.Scan(&n.ID, &n.StudentID, &n.StudentName, &n.RecipientRole, &n.Channel,
			&n.ToAddress, &n.TemplateKey, &n.Body, &n.Status, &n.Error, &n.PermanentFailure,
			&n.Attempts, &n.CreatedAt, &n.SentAt); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// outbox lists every message the system sent (or tried to), newest first.
func (s *Server) outbox(w http.ResponseWriter, r *http.Request) {
	out, err := s.queryNotifications(r, "ORDER BY n.id DESC LIMIT 300")
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, out)
}

type stageEventRow struct {
	FromStage *string   `json:"from_stage"`
	ToStage   string    `json:"to_stage"`
	Reason    string    `json:"reason"`
	Actor     string    `json:"actor"`
	CreatedAt time.Time `json:"created_at"`
}

type jobRow struct {
	ID        int64     `json:"id"`
	Kind      string    `json:"kind"`
	Status    string    `json:"status"`
	RunAt     time.Time `json:"run_at"`
	Attempts  int       `json:"attempts"`
	LastError *string   `json:"last_error"`
	Key       string    `json:"idempotency_key"`
}

// studentDetail returns everything about one student: contacts, stage
// history, notification history and scheduled/finished jobs.
func (s *Server) studentDetail(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	ctx := r.Context()

	var st struct {
		studentRow
		Phone        *string    `json:"phone"`
		ParentPhone  *string    `json:"parent_phone"`
		ParentEmail  *string    `json:"parent_email"`
		SourceRef    string     `json:"source_ref"`
		PausedAt     *time.Time `json:"paused_at"`
		PausedReason *string    `json:"paused_reason"`
	}
	err := s.Pool.QueryRow(ctx, `
		SELECT s.id, s.name, s.parent_name, s.stage, s.stage_entered_at, s.paused, s.escalated,
		       s.source, s.source_ref, COALESCE(c.name, ''), s.created_at,
		       s.phone, s.parent_phone, s.parent_email,
		       (SELECT count(*) FROM notifications n WHERE n.student_id = s.id AND n.status = 'failed'),
		       (SELECT min(run_at) FROM jobs j WHERE j.student_id = s.id AND j.status = 'pending'),
		       s.paused_at, s.paused_reason
		FROM students s LEFT JOIN cros c ON c.id = s.cro_id
		WHERE s.id::text = $1`, id).Scan(
		&st.ID, &st.Name, &st.ParentName, &st.Stage, &st.StageEnteredAt, &st.Paused, &st.Escalated,
		&st.Source, &st.SourceRef, &st.CROName, &st.CreatedAt,
		&st.Phone, &st.ParentPhone, &st.ParentEmail, &st.FailedSends, &st.NextActionAt,
		&st.PausedAt, &st.PausedReason)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "student not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	st.TimeInStageSeconds = int64(s.Clock.Now().Sub(st.StageEnteredAt) / time.Second)

	events := []stageEventRow{}
	rows, err := s.Pool.Query(ctx, `
		SELECT from_stage, to_stage, reason, actor, created_at
		FROM stage_events WHERE student_id = $1 ORDER BY id`, st.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	for rows.Next() {
		var e stageEventRow
		if err := rows.Scan(&e.FromStage, &e.ToStage, &e.Reason, &e.Actor, &e.CreatedAt); err != nil {
			rows.Close()
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		events = append(events, e)
	}
	rows.Close()

	jobList := []jobRow{}
	rows, err = s.Pool.Query(ctx, `
		SELECT id, kind, status, run_at, attempts, last_error, idempotency_key
		FROM jobs WHERE student_id = $1 ORDER BY run_at, id`, st.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	for rows.Next() {
		var j jobRow
		if err := rows.Scan(&j.ID, &j.Kind, &j.Status, &j.RunAt, &j.Attempts, &j.LastError, &j.Key); err != nil {
			rows.Close()
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		jobList = append(jobList, j)
	}
	rows.Close()

	notes, err := s.queryNotifications(r, "WHERE n.student_id = $1 ORDER BY n.id", st.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	answers, err := s.Onboarding.StudentAnswers(ctx, st.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	type actionRow struct {
		Action    string    `json:"action"`
		Detail    string    `json:"detail"`
		Actor     string    `json:"actor"`
		CreatedAt time.Time `json:"created_at"`
	}
	actions := []actionRow{}
	rows, err = s.Pool.Query(ctx, `
		SELECT action, detail, actor, created_at FROM admin_actions
		WHERE student_id = $1 ORDER BY id DESC`, st.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	for rows.Next() {
		var a actionRow
		if err := rows.Scan(&a.Action, &a.Detail, &a.Actor, &a.CreatedAt); err != nil {
			rows.Close()
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		actions = append(actions, a)
	}
	rows.Close()

	logs, err := s.Onboarding.StudyLogs(ctx, st.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"study_logs":    logs,
		"admin_actions": actions,
		"quiz_answers":  answers,
		"student":       st,
		"stage_events":  events,
		"jobs":          jobList,
		"notifications": notes,
	})
}

// resetDemo (demo only) wipes all students and their history and resets the
// clock, so a walkthrough can start from a clean slate. Config is kept.
func (s *Server) resetDemo(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if _, err := s.Pool.Exec(ctx, `
		TRUNCATE mock_provider_messages, admin_actions, study_logs, quiz_answers, parent_forms, notifications, jobs, onboarding_tokens, stage_events,
		         webhook_events, students RESTART IDENTITY`); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := s.Clock.Reset(ctx); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.clockState())
}
