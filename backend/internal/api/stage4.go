package api

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/mukul98s/alcovia/backend/internal/onboarding"
)

// getParentForm backs the page the onboarding link opens. The token is the only
// credential, and the response carries only that student's name and pre-fill.
func (s *Server) getParentForm(w http.ResponseWriter, r *http.Request) {
	v, err := s.Onboarding.LookupForm(r.Context(), chi.URLParam(r, "token"))
	if err != nil {
		writeFormError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) submitParentForm(w http.ResponseWriter, r *http.Request) {
	var f onboarding.ParentForm
	if err := json.NewDecoder(r.Body).Decode(&f); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	res, err := s.Onboarding.CompleteParentForm(r.Context(), chi.URLParam(r, "token"), f)
	if err != nil {
		writeFormError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func writeFormError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, onboarding.ErrTokenNotFound):
		writeError(w, http.StatusNotFound, "This link is not valid.")
	case errors.Is(err, onboarding.ErrTokenExpired):
		writeError(w, http.StatusGone, "This link has expired. A fresh link comes with the next reminder, or contact your Alcovia advisor.")
	case errors.Is(err, onboarding.ErrInvalidInput):
		writeError(w, http.StatusBadRequest, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "Something went wrong, please try again.")
	}
}

// appLogin is the mock mobile app's login. See onboarding.Service.Login for
// how the first login doubles as the "app installed" signal.
func (s *Server) appLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Phone string `json:"phone"`
		OTP   string `json:"otp"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	res, err := s.Onboarding.Login(r.Context(), body.Phone, body.OTP)
	switch {
	case errors.Is(err, onboarding.ErrBadOTP):
		writeError(w, http.StatusUnauthorized, err.Error())
	case errors.Is(err, onboarding.ErrNotRegistered):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, onboarding.ErrNotReady):
		writeError(w, http.StatusConflict, "Your parent has not completed the onboarding form yet.")
	case err != nil:
		writeError(w, http.StatusInternalServerError, err.Error())
	default:
		writeJSON(w, http.StatusOK, res)
	}
}
