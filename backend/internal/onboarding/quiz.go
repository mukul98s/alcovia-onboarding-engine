package onboarding

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/mukul98s/alcovia/backend/internal/jobs"
	"github.com/mukul98s/alcovia/backend/internal/quiz"
)

var (
	ErrQuizNotOpen = errors.New("the onboarding quiz is not available at this stage")
	ErrOutOfOrder  = errors.New("that question is not the current one; reload to continue")
	// ErrUnknownStudent: the session points at a student that no longer exists
	// (e.g. demo data was reset). The app should log in again.
	ErrUnknownStudent = errors.New("please log in again")
)

// ValidationError lists every problem found in a question tree.
type ValidationError struct{ Problems []string }

func (e *ValidationError) Error() string { return strings.Join(e.Problems, "; ") }

type QuizState struct {
	Status   string         `json:"status"` // in_progress | completed
	Question *quiz.Question `json:"question,omitempty"`
	Answered int            `json:"answered"`
}

// Questions returns the active question tree in order.
func (s *Service) Questions(ctx context.Context) ([]quiz.Question, error) {
	return loadQuestions(ctx, s.Pool)
}

func loadQuestions(ctx context.Context, q jobs.Querier) ([]quiz.Question, error) {
	rows, err := q.Query(ctx,
		`SELECT id, prompt, kind, options, show_if FROM questions WHERE active ORDER BY position`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []quiz.Question{}
	for rows.Next() {
		var qq quiz.Question
		var opts, cond []byte
		if err := rows.Scan(&qq.ID, &qq.Prompt, &qq.Kind, &opts, &cond); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(opts, &qq.Options); err != nil {
			return nil, fmt.Errorf("question %s options: %w", qq.ID, err)
		}
		if err := json.Unmarshal(cond, &qq.ShowIf); err != nil {
			return nil, fmt.Errorf("question %s show_if: %w", qq.ID, err)
		}
		if qq.Options == nil {
			qq.Options = []quiz.Option{}
		}
		out = append(out, qq)
	}
	return out, rows.Err()
}

func loadAnswers(ctx context.Context, q jobs.Querier, studentID string) (quiz.Answers, error) {
	rows, err := q.Query(ctx, `SELECT question_id, answer FROM quiz_answers WHERE student_id = $1`, studentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	a := quiz.Answers{}
	for rows.Next() {
		var id string
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		var vals []string
		if err := json.Unmarshal(raw, &vals); err != nil {
			return nil, err
		}
		a[id] = vals
	}
	return a, rows.Err()
}

// QuizState returns the next question for a student, or "completed".
func (s *Service) QuizState(ctx context.Context, studentID string) (QuizState, error) {
	var stage string
	if err := s.Pool.QueryRow(ctx, `SELECT stage FROM students WHERE id = $1`, studentID).Scan(&stage); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return QuizState{}, ErrUnknownStudent
		}
		return QuizState{}, err
	}
	switch stage {
	case StageActive:
		return QuizState{Status: "completed"}, nil
	case StageOnboardingQuiz:
	default:
		return QuizState{}, ErrQuizNotOpen
	}
	qs, err := loadQuestions(ctx, s.Pool)
	if err != nil {
		return QuizState{}, err
	}
	a, err := loadAnswers(ctx, s.Pool, studentID)
	if err != nil {
		return QuizState{}, err
	}
	if next, ok := quiz.Next(qs, a); ok {
		return QuizState{Status: "in_progress", Question: &next, Answered: len(a)}, nil
	}
	// Nothing left (e.g. an admin removed the remaining questions): finish now.
	return s.AnswerQuiz(ctx, studentID, "", nil)
}

// AnswerQuiz records one answer and returns what to show next. It accepts an
// answer only for the question the decision model would ask now, checked
// against the options as shown, under a row lock, so concurrent or replayed
// submissions cannot record a contradicting answer. When nothing is left to ask
// the student becomes active in the same transaction.
func (s *Service) AnswerQuiz(ctx context.Context, studentID, questionID string, raw json.RawMessage) (QuizState, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return QuizState{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var stage string
	if err := tx.QueryRow(ctx, `SELECT stage FROM students WHERE id = $1 FOR UPDATE`, studentID).Scan(&stage); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return QuizState{}, ErrUnknownStudent
		}
		return QuizState{}, err
	}
	if stage == StageActive {
		return QuizState{Status: "completed"}, tx.Commit(ctx)
	}
	if stage != StageOnboardingQuiz {
		return QuizState{}, ErrQuizNotOpen
	}
	qs, err := loadQuestions(ctx, tx)
	if err != nil {
		return QuizState{}, err
	}
	a, err := loadAnswers(ctx, tx, studentID)
	if err != nil {
		return QuizState{}, err
	}

	next, ok := quiz.Next(qs, a)
	if questionID != "" {
		if _, already := a[questionID]; already {
			// Double tap / retried request: nothing to record, just return where we are.
		} else if !ok || next.ID != questionID {
			return QuizState{}, ErrOutOfOrder
		} else {
			vals, err := quiz.ParseAnswer(next, raw)
			if err != nil {
				return QuizState{}, fmt.Errorf("%w: %s", ErrInvalidInput, err)
			}
			enc, _ := json.Marshal(vals)
			if _, err := tx.Exec(ctx, `
				INSERT INTO quiz_answers (student_id, question_id, answer, created_at)
				VALUES ($1, $2, $3, $4) ON CONFLICT DO NOTHING`,
				studentID, questionID, enc, s.Now()); err != nil {
				return QuizState{}, err
			}
			a[questionID] = vals
			next, ok = quiz.Next(qs, a)
		}
	}

	state := QuizState{Status: "in_progress", Answered: len(a)}
	if ok {
		state.Question = &next
	} else {
		now := s.Now()
		if _, err := tx.Exec(ctx,
			`UPDATE students SET stage = $2, stage_entered_at = $3 WHERE id = $1`,
			studentID, StageActive, now); err != nil {
			return QuizState{}, err
		}
		if err := s.recordStage(ctx, tx, studentID, StageOnboardingQuiz, StageActive,
			"onboarding quiz completed", "student", now); err != nil {
			return QuizState{}, err
		}
		if err := s.startEngagement(ctx, tx, studentID, now); err != nil {
			return QuizState{}, err
		}
		state.Status = "completed"
		s.Log.Info("onboarding quiz completed", "student", studentID, "answers", len(a))
	}
	return state, tx.Commit(ctx)
}

// SaveQuestions replaces the active question tree. Questions left out are
// deactivated, not deleted, so past answers keep their meaning.
func (s *Service) SaveQuestions(ctx context.Context, qs []quiz.Question) error {
	for i := range qs {
		qs[i].ID = strings.TrimSpace(qs[i].ID)
		qs[i].Prompt = strings.TrimSpace(qs[i].Prompt)
		if qs[i].Options == nil {
			qs[i].Options = []quiz.Option{}
		}
	}
	if problems := quiz.Validate(qs); len(problems) > 0 {
		return &ValidationError{Problems: problems}
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	ids := make([]string, len(qs))
	for i, q := range qs {
		ids[i] = q.ID
		opts, _ := json.Marshal(q.Options)
		cond := []byte(`{}`)
		if len(q.ShowIf) > 0 {
			cond, _ = json.Marshal(q.ShowIf)
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO questions (id, position, prompt, kind, options, show_if, active)
			VALUES ($1, $2, $3, $4, $5, $6, TRUE)
			ON CONFLICT (id) DO UPDATE SET position = EXCLUDED.position, prompt = EXCLUDED.prompt,
			    kind = EXCLUDED.kind, options = EXCLUDED.options, show_if = EXCLUDED.show_if, active = TRUE`,
			q.ID, i+1, q.Prompt, q.Kind, opts, cond); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE questions SET active = FALSE WHERE NOT (id = ANY($1))`, ids); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// AnsweredQuestion is a quiz answer as shown in the admin panel.
type AnsweredQuestion struct {
	QuestionID string   `json:"question_id"`
	Prompt     string   `json:"prompt"`
	Answer     []string `json:"answer"`
}

// StudentAnswers returns a student's answers with prompts and option labels.
func (s *Service) StudentAnswers(ctx context.Context, studentID string) ([]AnsweredQuestion, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT q.id, q.prompt, q.kind, q.options, a.answer
		FROM quiz_answers a JOIN questions q ON q.id = a.question_id
		WHERE a.student_id = $1 ORDER BY a.created_at, q.position`, studentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AnsweredQuestion{}
	for rows.Next() {
		var q quiz.Question
		var opts, ans []byte
		if err := rows.Scan(&q.ID, &q.Prompt, &q.Kind, &opts, &ans); err != nil {
			return nil, err
		}
		var vals []string
		_ = json.Unmarshal(opts, &q.Options)
		_ = json.Unmarshal(ans, &vals)
		out = append(out, AnsweredQuestion{QuestionID: q.ID, Prompt: q.Prompt, Answer: quiz.Labels(q, vals)})
	}
	return out, rows.Err()
}

// SessionToken is the mock app's login session: the student id signed with an
// HMAC, so the app cannot act as another student by changing an id.
func (s *Service) SessionToken(studentID string) string {
	return studentID + "." + s.sign("session:"+studentID)
}

func (s *Service) VerifySession(token string) (string, bool) {
	i := strings.LastIndex(token, ".")
	if i <= 0 {
		return "", false
	}
	id, sig := token[:i], token[i+1:]
	return id, hmac.Equal([]byte(sig), []byte(s.sign("session:"+id)))
}

func (s *Service) sign(msg string) string {
	mac := hmac.New(sha256.New, s.TokenSecret)
	mac.Write([]byte(msg))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}
