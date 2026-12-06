package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/labstack/echo/v5/middleware"
	"github.com/redis/go-redis/v9"

	"github.com/kartik/financial-infrastructure/internal/accounts"
	"github.com/kartik/financial-infrastructure/internal/audit"
	"github.com/kartik/financial-infrastructure/internal/auth"
	"github.com/kartik/financial-infrastructure/internal/config"
	"github.com/kartik/financial-infrastructure/internal/db"
	"github.com/kartik/financial-infrastructure/internal/idempotency"
	"github.com/kartik/financial-infrastructure/internal/ledger"
	"github.com/kartik/financial-infrastructure/internal/observability"
	"github.com/kartik/financial-infrastructure/internal/provider"
	"github.com/kartik/financial-infrastructure/internal/razorpay"
	"github.com/kartik/financial-infrastructure/internal/reconciliation"
	"github.com/kartik/financial-infrastructure/internal/reservations"
	"github.com/kartik/financial-infrastructure/internal/risk"
	"github.com/kartik/financial-infrastructure/internal/transfers"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		panic(err)
	}

	logger := observability.NewLogger("api", cfg.LogLevel)
	metrics := observability.NewMetrics()

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	apiPool, err := db.NewPool(ctx, cfg.APIDatabaseURL)
	if err != nil {
		logger.Error("connect api database", "error", err)
		os.Exit(1)
	}
	defer apiPool.Close()

	ledgerPool, err := db.NewPool(ctx, cfg.LedgerDatabaseURL)
	if err != nil {
		logger.Error("connect ledger database", "error", err)
		os.Exit(1)
	}
	defer ledgerPool.Close()

	reconcilerPool, err := db.NewPool(ctx, cfg.ReconcilerDatabaseURL)
	if err != nil {
		logger.Error("connect reconciler database", "error", err)
		os.Exit(1)
	}
	defer reconcilerPool.Close()

	rdb := redis.NewClient(&redis.Options{
		Addr:     cfg.RedisAddr,
		Password: cfg.RedisPassword,
	})
	defer rdb.Close()

	auditRepo := audit.NewRepository()
	resRepo := reservations.NewRepository()
	accRepo := accounts.NewRepository()
	ledgerRepo := ledger.NewRepository()
	idemRepo := idempotency.NewRepository()
	trRepo := transfers.NewRepository()
	riskRepo := risk.NewRepository()

	ledgerSvc := ledger.NewService(apiPool, ledgerPool, ledgerRepo, resRepo, auditRepo)
	accSvc := accounts.NewService(apiPool, accRepo, ledgerSvc, auditRepo)
	trSvc := transfers.NewService(apiPool, ledgerPool, trRepo, accRepo, ledgerSvc, resRepo, idemRepo, auditRepo, metrics)
	provClient := provider.NewClient(cfg.ProviderSimURL)
	reconSvc := reconciliation.NewService(reconcilerPool, provClient, auditRepo, metrics)
	rzpClient := razorpay.NewClient(cfg.RazorpayBaseURL, cfg.RazorpayKeyID, cfg.RazorpayKeySecret, cfg.RazorpayWebhookSecret, cfg.RazorpayAllowLive)
	rzpSvc := razorpay.NewService(apiPool, ledgerPool, rzpClient, accRepo, ledgerSvc, auditRepo)

	e := echo.New()
	e.Use(middleware.Recover())
	e.Use(middleware.RequestID())
	e.Use(middleware.Secure())
	e.Use(middleware.BodyLimit(64 * 1024))
	e.Use(middleware.ContextTimeout(15 * time.Second))
	e.Use(middleware.RateLimiter(middleware.NewRateLimiterMemoryStore(200)))
	e.Use(func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			start := time.Now()
			err := next(c)
			dur := time.Since(start)
			status := http.StatusOK
			if err != nil {
				var httpErr *echo.HTTPError
				if errors.As(err, &httpErr) {
					status = httpErr.Code
				} else {
					status = http.StatusInternalServerError
				}
			}
			routePath := c.Path()
			if routePath == "" {
				routePath = c.Request().URL.Path
			}
			metrics.HTTPRequestDurationSeconds.WithLabelValues(
				c.Request().Method,
				routePath,
				strconv.Itoa(status),
			).Observe(dur.Seconds())

			logger.Info("http request",
				"request_id", c.Response().Header().Get(echo.HeaderXRequestID),
				"method", c.Request().Method,
				"path", routePath,
				"status", status,
				"duration_ms", dur.Milliseconds(),
			)
			return err
		}
	})

	e.GET("/health/live", func(c *echo.Context) error {
		return c.JSON(http.StatusOK, map[string]string{"status": "live"})
	})

	e.GET("/health/ready", func(c *echo.Context) error {
		checkCtx, checkCancel := context.WithTimeout(c.Request().Context(), 2*time.Second)
		defer checkCancel()

		if err := apiPool.Ping(checkCtx); err != nil {
			return c.JSON(http.StatusServiceUnavailable, map[string]string{
				"status":   "not_ready",
				"postgres": "unavailable",
			})
		}
		redisStatus := "ok"
		if err := rdb.Ping(checkCtx).Err(); err != nil {
			redisStatus = "degraded"
		}
		return c.JSON(http.StatusOK, map[string]string{
			"status":   "ready",
			"postgres": "ok",
			"redis":    redisStatus,
		})
	})

	e.GET("/metrics", echo.WrapHandler(metrics.Handler()))

	webhookHandler := provider.NewWebhookHandler(apiPool, cfg.ProviderWebhookSecret, auditRepo)
	v1Public := e.Group("/v1")
	webhookHandler.RegisterRoutes(v1Public)

	rzpHandler := razorpay.NewHandler(rzpSvc)
	rzpHandler.RegisterPublicRoutes(e, v1Public)

	v1Auth := e.Group("/v1", auth.Middleware(auth.JWTConfig{
		Secret:   cfg.JWTSecret,
		Issuer:   cfg.JWTIssuer,
		Audience: cfg.JWTAudience,
	}))

	accounts.NewHandler(accSvc, ledgerSvc).RegisterRoutes(v1Auth)
	transfers.NewHandler(trSvc).RegisterRoutes(v1Auth)
	risk.NewHandler(apiPool, riskRepo, trSvc, auditRepo).RegisterRoutes(v1Auth)
	reconciliation.NewHandler(reconSvc).RegisterRoutes(v1Auth)
	rzpHandler.RegisterProtectedRoutes(v1Auth)

	logger.Info("starting financial API server", "addr", cfg.HTTPAddr)
	sc := echo.StartConfig{
		Address:         cfg.HTTPAddr,
		GracefulTimeout: 10 * time.Second,
	}
	if err := sc.Start(ctx, e); err != nil && !errors.Is(err, http.ErrServerClosed) {
		logger.Error("API server stopped with error", "error", err)
		os.Exit(1)
	}
}
