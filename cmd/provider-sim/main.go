package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v5"
	"github.com/labstack/echo/v5/middleware"

	"github.com/kartik/financial-infrastructure/internal/config"
	"github.com/kartik/financial-infrastructure/internal/observability"
	"github.com/kartik/financial-infrastructure/internal/provider"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		panic(err)
	}

	logger := observability.NewLogger("provider-sim", cfg.LogLevel)
	sim := provider.NewSimulator(cfg.ProviderWebhookSecret)

	e := echo.New()
	e.Use(middleware.Recover())
	e.Use(middleware.RequestID())
	e.Use(middleware.BodyLimit(64 * 1024))

	e.GET("/health/live", func(c *echo.Context) error {
		return c.JSON(http.StatusOK, map[string]string{"status": "live"})
	})

	e.POST("/simulate/config", func(c *echo.Context) error {
		var fc provider.FaultConfig
		if err := c.Bind(&fc); err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid fault config payload")
		}
		sim.SetFaultConfig(fc)
		return c.JSON(http.StatusOK, sim.GetFaultConfig())
	})

	e.GET("/simulate/config", func(c *echo.Context) error {
		return c.JSON(http.StatusOK, sim.GetFaultConfig())
	})

	e.POST("/simulate/payments", func(c *echo.Context) error {
		var req struct {
			TransferID    uuid.UUID `json:"transfer_id"`
			AmountMinor   int64     `json:"amount_minor"`
			Currency      string    `json:"currency"`
			WebhookTarget string    `json:"webhook_target"`
		}
		if err := c.Bind(&req); err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid payment request")
		}
		if req.TransferID == uuid.Nil || req.AmountMinor <= 0 || len(req.Currency) != 3 {
			return echo.NewHTTPError(http.StatusUnprocessableEntity, "invalid transfer_id, amount_minor, or currency")
		}

		row, err := sim.SubmitPayment(c.Request().Context(), req.TransferID, req.AmountMinor, req.Currency, req.WebhookTarget)
		if err != nil {
			return echo.NewHTTPError(http.StatusGatewayTimeout, err.Error())
		}
		return c.JSON(http.StatusCreated, row)
	})

	e.POST("/simulate/settlements", func(c *echo.Context) error {
		var rows []provider.SettlementRow
		if err := c.Bind(&rows); err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid settlements payload")
		}
		sim.ReplaceSettlements(rows)
		return c.JSON(http.StatusOK, map[string]int{"count": len(rows)})
	})

	e.GET("/simulate/settlements", func(c *echo.Context) error {
		if c.QueryParam("format") == "csv" {
			csvData, err := sim.FormatSettlementsCSV()
			if err != nil {
				return echo.NewHTTPError(http.StatusInternalServerError, err.Error())
			}
			return c.Blob(http.StatusOK, "text/csv; charset=utf-8", []byte(csvData))
		}
		return c.JSON(http.StatusOK, sim.ListSettlements())
	})

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	logger.Info("starting provider simulator", "addr", cfg.ProviderSimAddr)
	sc := echo.StartConfig{
		Address:         cfg.ProviderSimAddr,
		GracefulTimeout: 10 * time.Second,
	}
	if err := sc.Start(ctx, e); err != nil && !errors.Is(err, http.ErrServerClosed) {
		logger.Error("provider simulator stopped with error", "error", err)
		os.Exit(1)
	}
}
