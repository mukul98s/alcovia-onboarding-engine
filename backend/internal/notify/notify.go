// Package notify defines how messages leave the system.
//
// Providers are mocked for the take-home: MockProvider "sends" by succeeding or
// failing on demand, and the notifications table acts as the outbox the admin
// panel shows. Swapping in Twilio / WhatsApp Cloud API / SES means implementing
// Provider; nothing else changes.
package notify

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Channel string

const (
	WhatsApp Channel = "whatsapp"
	SMS      Channel = "sms"
	Email    Channel = "email"
)

type Message struct {
	Channel Channel
	To      string
	Body    string
	// IdempotencyKey is passed to the provider so that re-sending after a crash
	// (we sent, but died before recording it) does not deliver twice. Real
	// providers support this (e.g. a client reference / dedupe id).
	IdempotencyKey string
}

type Provider interface {
	Send(ctx context.Context, m Message) (providerRef string, err error)
}

// ErrPermanent marks failures that retrying will not fix (invalid number,
// bounced email). The dispatcher falls back to another channel instead.
var ErrPermanent = errors.New("permanent delivery failure")

var phoneRe = regexp.MustCompile(`^\+[0-9]{10,15}$`)

// MockProvider decides success or failure; the notifications table is the outbox.
// Failure modes for the demo:
//   - SetFailing(channel, true): channel is "down" (transient, retried);
//   - a malformed phone number: invalid number (permanent);
//   - an email starting with "bounce": bounced email (permanent).
type MockProvider struct {
	mu      sync.Mutex
	failing map[Channel]bool
	// pool, when set, stores accepted messages in mock_provider_messages so the
	// provider's dedupe survives our process restarting (as a real one would).
	pool *pgxpool.Pool
	sent map[string]string // in-memory fallback when pool is nil
	seq  int

	// CrashAfterSends > 0 makes the process exit right after the provider
	// accepts that many messages, before our outbox is updated: fault
	// injection for the restart test (scripts/restart-test.sh). Never set in production.
	CrashAfterSends int
	accepted        int
}

func NewMockProvider(pool *pgxpool.Pool) *MockProvider {
	return &MockProvider{failing: map[Channel]bool{}, sent: map[string]string{}, pool: pool}
}

func (p *MockProvider) SetFailing(c Channel, failing bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.failing[c] = failing
}

func (p *MockProvider) Failing() map[Channel]bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := map[Channel]bool{WhatsApp: false, SMS: false, Email: false}
	for k, v := range p.failing {
		out[k] = v
	}
	return out
}

func (p *MockProvider) Send(ctx context.Context, m Message) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if ref, ok, err := p.lookup(ctx, m.IdempotencyKey); err != nil || ok {
		return ref, err // provider-side dedupe: same key, same message, sent once
	}
	switch m.Channel {
	case WhatsApp, SMS:
		if !phoneRe.MatchString(m.To) {
			return "", fmt.Errorf("%w: invalid phone number %q", ErrPermanent, m.To)
		}
	case Email:
		if !strings.Contains(m.To, "@") {
			return "", fmt.Errorf("%w: invalid email %q", ErrPermanent, m.To)
		}
		if strings.HasPrefix(strings.ToLower(m.To), "bounce") {
			return "", fmt.Errorf("%w: email bounced", ErrPermanent)
		}
	}
	if p.failing[m.Channel] {
		return "", fmt.Errorf("mock %s provider unavailable", m.Channel)
	}
	ref, err := p.accept(ctx, m)
	if err != nil {
		return "", err
	}
	p.accepted++
	if p.CrashAfterSends > 0 && p.accepted >= p.CrashAfterSends {
		fmt.Fprintf(os.Stderr, "MOCK_CRASH_AFTER_SENDS: crashing after %d accepted message(s), before the outbox is updated\n", p.accepted)
		os.Exit(3)
	}
	return ref, nil
}

func (p *MockProvider) lookup(ctx context.Context, key string) (string, bool, error) {
	if p.pool == nil {
		ref, ok := p.sent[key]
		return ref, ok, nil
	}
	var id int64
	var ch string
	err := p.pool.QueryRow(ctx,
		`SELECT id, channel FROM mock_provider_messages WHERE idempotency_key = $1`, key).Scan(&id, &ch)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return fmt.Sprintf("mock-%s-%d", ch, id), true, nil
}

func (p *MockProvider) accept(ctx context.Context, m Message) (string, error) {
	if p.pool == nil {
		p.seq++
		ref := fmt.Sprintf("mock-%s-%d", m.Channel, p.seq)
		p.sent[m.IdempotencyKey] = ref
		return ref, nil
	}
	var id int64
	if err := p.pool.QueryRow(ctx, `
		INSERT INTO mock_provider_messages (idempotency_key, channel, to_address, body)
		VALUES ($1, $2, $3, $4) RETURNING id`,
		m.IdempotencyKey, string(m.Channel), m.To, m.Body).Scan(&id); err != nil {
		return "", err
	}
	return fmt.Sprintf("mock-%s-%d", m.Channel, id), nil
}
