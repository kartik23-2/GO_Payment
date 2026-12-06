package main

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/kartik/financial-infrastructure/internal/audit"
	"github.com/kartik/financial-infrastructure/internal/config"
	"github.com/kartik/financial-infrastructure/internal/db"
	"github.com/kartik/financial-infrastructure/internal/observability"
	"github.com/kartik/financial-infrastructure/internal/provider"
	"github.com/kartik/financial-infrastructure/internal/reconciliation"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		panic(err)
	}

	logger := observability.NewLogger("reconciler", cfg.LogLevel)
	metrics := observability.NewMetrics()

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	reconcilerPool, err := db.NewPool(ctx, cfg.ReconcilerDatabaseURL)
	if err != nil {
		logger.Error("connect reconciler db", "error", err)
		os.Exit(1)
	}
	defer reconcilerPool.Close()

	providerClient := provider.NewClient(cfg.ProviderSimURL)
	svc := reconciliation.NewService(reconcilerPool, providerClient, audit.NewRepository(), metrics)

	interval := cfg.ReconciliationInterval
	if interval <= 0 {
		interval = 60 * time.Second
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	logger.Info("reconciler started", "interval", interval.String())

	for {
		select {
		case <-ctx.Done():
			logger.Info("shutting down reconciler")
			return
		case <-ticker.C:
			end := time.Now().UTC()
			start := end.Add(-24 * time.Hour)
			report, runErr := svc.Run(ctx, start, end, nil)
			if runErr != nil && !errors.Is(runErr, context.Canceled) {
				logger.Warn("periodic reconciliation run failed", "error", runErr)
				continue
			}
			logger.Info("reconciliation run completed",
				"reconciliation_run_id", report.RunID.String(),
				"matched", report.Summary.Matched,
				"missing_provider", report.Summary.MissingProvider,
				"unknown_provider", report.Summary.UnknownProvider,
				"amount_mismatch", report.Summary.AmountMismatch,
			)
		}
	}
}
