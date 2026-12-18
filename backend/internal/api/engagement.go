package api

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/mukul98s/alcovia/backend/internal/onboarding"
)

// Stage 6: the student's daily study log in the mock app.

func (s *Server) getStudyLogs(w http.ResponseWriter, r *http.Request) {
	v, err := s.Onboarding.StudyLogs(r.Context(), studentID(r))
	writeStudyLogs(w, v, err)
}

func (s *Server) submitStudyLog(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Minutes int    `json:"minutes"`
		Note    string `json:"note"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, `body must be {"minutes": 45, "note": "..."}`)
		return
	}
	v, err := s.Onboarding.SubmitStudyLog(r.Context(), studentID(r), body.Minutes, body.Note)
	writeStudyLogs(w, v, err)
}

func writeStudyLogs(w http.ResponseWriter, v onboarding.StudyLogView, err error) {
	switch {
	case errors.Is(err, onboarding.ErrUnknownStudent):
		writeError(w, http.StatusUnauthorized, err.Error())
	case errors.Is(err, onboarding.ErrNotActive):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, onboarding.ErrInvalidInput):
		writeError(w, http.StatusBadRequest, err.Error())
	case err != nil:
		writeError(w, http.StatusInternalServerError, err.Error())
	default:
		writeJSON(w, http.StatusOK, v)
	}
}
