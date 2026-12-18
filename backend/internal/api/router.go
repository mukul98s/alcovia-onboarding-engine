// Package api exposes the HTTP API used by the admin panel, the parent form,
// the mock student app, and payment webhooks.
package api

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mukul98s/alcovia/backend/internal/clock"
	"github.com/mukul98s/alcovia/backend/internal/config"
	"github.com/mukul98s/alcovia/backend/internal/jobs"
	"github.com/mukul98s/alcovia/backend/internal/notify"
	"github.com/mukul98s/alcovia/backend/internal/onboarding"
)

type Server struct {
	Cfg        config.Config
	Pool       *pgxpool.Pool
	Clock      *clock.Clock
	Worker     *jobs.Worker
	Provider   *notify.MockProvider
	Onboarding *onboarding.Service
	Log        *slog.Logger
}

func (s *Server) Routes() http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.RequestID, middleware.RealIP, middleware.Recoverer)
	r.Use(cors.Handler(cors.Options{
		AllowedOrigins: []string{"http://localhost:5173"},
		AllowedMethods: []string{"GET", "POST", "PUT", "PATCH", "DELETE"},
		AllowedHeaders: []string{"Content-Type", "Authorization", "X-Razorpay-Signature"},
	}))

	r.Route("/api", func(r chi.Router) {
		r.Get("/health", s.health)

		// Stage 1: triggers.
		r.Post("/webhooks/razorpay", s.razorpayWebhook)

		// Parent onboarding form (Stage 2-4). Token-scoped, no admin access.
		r.Get("/onboard/{token}", s.getParentForm)
		r.Post("/onboard/{token}", s.submitParentForm)

		// Mock student app (Stage 4-5).
		r.Post("/app/login", s.appLogin)
		r.Group(func(r chi.Router) {
			r.Use(s.requireStudent)
			r.Get("/app/quiz", s.getQuiz)
			r.Post("/app/quiz/answer", s.answerQuiz)
			r.Get("/app/study-logs", s.getStudyLogs)
			r.Post("/app/study-logs", s.submitStudyLog)
		})

		// Admin panel.
		r.Route("/admin", func(r chi.Router) {
			r.Get("/students", s.listStudents)
			r.Post("/students/trial", s.grantTrial)
			r.Get("/students/{id}", s.studentDetail)
			r.Post("/students/{id}/pause", s.pauseStudent())
			r.Post("/students/{id}/resume", s.resumeStudent())
			r.Post("/students/{id}/resend", s.resendStep())
			r.Post("/students/{id}/resolve", s.resolveStudent())

			r.Get("/outbox", s.outbox)
			r.Get("/attention", s.attention)

			r.Get("/settings", s.getSettings)
			r.Put("/settings", s.saveSettings)
			r.Get("/templates", s.listTemplates)
			r.Put("/templates/{key}", s.saveTemplate)
			r.Get("/questions", s.getQuestions)
			r.Put("/questions", s.saveQuestions)

			// Demo controls.
			r.Post("/dev/simulate-payment", s.simulatePayment)
			r.Post("/dev/reset", s.resetDemo)
			r.Get("/clock", s.getClock)
			r.Post("/clock/advance", s.advanceClock)
			r.Post("/clock/reset", s.resetClock)
			r.Get("/providers", s.getProviders)
			r.Post("/providers/{channel}/failing", s.setProviderFailing)
		})
	})
	return r
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	if err := s.Pool.Ping(r.Context()); err != nil {
		writeError(w, http.StatusServiceUnavailable, "database unreachable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) clockState() map[string]any {
	now := s.Clock.Now()
	ist, _ := time.LoadLocation("Asia/Kolkata")
	return map[string]any{
		"now":            now,
		"now_ist":        now.In(ist).Format("Mon 02 Jan 2006, 15:04 MST"),
		"offset_seconds": int64(s.Clock.Offset() / time.Second),
	}
}

func (s *Server) getClock(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.clockState())
}

// advanceClock moves simulated time forward. Rather than jumping straight to
// the target, it stops at each pending job's run_at on the way and runs it
// there, so a reminder pushed to 08:00 is sent (and timestamped) at 08:00, and
// follow-ups it schedules are based on that time, exactly as in real life.
func (s *Server) advanceClock(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Minutes int `json:"minutes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Minutes <= 0 {
		writeError(w, http.StatusBadRequest, "body must be {\"minutes\": <positive int>}")
		return
	}
	ctx := r.Context()
	target := s.Clock.Now().Add(time.Duration(body.Minutes) * time.Minute)
	ran := 0
	for {
		var next *time.Time
		if err := s.Pool.QueryRow(ctx,
			`SELECT min(run_at) FROM jobs WHERE status = 'pending' AND run_at <= $1`, target,
		).Scan(&next); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if next == nil {
			break
		}
		if next.After(s.Clock.Now()) {
			if err := s.Clock.SetNow(ctx, *next); err != nil {
				writeError(w, http.StatusInternalServerError, err.Error())
				return
			}
		}
		n, err := s.Worker.RunDue(ctx)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		ran += n
		if n == 0 {
			break // the background worker holds it; let it finish there
		}
	}
	if err := s.Clock.SetNow(ctx, target); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	state := s.clockState()
	state["jobs_run"] = ran
	writeJSON(w, http.StatusOK, state)
}

func (s *Server) resetClock(w http.ResponseWriter, r *http.Request) {
	if err := s.Clock.Reset(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.clockState())
}

func (s *Server) getProviders(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.Provider.Failing())
}

func (s *Server) setProviderFailing(w http.ResponseWriter, r *http.Request) {
	ch := notify.Channel(chi.URLParam(r, "channel"))
	if ch != notify.WhatsApp && ch != notify.SMS && ch != notify.Email {
		writeError(w, http.StatusBadRequest, "unknown channel")
		return
	}
	var body struct {
		Failing bool `json:"failing"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "body must be {\"failing\": bool}")
		return
	}
	s.Provider.SetFailing(ch, body.Failing)
	writeJSON(w, http.StatusOK, s.Provider.Failing())
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
