package main

import (
	"context"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"github.com/hibiken/asynq"

	"github.com/kartik/financial-infrastructure/internal/accounts"
	"github.com/kartik/financial-infrastructure/internal/audit"
	"github.com/kartik/financial-infrastructure/internal/config"
	"github.com/kartik/financial-infrastructure/internal/db"
	"github.com/kartik/financial-infrastructure/internal/idempotency"
	"github.com/kartik/financial-infrastructure/internal/ledger"
	"github.com/kartik/financial-infrastructure/internal/observability"
	"github.com/kartik/financial-infrastructure/internal/outbox"
	"github.com/kartik/financial-infrastructure/internal/reservations"
	"github.com/kartik/financial-infrastructure/internal/transfers"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		panic(err)
	}

	logger := observability.NewLogger("worker", cfg.LogLevel)
	metrics := observability.NewMetrics()

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	apiPool, err := db.NewPool(ctx, cfg.APIDatabaseURL)
	if err != nil {
		logger.Error("connect api db", "error", err)
		os.Exit(1)
	}
	defer apiPool.Close()

	ledgerPool, err := db.NewPool(ctx, cfg.LedgerDatabaseURL)
	if err != nil {
		logger.Error("connect ledger db", "error", err)
		os.Exit(1)
	}
	defer ledgerPool.Close()

	redisOpt := asynq.RedisClientOpt{
		Addr:     cfg.RedisAddr,
		Password: cfg.RedisPassword,
	}
	asynqClient := asynq.NewClient(redisOpt)
	defer asynqClient.Close()

	outboxRepo := outbox.NewRepository()
	auditRepo := audit.NewRepository()
	resRepo := reservations.NewRepository()
	accRepo := accounts.NewRepository()
	ledgerRepo := ledger.NewRepository()
	idemRepo := idempotency.NewRepository()
	trRepo := transfers.NewRepository()

	ledgerSvc := ledger.NewService(apiPool, ledgerPool, ledgerRepo, resRepo, auditRepo)
	trSvc := transfers.NewService(apiPool, ledgerPool, trRepo, accRepo, ledgerSvc, resRepo, idemRepo, auditRepo, metrics)

	publisher := outbox.NewPublisher(ledgerPool, outboxRepo, asynqClient, logger, metrics, cfg.OutboxPollInterval)
	workflowWorker := transfers.NewWorkflowWorker(ledgerPool, trSvc, outboxRepo, logger)

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		publisher.Run(ctx)
	}()

	srv := asynq.NewServer(redisOpt, asynq.Config{
		Concurrency: 10,
	})
	mux := asynq.NewServeMux()
	workflowWorker.RegisterHandlers(mux)

	if err := srv.Start(mux); err != nil {
		logger.Error("start asynq server", "error", err)
		cancel()
		wg.Wait()
		os.Exit(1)
	}

	logger.Info("transfer workflow worker and outbox publisher started")
	<-ctx.Done()

	logger.Info("shutting down worker")
	srv.Shutdown()
	wg.Wait()
}
