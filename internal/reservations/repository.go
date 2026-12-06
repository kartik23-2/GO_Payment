package reservations

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/kartik/financial-infrastructure/internal/db/sqlcdb"
)

// Repository manages active outgoing spending reservations in PostgreSQL.
type Repository struct{}

// NewRepository constructs a reservations Repository.
func NewRepository() *Repository {
	return &Repository{}
}

// Create inserts an active reservation for a pending transfer.
func (r *Repository) Create(ctx context.Context, q sqlcdb.Querier, transferID, accountID uuid.UUID, amountMinor int64) (sqlcdb.Reservation, error) {
	res, err := q.CreateReservation(ctx, sqlcdb.CreateReservationParams{
		ID:          uuid.New(),
		TransferID:  transferID,
		AccountID:   accountID,
		AmountMinor: amountMinor,
	})
	if err != nil {
		return sqlcdb.Reservation{}, fmt.Errorf("create reservation: %w", err)
	}
	return res, nil
}

// ActiveAmount returns the sum of all active outgoing reservations for an account.
func (r *Repository) ActiveAmount(ctx context.Context, q sqlcdb.Querier, accountID uuid.UUID) (int64, error) {
	return q.GetActiveReservedAmount(ctx, accountID)
}

// ConsumeByTransferID locks and consumes the active reservation when a transfer posts.
func (r *Repository) ConsumeByTransferID(ctx context.Context, q sqlcdb.Querier, transferID uuid.UUID) (sqlcdb.Reservation, error) {
	res, err := q.LockReservationByTransferID(ctx, transferID)
	if err != nil {
		return sqlcdb.Reservation{}, fmt.Errorf("lock reservation: %w", err)
	}
	consumed, err := q.ConsumeReservation(ctx, res.ID)
	if err != nil {
		return sqlcdb.Reservation{}, fmt.Errorf("consume reservation: %w", err)
	}
	return consumed, nil
}

// ReleaseByTransferID locks and releases the active reservation when a transfer fails/is rejected.
func (r *Repository) ReleaseByTransferID(ctx context.Context, q sqlcdb.Querier, transferID uuid.UUID) (sqlcdb.Reservation, error) {
	res, err := q.LockReservationByTransferID(ctx, transferID)
	if err != nil {
		return sqlcdb.Reservation{}, fmt.Errorf("lock reservation: %w", err)
	}
	released, err := q.ReleaseReservation(ctx, res.ID)
	if err != nil {
		return sqlcdb.Reservation{}, fmt.Errorf("release reservation: %w", err)
	}
	return released, nil
}
