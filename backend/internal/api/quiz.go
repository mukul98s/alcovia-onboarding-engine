package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/mukul98s/alcovia/backend/internal/onboarding"
	"github.com/mukul98s/alcovia/backend/internal/quiz"
)

type ctxKey string

const studentKey ctxKey = "student"

// requireStudent checks the mock app's session token ("Authorization: Bearer ...").
func (s *Server) requireStudent(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		id, ok := s.Onboarding.VerifySession(tok)
		if !ok {
			writeError(w, http.StatusUnauthorized, "please log in again")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), studentKey, id)))
	})
}

func studentID(r *http.Request) string { return r.Context().Value(studentKey).(string) }

func (s *Server) getQuiz(w http.ResponseWriter, r *http.Request) {
	st, err := s.Onboarding.QuizState(r.Context(), studentID(r))
	writeQuiz(w, st, err)
}

func (s *Server) answerQuiz(w http.ResponseWriter, r *http.Request) {
	var body struct {
		QuestionID string          `json:"question_id"`
		Answer     json.RawMessage `json:"answer"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.QuestionID == "" {
		writeError(w, http.StatusBadRequest, `body must be {"question_id": "...", "answer": ...}`)
		return
	}
	st, err := s.Onboarding.AnswerQuiz(r.Context(), studentID(r), body.QuestionID, body.Answer)
	writeQuiz(w, st, err)
}

func writeQuiz(w http.ResponseWriter, st onboarding.QuizState, err error) {
	switch {
	case errors.Is(err, onboarding.ErrUnknownStudent):
		writeError(w, http.StatusUnauthorized, err.Error())
	case errors.Is(err, onboarding.ErrQuizNotOpen):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, onboarding.ErrOutOfOrder):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, onboarding.ErrInvalidInput):
		writeError(w, http.StatusBadRequest, err.Error())
	case err != nil:
		writeError(w, http.StatusInternalServerError, err.Error())
	default:
		writeJSON(w, http.StatusOK, st)
	}
}

func (s *Server) getQuestions(w http.ResponseWriter, r *http.Request) {
	qs, err := s.Onboarding.Questions(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, qs)
}

// saveQuestions replaces the question tree. Invalid trees are rejected with a
// list of plain-language problems the editor shows next to the Save button.
func (s *Server) saveQuestions(w http.ResponseWriter, r *http.Request) {
	var qs []quiz.Question
	if err := json.NewDecoder(r.Body).Decode(&qs); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	err := s.Onboarding.SaveQuestions(r.Context(), qs)
	var ve *onboarding.ValidationError
	if errors.As(err, &ve) {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": "the question tree has problems", "problems": ve.Problems})
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.getQuestions(w, r)
}
