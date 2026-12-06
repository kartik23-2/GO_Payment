package provider

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v5"

	"github.com/kartik/financial-infrastructure/internal/audit"
	"github.com/kartik/financial-infrastructure/internal/db"
	"github.com/kartik/financial-infrastructure/internal/db/sqlcdb"
)

// WebhookHandler processes signed, replay-protected, deduplicated provider webhooks.
type WebhookHandler struct {
	apiPool       *pgxpool.Pool
	webhookSecret string
	maxSkew       time.Duration
	audit         *audit.Repository
}

// NewWebhookHandler creates a provider WebhookHandler.
func NewWebhookHandler(apiPool *pgxpool.Pool, webhookSecret string, auditRepo *audit.Repository) *WebhookHandler {
	return &WebhookHandler{
		apiPool:       apiPool,
		webhookSecret: webhookSecret,
		maxSkew:       5 * time.Minute,
		audit:         auditRepo,
	}
}

// RegisterRoutes mounts the webhook endpoint on the /v1 group (verified via HMAC, not user JWT).
func (h *WebhookHandler) RegisterRoutes(v1 *echo.Group) {
	v1.POST("/provider/webhooks", h.HandleWebhook)
}

// HandleWebhook validates HMAC-SHA256 signature, replay window, event_id deduplication,
// and monotonic status progression before recording the provider event.
func (h *WebhookHandler) HandleWebhook(c *echo.Context) error {
	eventID := c.Request().Header.Get("X-Provider-Event-Id")
	timestamp := c.Request().Header.Get("X-Provider-Timestamp")
	signature := c.Request().Header.Get("X-Provider-Signature")
	if eventID == "" {
		return echo.NewHTTPError(http.StatusBadRequest, "missing X-Provider-Event-Id header")
	}

	rawBody, err := io.ReadAll(io.LimitReader(c.Request().Body, 64*1024))
	if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "failed to read request body")
	}

	if err := VerifyWebhookSignature(h.webhookSecret, timestamp, signature, rawBody, h.maxSkew, time.Now().UTC()); err != nil {
		if errors.Is(err, ErrMissingSignature) {
			return echo.NewHTTPError(http.StatusUnauthorized, err.Error())
		}
		return echo.NewHTTPError(http.StatusUnauthorized, err.Error())
	}

	var payload WebhookPayload
	if err := json.Unmarshal(rawBody, &payload); err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid webhook JSON payload")
	}
	if payload.TransferID == uuid.Nil {
		return echo.NewHTTPError(http.StatusUnprocessableEntity, "transfer_id is required")
	}
	if payload.EventID == "" {
		payload.EventID = eventID
	}

	ctx := c.Request().Context()
	processingStatus := "accepted"
	duplicate := false

	err = db.WithTx(ctx, h.apiPool, func(tx pgx.Tx) error {
		q := sqlcdb.New(tx)

		latest, latestErr := q.GetLatestProviderEventForTransfer(ctx, db.UUIDToPG(payload.TransferID))
		if latestErr == nil {
			// Prevent out-of-order status regression (e.g., processing arriving after settled).
			if StatusRank(payload.Status) < StatusRank(latest.Status) || int32(payload.EventSeq) < latest.EventSeq {
				processingStatus = "ignored_out_of_order"
			}
		} else if !errors.Is(latestErr, pgx.ErrNoRows) {
			return latestErr
		}

		_, insertErr := q.InsertProviderEvent(ctx, sqlcdb.InsertProviderEventParams{
			EventID:           eventID,
			ProviderReference: db.ToPGText(payload.ProviderReference),
			TransferID:        db.UUIDToPG(payload.TransferID),
			Status:            payload.Status,
			AmountMinor:       pgtype.Int8{Int64: payload.AmountMinor, Valid: payload.AmountMinor > 0},
			Currency:          db.ToPGText(payload.Currency),
			EventSeq:          int32(payload.EventSeq),
			Payload:           rawBody,
			ProcessingStatus:  processingStatus,
		})
		if errors.Is(insertErr, pgx.ErrNoRows) {
			duplicate = true
			return nil
		}
		if insertErr != nil {
			return insertErr
		}

		return h.audit.Record(ctx, q, "provider_event", payload.TransferID, "provider.webhook_"+processingStatus, nil, "provider-webhook", map[string]any{
			"event_id":           eventID,
			"provider_reference": payload.ProviderReference,
			"status":             payload.Status,
			"event_seq":          payload.EventSeq,
		})
	})
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to persist provider event")
	}

	return c.JSON(http.StatusOK, map[string]any{
		"event_id":          eventID,
		"duplicate":         duplicate,
		"processing_status": processingStatus,
	})
}
