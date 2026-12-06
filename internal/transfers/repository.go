package transfers

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/kartik/financial-infrastructure/internal/db"
	"github.com/kartik/financial-infrastructure/internal/db/sqlcdb"
)

// Repository manages transfer persistence and queries.
type Repository struct{}

// NewRepository constructs a transfers Repository.
func NewRepository() *Repository {
	return &Repository{}
}

// Create inserts a new transfer record.
func (r *Repository) Create(ctx context.Context, q sqlcdb.Querier, arg sqlcdb.CreateTransferParams) (sqlcdb.Transfer, error) {
	tr, err := q.CreateTransfer(ctx, arg)
	if err != nil {
		return sqlcdb.Transfer{}, fmt.Errorf("create transfer: %w", err)
	}
	return tr, nil
}

// GetByID retrieves a transfer without locking.
func (r *Repository) GetByID(ctx context.Context, q sqlcdb.Querier, id uuid.UUID) (sqlcdb.Transfer, error) {
	tr, err := q.GetTransferByID(ctx, id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return sqlcdb.Transfer{}, ErrTransferNotFound
		}
		return sqlcdb.Transfer{}, fmt.Errorf("get transfer: %w", err)
	}
	return tr, nil
}

// LockByID retrieves and locks a transfer row with SELECT ... FOR UPDATE.
func (r *Repository) LockByID(ctx context.Context, q sqlcdb.Querier, id uuid.UUID) (sqlcdb.Transfer, error) {
	tr, err := q.LockTransferByID(ctx, id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return sqlcdb.Transfer{}, ErrTransferNotFound
		}
		return sqlcdb.Transfer{}, fmt.Errorf("lock transfer: %w", err)
	}
	return tr, nil
}

// UpdateStatus validates the state machine and persists the status transition.
func (r *Repository) UpdateStatus(ctx context.Context, q sqlcdb.Querier, current sqlcdb.Transfer, nextStatus string) (sqlcdb.Transfer, error) {
	if err := ValidateTransition(current.Status, nextStatus); err != nil {
		return sqlcdb.Transfer{}, err
	}
	updated, err := q.UpdateTransferStatus(ctx, sqlcdb.UpdateTransferStatusParams{
		ID:     current.ID,
		Status: nextStatus,
	})
	if err != nil {
		return sqlcdb.Transfer{}, fmt.Errorf("update transfer status: %w", err)
	}
	return updated, nil
}

func toResponse(t sqlcdb.Transfer) TransferResponse {
	return TransferResponse{
		ID:                t.ID,
		Kind:              t.Kind,
		ParentTransferID:  db.FromPGUUID(t.ParentTransferID),
		FromAccountID:     t.FromAccountID,
		ToAccountID:       t.ToAccountID,
		AmountMinor:       t.AmountMinor,
		Currency:          t.Currency,
		Status:            t.Status,
		ProviderReference: t.ProviderReference.String,
		CreatedAt:         t.CreatedAt,
		UpdatedAt:         t.UpdatedAt,
	}
}
