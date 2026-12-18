package notify

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mukul98s/alcovia/backend/internal/jobs"
)

// Recipient is one person a message goes to.
type Recipient struct {
	Role  string // parent | student | cro
	Phone string
	Email string
}

type SendRequest struct {
	JobKey        string // idempotency key of the job doing the sending
	JobID         int64
	StudentID     string
	Recipient     Recipient
	TemplateKey   string
	Vars          map[string]string
	PhoneChannels []Channel // e.g. [whatsapp, sms]; later ones are fallbacks
}

// Dispatcher delivers a message to a recipient over one or more routes and
// records every channel attempt in the notifications table (the outbox).
//
// Guarantees:
//   - no duplicates: each (job, recipient, route, channel) has a unique key; a
//     route that already has a sent row is skipped on retry;
//   - nothing silent: every attempt and failure is a row the admin can see;
//   - fallback: within a route, a failed channel falls through to the next.
type Dispatcher struct {
	Pool     *pgxpool.Pool
	Provider Provider
	Now      func() time.Time
}

type route struct {
	name     string
	channels []Channel
}

// routes decides where a message goes. Parents get it on their phone AND by
// email (two independent routes). Students get it on their phone. CROs get it
// on their phone, falling back to email.
func routes(r Recipient, phone []Channel) []route {
	switch r.Role {
	case "parent":
		var out []route
		if r.Phone != "" {
			out = append(out, route{"phone", phone})
		}
		if r.Email != "" {
			out = append(out, route{"email", []Channel{Email}})
		}
		return out
	case "student":
		if r.Phone != "" {
			return []route{{"phone", phone}}
		}
	case "cro":
		chs := append(append([]Channel{}, phone...), Email)
		return []route{{"any", chs}}
	}
	return nil
}

func (r Recipient) address(c Channel) string {
	if c == Email {
		return r.Email
	}
	return r.Phone
}

// Send returns nil when every route was delivered or is permanently
// undeliverable with at least one route delivered; a jobs.Permanent error when
// nothing can be delivered; any other error means "retry the job later".
func (d *Dispatcher) Send(ctx context.Context, req SendRequest) error {
	rts := routes(req.Recipient, req.PhoneChannels)
	if len(rts) == 0 {
		return jobs.Permanent(fmt.Errorf("%s has no contact details", req.Recipient.Role))
	}
	body, err := d.render(ctx, req.TemplateKey, req.Vars)
	if err != nil {
		return err
	}

	delivered := false
	var transient, permanent []error
	for _, rt := range rts {
		err := d.sendRoute(ctx, req, rt, body)
		switch {
		case err == nil:
			delivered = true
		case jobs.IsPermanent(err):
			permanent = append(permanent, err)
		default:
			transient = append(transient, err)
		}
	}
	if len(transient) > 0 {
		return fmt.Errorf("%s: %w", req.Recipient.Role, errors.Join(transient...))
	}
	if !delivered {
		return jobs.Permanent(fmt.Errorf("%s unreachable: %w", req.Recipient.Role, errors.Join(permanent...)))
	}
	return nil
}

func (d *Dispatcher) sendRoute(ctx context.Context, req SendRequest, rt route, body string) error {
	group := fmt.Sprintf("%s:%s:%s", req.JobKey, req.Recipient.Role, rt.name)
	keys := make([]string, len(rt.channels))
	for i, c := range rt.channels {
		keys[i] = group + ":" + string(c)
	}

	var already bool
	if err := d.Pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM notifications WHERE idempotency_key = ANY($1) AND status = 'sent')`,
		keys).Scan(&already); err != nil {
		return err
	}
	if already {
		return nil
	}

	var lastErr error
	allPermanent := true
	for i, ch := range rt.channels {
		to := req.Recipient.address(ch)
		if to == "" {
			continue
		}
		key := keys[i]
		now := d.Now()

		if _, err := d.Pool.Exec(ctx, `
			INSERT INTO notifications (student_id, job_id, recipient_role, channel, to_address,
			                           template_key, body, status, idempotency_key, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, 'queued', $8, $9)
			ON CONFLICT (idempotency_key) DO NOTHING`,
			nullable(req.StudentID), req.JobID, req.Recipient.Role, string(ch), to,
			req.TemplateKey, body, key, now); err != nil {
			return err
		}

		var permanentBefore bool
		var storedBody string
		if err := d.Pool.QueryRow(ctx,
			`UPDATE notifications SET attempts = attempts + 1, status = 'queued', updated_at = $2
			 WHERE idempotency_key = $1 AND NOT permanent_failure
			 RETURNING body, permanent_failure`, key, now).Scan(&storedBody, &permanentBefore); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				// Already failed permanently on an earlier attempt: go straight to fallback.
				lastErr = fmt.Errorf("%s: permanently failed earlier", ch)
				continue
			}
			return err
		}

		// Re-send the body that was recorded first, so the outbox shows exactly what went out.
		ref, sendErr := d.Provider.Send(ctx, Message{Channel: ch, To: to, Body: storedBody, IdempotencyKey: key})
		if sendErr == nil {
			_, err := d.Pool.Exec(ctx,
				`UPDATE notifications SET status = 'sent', sent_at = $2, provider_ref = $3, error = NULL, updated_at = $2
				 WHERE idempotency_key = $1`, key, d.Now(), ref)
			return err
		}

		perm := errors.Is(sendErr, ErrPermanent)
		if _, err := d.Pool.Exec(ctx,
			`UPDATE notifications SET status = 'failed', error = $2, permanent_failure = $3, updated_at = $4
			 WHERE idempotency_key = $1`, key, sendErr.Error(), perm, d.Now()); err != nil {
			return err
		}
		if !perm {
			allPermanent = false
		}
		lastErr = fmt.Errorf("%s: %w", ch, sendErr)
	}

	if lastErr == nil {
		return jobs.Permanent(fmt.Errorf("route %s: no address", rt.name))
	}
	if allPermanent {
		return jobs.Permanent(lastErr)
	}
	return lastErr
}

func (d *Dispatcher) render(ctx context.Context, key string, vars map[string]string) (string, error) {
	var body string
	err := d.Pool.QueryRow(ctx, `SELECT body FROM message_templates WHERE key = $1`, key).Scan(&body)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", jobs.Permanent(fmt.Errorf("message template %q not found", key))
	}
	if err != nil {
		return "", err
	}
	for k, v := range vars {
		body = strings.ReplaceAll(body, "{{"+k+"}}", v)
	}
	return body, nil
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}
