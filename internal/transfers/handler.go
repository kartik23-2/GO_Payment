package transfers

import (
	"errors"
	"net/http"

	"github.com/google/uuid"
	"github.com/labstack/echo/v5"

	"github.com/kartik/financial-infrastructure/internal/accounts"
	"github.com/kartik/financial-infrastructure/internal/auth"
	"github.com/kartik/financial-infrastructure/internal/idempotency"
	"github.com/kartik/financial-infrastructure/internal/ledger"
)

// Handler exposes HTTP endpoints for transfers and refunds.
type Handler struct {
	svc *Service
}

// NewHandler creates a transfers Handler.
func NewHandler(svc *Service) *Handler {
	return &Handler{svc: svc}
}

// RegisterRoutes mounts transfer and refund endpoints on the authenticated v1 group.
func (h *Handler) RegisterRoutes(v1 *echo.Group) {
	v1.POST("/transfers", h.CreateTransfer)
	v1.GET("/transfers/:id", h.GetTransfer)
	v1.POST("/transfers/:id/refunds", h.CreateRefund)
}

// CreateTransfer handles POST /v1/transfers with mandatory Idempotency-Key.
func (h *Handler) CreateTransfer(c *echo.Context) error {
	actor, ok := auth.ActorFromContext(c)
	if !ok {
		return echo.NewHTTPError(http.StatusUnauthorized, "authentication required")
	}

	idemKey := c.Request().Header.Get("Idempotency-Key")
	if idemKey == "" {
		return echo.NewHTTPError(http.StatusBadRequest, idempotency.ErrMissingKey.Error())
	}

	var req CreateTransferRequest
	if err := c.Bind(&req); err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid request body")
	}

	outcome, err := h.svc.CreatePendingTransfer(c.Request().Context(), actor, idemKey, req)
	if err != nil {
		return mapTransferError(err)
	}
	if outcome.Replayed {
		return c.JSONBlob(outcome.StatusCode, outcome.RawBody)
	}
	return c.JSON(outcome.StatusCode, outcome.Response)
}

// GetTransfer handles GET /v1/transfers/:id.
func (h *Handler) GetTransfer(c *echo.Context) error {
	actor, ok := auth.ActorFromContext(c)
	if !ok {
		return echo.NewHTTPError(http.StatusUnauthorized, "authentication required")
	}

	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid transfer id")
	}

	resp, err := h.svc.Get(c.Request().Context(), actor, id)
	if err != nil {
		return mapTransferError(err)
	}
	return c.JSON(http.StatusOK, resp)
}

// CreateRefund handles POST /v1/transfers/:id/refunds with mandatory Idempotency-Key.
func (h *Handler) CreateRefund(c *echo.Context) error {
	actor, ok := auth.ActorFromContext(c)
	if !ok {
		return echo.NewHTTPError(http.StatusUnauthorized, "authentication required")
	}

	idemKey := c.Request().Header.Get("Idempotency-Key")
	if idemKey == "" {
		return echo.NewHTTPError(http.StatusBadRequest, idempotency.ErrMissingKey.Error())
	}

	parentID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid transfer id")
	}

	var req CreateRefundRequest
	if err := c.Bind(&req); err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid request body")
	}

	outcome, err := h.svc.CreateRefund(c.Request().Context(), actor, idemKey, parentID, req)
	if err != nil {
		return mapTransferError(err)
	}
	if outcome.Replayed {
		return c.JSONBlob(outcome.StatusCode, outcome.RawBody)
	}
	return c.JSON(outcome.StatusCode, outcome.Response)
}

func mapTransferError(err error) error {
	switch {
	case errors.Is(err, auth.ErrForbidden):
		return echo.NewHTTPError(http.StatusForbidden, err.Error())
	case errors.Is(err, accounts.ErrAccountNotFound), errors.Is(err, ErrTransferNotFound):
		return echo.NewHTTPError(http.StatusNotFound, err.Error())
	case errors.Is(err, idempotency.ErrInProgress), errors.Is(err, ErrIllegalTransition):
		return echo.NewHTTPError(http.StatusConflict, err.Error())
	case errors.Is(err, idempotency.ErrMissingKey):
		return echo.NewHTTPError(http.StatusBadRequest, err.Error())
	case errors.Is(err, idempotency.ErrHashMismatch),
		errors.Is(err, ErrSameAccount),
		errors.Is(err, ErrInvalidCurrency),
		errors.Is(err, ErrTransferNotRefundable),
		errors.Is(err, ErrRefundExceedsRemaining),
		errors.Is(err, ledger.ErrInvalidAmount),
		errors.Is(err, ledger.ErrCurrencyMismatch),
		errors.Is(err, ledger.ErrAccountNotActive),
		errors.Is(err, ledger.ErrInsufficientFunds):
		return echo.NewHTTPError(http.StatusUnprocessableEntity, err.Error())
	default:
		return echo.NewHTTPError(http.StatusInternalServerError, "internal server error")
	}
}
