package reconciliation

import (
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v5"

	"github.com/kartik/financial-infrastructure/internal/auth"
)

// Handler exposes HTTP endpoints for reconciliation reports and admin-triggered runs.
type Handler struct {
	svc *Service
}

// NewHandler creates a reconciliation Handler.
func NewHandler(svc *Service) *Handler {
	return &Handler{svc: svc}
}

// RegisterRoutes mounts reconciliation endpoints on the authenticated v1 group.
func (h *Handler) RegisterRoutes(v1 *echo.Group) {
	reports := v1.Group("/reconciliation", auth.RequireRoles(auth.RoleAdmin, auth.RoleReviewer, auth.RoleSystemWorker))
	reports.GET("/runs/:id", h.GetReport)

	admin := v1.Group("/admin/reconciliation", auth.RequireRoles(auth.RoleAdmin))
	admin.POST("/runs", h.TriggerRun)
}

// GetReport handles GET /v1/reconciliation/runs/:id.
func (h *Handler) GetReport(c *echo.Context) error {
	runID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid reconciliation run id")
	}

	report, err := h.svc.GetReport(c.Request().Context(), runID)
	if err != nil {
		if errors.Is(err, ErrRunNotFound) {
			return echo.NewHTTPError(http.StatusNotFound, err.Error())
		}
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to load reconciliation report")
	}
	return c.JSON(http.StatusOK, report)
}

// TriggerRun handles POST /v1/admin/reconciliation/runs.
func (h *Handler) TriggerRun(c *echo.Context) error {
	var req RunRequest
	if c.Request().ContentLength > 0 {
		if err := c.Bind(&req); err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid reconciliation run payload")
		}
	}

	now := time.Now().UTC()
	end := now
	if req.PeriodEnd != nil {
		end = req.PeriodEnd.UTC()
	}
	start := end.Add(-24 * time.Hour)
	if req.PeriodStart != nil {
		start = req.PeriodStart.UTC()
	}

	report, err := h.svc.Run(c.Request().Context(), start, end, req.ProviderRecords)
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to run reconciliation")
	}
	return c.JSON(http.StatusCreated, report)
}
