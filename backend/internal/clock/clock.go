// Package clock provides the application's notion of "now".
//
// Every piece of code that needs the current time must go through Clock.Now,
// never time.Now. That lets the admin panel fast-forward time for the demo
// (e.g. jump 4 hours to trigger a reminder) without touching the system clock.
// The offset is persisted in the app_clock table so it survives restarts.
package clock

import (
	"context"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

type Clock struct {
	pool   *pgxpool.Pool
	mu     sync.RWMutex
	offset time.Duration
}

func New(ctx context.Context, pool *pgxpool.Pool) (*Clock, error) {
	c := &Clock{pool: pool}
	var secs int64
	if err := pool.QueryRow(ctx, `SELECT offset_seconds FROM app_clock`).Scan(&secs); err != nil {
		return nil, err
	}
	c.offset = time.Duration(secs) * time.Second
	return c, nil
}

// Now returns the real time plus the simulated offset, in UTC.
func (c *Clock) Now() time.Time {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return time.Now().UTC().Add(c.offset)
}

func (c *Clock) Offset() time.Duration {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.offset
}

// Advance moves simulated time forward by d and persists the new offset.
func (c *Clock) Advance(ctx context.Context, d time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	next := c.offset + d
	if _, err := c.pool.Exec(ctx,
		`UPDATE app_clock SET offset_seconds = $1`, int64(next/time.Second),
	); err != nil {
		return err
	}
	c.offset = next
	return nil
}

// SetNow moves simulated time to t (used by fast-forward to stop at each due job).
func (c *Clock) SetNow(ctx context.Context, t time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	next := t.Sub(time.Now().UTC())
	if _, err := c.pool.Exec(ctx,
		`UPDATE app_clock SET offset_seconds = $1`, int64(next/time.Second),
	); err != nil {
		return err
	}
	c.offset = next
	return nil
}

// Reset returns simulated time to real time.
func (c *Clock) Reset(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, err := c.pool.Exec(ctx, `UPDATE app_clock SET offset_seconds = 0`); err != nil {
		return err
	}
	c.offset = 0
	return nil
}
