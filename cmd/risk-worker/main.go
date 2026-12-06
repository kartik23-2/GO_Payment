package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/hibiken/asynq"
	"github.com/redis/go-redis/v9"

	"github.com/kartik/financial-infrastructure/internal/audit"
	"github.com/kartik/financial-infrastructure/internal/config"
	"github.com/kartik/financial-infrastructure/internal/db"
	"github.com/kartik/financial-infrastructure/internal/observability"
	"github.com/kartik/financial-infrastructure/internal/outbox"
	"github.com/kartik/financial-infrastructure/internal/risk"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		panic(err)
	}

	logger := observability.NewLogger("risk-worker", cfg.LogLevel)
	metrics := observability.NewMetrics()

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	riskPool, err := db.NewPool(ctx, cfg.RiskDatabaseURL)
	if err != nil {
		logger.Error("connect risk db", "error", err)
		os.Exit(1)
	}
	defer riskPool.Close()

	rdb := redis.NewClient(&redis.Options{
		Addr:     cfg.RedisAddr,
		Password: cfg.RedisPassword,
	})
	defer rdb.Close()

	redisOpt := asynq.RedisClientOpt{
		Addr:     cfg.RedisAddr,
		Password: cfg.RedisPassword,
	}

	worker := risk.NewWorker(
		riskPool,
		risk.NewRepository(),
		risk.NewVelocityStore(rdb, cfg.RedisFailOpen),
		risk.NewScorer(),
		outbox.NewRepository(),
		audit.NewRepository(),
		logger,
		metrics,
	)

	srv := asynq.NewServer(redisOpt, asynq.Config{
		Concurrency: 10,
	})
	mux := asynq.NewServeMux()
	worker.RegisterHandlers(mux)

	if err := srv.Start(mux); err != nil {
		logger.Error("start risk asynq server", "error", err)
		os.Exit(1)
	}

	logger.Info("risk worker started")
	<-ctx.Done()

	logger.Info("shutting down risk worker")
	srv.Shutdown()
}
