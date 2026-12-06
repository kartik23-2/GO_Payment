package accounts

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/google/uuid"
	"github.com/labstack/echo/v5"

	"github.com/kartik/financial-infrastructure/internal/auth"
	"github.com/kartik/financial-infrastructure/internal/ledger"
)

// Handler exposes HTTP endpoints for accounts and admin funding.
type Handler struct {
	svc    *Service
	ledger *ledger.Service
}

// NewHandler creates an accounts Handler.
func NewHandler(svc *Service, ledgerSvc *ledger.Service) *Handler {
	return &Handler{svc: svc, ledger: ledgerSvc}
}

// RegisterRoutes mounts account and funding routes on the authenticated API group.
func (h *Handler) RegisterRoutes(v1 *echo.Group) {
	v1.POST("/accounts", h.CreateAccount)
	v1.GET("/accounts/:id", h.GetAccount)
	v1.GET("/accounts/:id/balance", h.GetBalance)
	v1.GET("/accounts/:id/entries", h.ListEntries)

	admin := v1.Group("/admin", auth.RequireRoles(auth.RoleAdmin))
	admin.POST("/funding", h.AdminFund)
}

// CreateAccount handles POST /v1/accounts.
func (h *Handler) CreateAccount(c *echo.Context) error {
	actor, ok := auth.ActorFromContext(c)
	if !ok {
		return echo.NewHTTPError(http.StatusUnauthorized, "authentication required")
	}

	var req CreateAccountRequest
	if err := c.Bind(&req); err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid request body")
	}

	resp, err := h.svc.Create(c.Request().Context(), actor, req)
	if err != nil {
		return mapAccountError(err)
	}
	return c.JSON(http.StatusCreated, resp)
}

// GetAccount handles GET /v1/accounts/:id.
func (h *Handler) GetAccount(c *echo.Context) error {
	actor, ok := auth.ActorFromContext(c)
	if !ok {
		return echo.NewHTTPError(http.StatusUnauthorized, "authentication required")
	}

	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid account id")
	}

	resp, err := h.svc.Get(c.Request().Context(), actor, id)
	if err != nil {
		return mapAccountError(err)
	}
	return c.JSON(http.StatusOK, resp)
}

// GetBalance handles GET /v1/accounts/:id/balance.
func (h *Handler) GetBalance(c *echo.Context) error {
	actor, ok := auth.ActorFromContext(c)
	if !ok {
		return echo.NewHTTPError(http.StatusUnauthorized, "authentication required")
	}

	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid account id")
	}

	bal, err := h.svc.GetBalance(c.Request().Context(), actor, id)
	if err != nil {
		return mapAccountError(err)
	}
	return c.JSON(http.StatusOK, bal)
}

// ListEntries handles GET /v1/accounts/:id/entries.
func (h *Handler) ListEntries(c *echo.Context) error {
	actor, ok := auth.ActorFromContext(c)
	if !ok {
		return echo.NewHTTPError(http.StatusUnauthorized, "authentication required")
	}

	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid account id")
	}

	limit, _ := strconv.Atoi(c.QueryParam("limit"))
	offset, _ := strconv.Atoi(c.QueryParam("offset"))

	entries, err := h.svc.ListEntries(c.Request().Context(), actor, id, int32(limit), int32(offset))
	if err != nil {
		return mapAccountError(err)
	}
	return c.JSON(http.StatusOK, map[string]any{"entries": entries})
}

// AdminFund handles POST /v1/admin/funding.
func (h *Handler) AdminFund(c *echo.Context) error {
	actor, ok := auth.ActorFromContext(c)
	if !ok {
		return echo.NewHTTPError(http.StatusUnauthorized, "authentication required")
	}

	var req AdminFundRequest
	if err := c.Bind(&req); err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid request body")
	}
	if req.TargetAccountID == uuid.Nil {
		return echo.NewHTTPError(http.StatusUnprocessableEntity, "target_account_id is required")
	}

	res, err := h.ledger.FundAccount(c.Request().Context(), ledger.FundRequest{
		TargetAccountID:   req.TargetAccountID,
		AmountMinor:       req.AmountMinor,
		Currency:          req.Currency,
		ProviderReference: req.ProviderReference,
		ActorID:           actor.UserID,
		ActorRole:         actor.PrimaryRole(),
	})
	if err != nil {
		return mapAccountError(err)
	}
	return c.JSON(http.StatusCreated, res)
}

func mapAccountError(err error) error {
	switch {
	case errors.Is(err, auth.ErrForbidden):
		return echo.NewHTTPError(http.StatusForbidden, err.Error())
	case errors.Is(err, ErrAccountNotFound):
		return echo.NewHTTPError(http.StatusNotFound, err.Error())
	case errors.Is(err, ErrInvalidAccountType),
		errors.Is(err, ErrInvalidAccountClass),
		errors.Is(err, ErrInvalidCurrency),
		errors.Is(err, ledger.ErrInvalidAmount),
		errors.Is(err, ledger.ErrCurrencyMismatch),
		errors.Is(err, ledger.ErrAccountNotActive):
		return echo.NewHTTPError(http.StatusUnprocessableEntity, err.Error())
	default:
		return echo.NewHTTPError(http.StatusInternalServerError, "internal server error")
	}
}
