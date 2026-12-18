package jobs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Handler performs one job. Handlers must be idempotent: a job can run more
// than once if the process dies after the side effect but before it is marked done.
// Notification sends are protected by the unique key on notifications.
type Handler func(ctx context.Context, job Job) error

type Worker struct {
	pool     *pgxpool.Pool
	now      func() time.Time
	handlers map[string]Handler
	log      *slog.Logger

	PollInterval time.Duration
	BatchSize    int
	// StaleAfter: a job stuck in 'running' longer than this (real time) is
	// assumed to belong to a crashed worker and is put back to 'pending'.
	StaleAfter time.Duration
}

func NewWorker(pool *pgxpool.Pool, now func() time.Time, log *slog.Logger) *Worker {
	return &Worker{
		pool:         pool,
		now:          now,
		handlers:     map[string]Handler{},
		log:          log,
		PollInterval: 2 * time.Second,
		BatchSize:    20,
		StaleAfter:   5 * time.Minute,
	}
}

func (w *Worker) Register(kind string, h Handler) { w.handlers[kind] = h }

// Run polls for due jobs until ctx is cancelled.
func (w *Worker) Run(ctx context.Context) {
	ticker := time.NewTicker(w.PollInterval)
	defer ticker.Stop()
	for {
		if err := w.RecoverStale(ctx); err != nil {
			w.log.Error("recover stale jobs", "err", err)
		}
		if _, err := w.RunDue(ctx); err != nil {
			w.log.Error("run due jobs", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// RunDue processes every job whose run_at <= simulated now, batch by batch.
// The fast-forward endpoint calls it right after advancing the clock so the
// demo shows the effect immediately.
func (w *Worker) RunDue(ctx context.Context) (int, error) {
	total := 0
	for {
		batch, err := w.claim(ctx)
		if err != nil {
			return total, err
		}
		if len(batch) == 0 {
			return total, nil
		}
		for _, j := range batch {
			w.execute(ctx, j)
		}
		total += len(batch)
	}
}

// claim atomically moves up to BatchSize due jobs from pending to running.
// SKIP LOCKED means two workers never claim the same job.
func (w *Worker) claim(ctx context.Context) ([]Job, error) {
	rows, err := w.pool.Query(ctx, `
		UPDATE jobs SET status = 'running', attempts = attempts + 1,
		                locked_at = now(), updated_at = now()
		WHERE id IN (
			SELECT id FROM jobs
			WHERE status = 'pending' AND run_at <= $1
			  -- Paused students' jobs wait in the queue untouched; on resume
			  -- they run (once) if they are overdue. Manual resends are an
			  -- explicit admin override and are not held.
			  AND (kind = 'manual_resend' OR NOT EXISTS (
			      SELECT 1 FROM students s WHERE s.id = jobs.student_id AND s.paused))
			ORDER BY run_at
			LIMIT $2
			FOR UPDATE SKIP LOCKED
		)
		RETURNING id, kind, student_id::text, payload, run_at, attempts, max_attempts, idempotency_key`,
		w.now(), w.BatchSize)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Job
	for rows.Next() {
		var j Job
		var sid *string
		if err := rows.Scan(&j.ID, &j.Kind, &sid, &j.Payload, &j.RunAt,
			&j.Attempts, &j.MaxAttempts, &j.IdempotencyKey); err != nil {
			return nil, err
		}
		j.StudentID = sid
		out = append(out, j)
	}
	return out, rows.Err()
}

func (w *Worker) execute(ctx context.Context, j Job) {
	h, ok := w.handlers[j.Kind]
	var err error
	if !ok {
		err = fmt.Errorf("no handler registered for kind %q", j.Kind)
	} else {
		err = safeCall(ctx, h, j)
	}

	if err == nil {
		if _, dbErr := w.pool.Exec(ctx,
			`UPDATE jobs SET status = 'done', locked_at = NULL, last_error = NULL, updated_at = now() WHERE id = $1`,
			j.ID); dbErr != nil {
			w.log.Error("mark job done", "job", j.ID, "err", dbErr)
		}
		return
	}

	var rs *RescheduleError
	if errors.As(err, &rs) {
		w.log.Info("job rescheduled", "job", j.ID, "kind", j.Kind, "run_at", rs.At)
		if _, dbErr := w.pool.Exec(ctx,
			`UPDATE jobs SET status = 'pending', locked_at = NULL, run_at = $2,
			                 attempts = attempts - 1, updated_at = now() WHERE id = $1`,
			j.ID, rs.At); dbErr != nil {
			w.log.Error("reschedule job", "job", j.ID, "err", dbErr)
		}
		return
	}

	w.log.Warn("job failed", "job", j.ID, "kind", j.Kind, "attempt", j.Attempts, "err", err)
	if IsPermanent(err) || j.Attempts >= j.MaxAttempts {
		// Terminal failure: stays visible in the admin "needs attention" list.
		_, _ = w.pool.Exec(ctx,
			`UPDATE jobs SET status = 'failed', locked_at = NULL, last_error = $2, updated_at = now() WHERE id = $1`,
			j.ID, err.Error())
		return
	}
	retryAt := w.now().Add(backoff(j.Attempts))
	_, _ = w.pool.Exec(ctx,
		`UPDATE jobs SET status = 'pending', locked_at = NULL, run_at = $2, last_error = $3, updated_at = now() WHERE id = $1`,
		j.ID, retryAt, err.Error())
}

// RecoverStale returns jobs abandoned by a crashed worker to the queue.
// Uses real time (now() in SQL), not simulated time, because it is about
// process liveness, not business scheduling.
func (w *Worker) RecoverStale(ctx context.Context) error {
	_, err := w.pool.Exec(ctx, `
		UPDATE jobs SET status = 'pending', locked_at = NULL, updated_at = now()
		WHERE status = 'running' AND locked_at < now() - $1::interval`,
		fmt.Sprintf("%d seconds", int(w.StaleAfter.Seconds())))
	return err
}

// backoff: 1m, 2m, 4m, 8m ... capped at 1h.
func backoff(attempt int) time.Duration {
	d := time.Minute << (attempt - 1)
	if d > time.Hour || d <= 0 {
		return time.Hour
	}
	return d
}

func safeCall(ctx context.Context, h Handler, j Job) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	return h(ctx, j)
}
