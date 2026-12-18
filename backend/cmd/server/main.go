package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/mukul98s/alcovia/backend/internal/api"
	"github.com/mukul98s/alcovia/backend/internal/clock"
	"github.com/mukul98s/alcovia/backend/internal/config"
	"github.com/mukul98s/alcovia/backend/internal/db"
	"github.com/mukul98s/alcovia/backend/internal/jobs"
	"github.com/mukul98s/alcovia/backend/internal/notify"
	"github.com/mukul98s/alcovia/backend/internal/onboarding"
)

func main() {
	log := slog.New(slog.NewTextHandler(os.Stdout, nil))
	if err := run(log); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg := config.Load()

	pool, err := db.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	if err := db.Migrate(ctx, pool); err != nil {
		return err
	}

	clk, err := clock.New(ctx, pool)
	if err != nil {
		return err
	}

	provider := notify.NewMockProvider(pool)
	provider.CrashAfterSends = envInt("MOCK_CRASH_AFTER_SENDS", 0)
	onb := &onboarding.Service{
		Pool:           pool,
		Now:            clk.Now,
		Dispatcher:     &notify.Dispatcher{Pool: pool, Provider: provider, Now: clk.Now},
		PublicBaseURL:  cfg.PublicBaseURL,
		AppDownloadURL: cfg.AppDownloadURL,
		TokenSecret:    []byte(cfg.TokenSecret),
		Log:            log,
	}

	worker := jobs.NewWorker(pool, clk.Now, log)
	if secs := envInt("WORKER_STALE_AFTER_SECONDS", 0); secs > 0 {
		worker.StaleAfter = time.Duration(secs) * time.Second
	}
	onb.Register(worker)

	srv := &api.Server{
		Cfg:        cfg,
		Pool:       pool,
		Clock:      clk,
		Worker:     worker,
		Provider:   provider,
		Onboarding: onb,
		Log:        log,
	}

	go worker.Run(ctx)

	httpSrv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           srv.Routes(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutdownCtx)
	}()

	log.Info("listening", "addr", cfg.Addr)
	if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func envInt(key string, fallback int) int {
	if n, err := strconv.Atoi(os.Getenv(key)); err == nil {
		return n
	}
	return fallback
}
