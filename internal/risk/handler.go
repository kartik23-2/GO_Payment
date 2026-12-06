package risk

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v5"

	"github.com/kartik/financial-infrastructure/internal/audit"
	"github.com/kartik/financial-infrastructure/internal/auth"
	"github.com/kartik/financial-infrastructure/internal/db"
	"github.com/kartik/financial-infrastructure/internal/db/sqlcdb"
	"github.com/kartik/financial-infrastructure/internal/transfers"
)

// ReviewDecisionRequest is the optional rationale body when approving/rejecting a held transfer.
type ReviewDecisionRequest struct {
	Reason string `json:"reason"`
}

// Handler exposes manual review endpoints for reviewers and admins.
type Handler struct {
	apiPool   *pgxpool.Pool
	repo      *Repository
	transfers *transfers.Service
	audit     *audit.Repository
}

// NewHandler creates a risk review Handler.
func NewHandler(apiPool *pgxpool.Pool, repo *Repository, transfersSvc *transfers.Service, auditRepo *audit.Repository) *Handler {
	return &Handler{
		apiPool:   apiPool,
		repo:      repo,
		transfers: transfersSvc,
		audit:     auditRepo,
	}
}

// RegisterRoutes mounts manual review routes restricted to reviewer and admin roles.
func (h *Handler) RegisterRoutes(v1 *echo.Group) {
	reviews := v1.Group("/reviews", auth.RequireRoles(auth.RoleReviewer, auth.RoleAdmin))
	reviews.GET("", h.ListReviews)
	reviews.POST("/:id/approve", h.ApproveReview)
	reviews.POST("/:id/reject", h.RejectReview)
}

// ListReviews handles GET /v1/reviews.
func (h *Handler) ListReviews(c *echo.Context) error {
	limit, _ := strconv.Atoi(c.QueryParam("limit"))
	offset, _ := strconv.Atoi(c.QueryParam("offset"))
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}

	items, err := h.repo.ListPendingReviews(c.Request().Context(), sqlcdb.New(h.apiPool), int32(limit), int32(offset))
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to list pending reviews")
	}
	return c.JSON(http.StatusOK, map[string]any{"reviews": items})
}

// ApproveReview handles POST /v1/reviews/:id/approve where :id is the transfer_id.
// It audits the reviewer's decision and delegates ledger posting to transfers.Service (ledger_writer).
func (h *Handler) ApproveReview(c *echo.Context) error {
	actor, ok := auth.ActorFromContext(c)
	if !ok {
		return echo.NewHTTPError(http.StatusUnauthorized, "authentication required")
	}

	transferID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid transfer id")
	}

	var req ReviewDecisionRequest
	_ = c.Bind(&req)

	ctx := c.Request().Context()
	if err := db.WithTx(ctx, h.apiPool, func(tx pgx.Tx) error {
		q := sqlcdb.New(tx)
		var assessmentID *uuid.UUID
		if ra, err := h.repo.GetByTransferID(ctx, q, transferID); err == nil {
			assessmentID = &ra.ID
		}
		if _, err := h.repo.RecordReviewAction(ctx, q, transferID, assessmentID, actor.UserID, "approve", req.Reason); err != nil {
			return err
		}
		return h.audit.Record(ctx, q, "transfer", transferID, "review.approved", &actor.UserID, actor.PrimaryRole(), map[string]any{
			"reason": req.Reason,
		})
	}); err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to record review approval")
	}

	posted, err := h.transfers.PostPendingTransfer(ctx, transferID, &actor.UserID, actor.PrimaryRole())
	if err != nil {
		if errors.Is(err, transfers.ErrTransferNotFound) {
			return echo.NewHTTPError(http.StatusNotFound, err.Error())
		}
		if errors.Is(err, transfers.ErrIllegalTransition) {
			return echo.NewHTTPError(http.StatusConflict, err.Error())
		}
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to post approved transfer")
	}

	return c.JSON(http.StatusOK, posted)
}

// RejectReview handles POST /v1/reviews/:id/reject where :id is the transfer_id.
// It audits the rejection and releases the spending reservation without touching the ledger.
func (h *Handler) RejectReview(c *echo.Context) error {
	actor, ok := auth.ActorFromContext(c)
	if !ok {
		return echo.NewHTTPError(http.StatusUnauthorized, "authentication required")
	}

	transferID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid transfer id")
	}

	var req ReviewDecisionRequest
	_ = c.Bind(&req)
	if req.Reason == "" {
		req.Reason = "rejected by manual reviewer"
	}

	ctx := c.Request().Context()
	if err := db.WithTx(ctx, h.apiPool, func(tx pgx.Tx) error {
		q := sqlcdb.New(tx)
		var assessmentID *uuid.UUID
		if ra, err := h.repo.GetByTransferID(ctx, q, transferID); err == nil {
			assessmentID = &ra.ID
		}
		if _, err := h.repo.RecordReviewAction(ctx, q, transferID, assessmentID, actor.UserID, "reject", req.Reason); err != nil {
			return err
		}
		return h.audit.Record(ctx, q, "transfer", transferID, "review.rejected", &actor.UserID, actor.PrimaryRole(), map[string]any{
			"reason": req.Reason,
		})
	}); err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to record review rejection")
	}

	failed, err := h.transfers.FailPendingTransfer(ctx, transferID, &actor.UserID, actor.PrimaryRole(), req.Reason)
	if err != nil {
		if errors.Is(err, transfers.ErrTransferNotFound) {
			return echo.NewHTTPError(http.StatusNotFound, err.Error())
		}
		if errors.Is(err, transfers.ErrIllegalTransition) {
			return echo.NewHTTPError(http.StatusConflict, err.Error())
		}
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to reject transfer")
	}

	return c.JSON(http.StatusOK, failed)
}
