package api

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"

	"github.com/mukul98s/alcovia/backend/internal/onboarding"
)

type razorpayEvent struct {
	Event   string `json:"event"`
	Payload struct {
		Payment struct {
			Entity struct {
				ID     string            `json:"id"`
				Status string            `json:"status"`
				Notes  map[string]string `json:"notes"`
			} `json:"entity"`
		} `json:"payment"`
	} `json:"payload"`
}

// razorpayWebhook handles Stage 1 (payment path).
//
//   - The signature (HMAC-SHA256 of the raw body) is verified first.
//   - Every event is recorded in webhook_events (deduplicated on event id).
//   - Enrollment is keyed on the payment id, so a re-delivered webhook, or a
//     second event type for the same payment, never starts onboarding twice.
//   - A payment we cannot enroll (missing details) answers 200 so Razorpay stops
//     retrying, but is stored with an error and shown under "needs attention".
//   - A database error answers 500 so Razorpay retries later.
func (s *Server) razorpayWebhook(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "could not read body")
		return
	}
	if !validSignature(body, r.Header.Get("X-Razorpay-Signature"), s.Cfg.RazorpayWebhookSecret) {
		writeError(w, http.StatusUnauthorized, "invalid signature")
		return
	}
	var ev razorpayEvent
	if err := json.Unmarshal(body, &ev); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	payment := ev.Payload.Payment.Entity
	eventID := r.Header.Get("X-Razorpay-Event-Id")
	if eventID == "" {
		eventID = ev.Event + ":" + payment.ID
	}

	ctx := r.Context()
	if _, err := s.Pool.Exec(ctx, `
		INSERT INTO webhook_events (provider, event_id, payload, received_at)
		VALUES ('razorpay', $1, $2, $3)
		ON CONFLICT (provider, event_id) DO NOTHING`,
		eventID, json.RawMessage(body), s.Clock.Now()); err != nil {
		writeError(w, http.StatusInternalServerError, "could not record event")
		return
	}

	if ev.Event != "payment.captured" {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ignored", "event": ev.Event})
		return
	}

	n := payment.Notes
	res, err := s.Onboarding.Enroll(ctx, onboarding.EnrollInput{
		Source: "payment", SourceRef: payment.ID, Actor: "razorpay",
		StudentName: n["student_name"], StudentPhone: n["student_phone"],
		ParentName: n["parent_name"], ParentPhone: n["parent_phone"], ParentEmail: n["parent_email"],
	})
	if errors.Is(err, onboarding.ErrInvalidInput) {
		_, _ = s.Pool.Exec(ctx,
			`UPDATE webhook_events SET error = $2 WHERE provider = 'razorpay' AND event_id = $1`,
			eventID, err.Error())
		s.Log.Warn("paid but not enrollable", "payment", payment.ID, "err", err)
		writeJSON(w, http.StatusOK, map[string]string{"status": "needs_attention", "error": err.Error()})
		return
	}
	if err != nil {
		s.Log.Error("enroll from webhook", "payment", payment.ID, "err", err)
		writeError(w, http.StatusInternalServerError, "enrollment failed, retry")
		return
	}
	status := "enrolled"
	if !res.Created {
		status = "duplicate_ignored"
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": status, "student_id": res.StudentID})
}

func validSignature(body []byte, signature, secret string) bool {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	expected := hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(expected), []byte(signature))
}

// grantTrial handles Stage 1 (admin path). The admin panel generates a
// request_id when the form opens, so double-clicking Submit enrolls once.
func (s *Server) grantTrial(w http.ResponseWriter, r *http.Request) {
	var body struct {
		RequestID string `json:"request_id"`
		onboarding.EnrollInput
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	in := body.EnrollInput
	in.Source, in.SourceRef, in.Actor = "trial", body.RequestID, "admin"
	res, err := s.Onboarding.Enroll(r.Context(), in)
	if errors.Is(err, onboarding.ErrInvalidInput) {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	status := http.StatusCreated
	if !res.Created {
		status = http.StatusOK
	}
	writeJSON(w, status, res)
}

// simulatePayment (demo only) builds a Razorpay-shaped payment.captured event,
// signs it with the webhook secret and feeds it through the real webhook
// handler. Passing an existing payment_id replays the same event, to show
// that duplicates are ignored.
func (s *Server) simulatePayment(w http.ResponseWriter, r *http.Request) {
	var in struct {
		PaymentID string            `json:"payment_id"`
		Notes     map[string]string `json:"notes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if in.PaymentID == "" {
		b := make([]byte, 7)
		_, _ = rand.Read(b)
		in.PaymentID = "pay_" + hex.EncodeToString(b)
	}
	event := map[string]any{
		"entity":   "event",
		"event":    "payment.captured",
		"contains": []string{"payment"},
		"payload": map[string]any{"payment": map[string]any{"entity": map[string]any{
			"id": in.PaymentID, "entity": "payment", "amount": 4999900, "currency": "INR",
			"status": "captured", "notes": in.Notes,
		}}},
		"created_at": s.Clock.Now().Unix(),
	}
	raw, _ := json.Marshal(event)
	mac := hmac.New(sha256.New, []byte(s.Cfg.RazorpayWebhookSecret))
	mac.Write(raw)

	req := httptest.NewRequest(http.MethodPost, "/api/webhooks/razorpay", bytes.NewReader(raw)).WithContext(r.Context())
	req.Header.Set("X-Razorpay-Signature", hex.EncodeToString(mac.Sum(nil)))
	req.Header.Set("X-Razorpay-Event-Id", "evt_"+in.PaymentID)
	rec := httptest.NewRecorder()
	s.razorpayWebhook(rec, req)

	writeJSON(w, http.StatusOK, map[string]any{
		"payment_id":       in.PaymentID,
		"webhook_status":   rec.Code,
		"webhook_response": json.RawMessage(rec.Body.Bytes()),
	})
}
