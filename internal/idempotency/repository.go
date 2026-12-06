package idempotency

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/kartik/financial-infrastructure/internal/db/sqlcdb"
)

var (
	ErrMissingKey   = errors.New("Idempotency-Key header is required")
	ErrHashMismatch = errors.New("idempotency key reused with different request payload")
	ErrInProgress   = errors.New("request with this idempotency key is currently in progress")
)

// ClaimResult describes whether the caller claimed a new key or replayed a completed response.
type ClaimResult struct {
	Claimed        bool
	Replayed       bool
	ResponseStatus int
	ResponseBody   []byte
}

// Repository manages scoped, durable idempotency records inside PostgreSQL transactions.
type Repository struct{}

// NewRepository creates an idempotency Repository.
func NewRepository() *Repository {
	return &Repository{}
}

// ClaimOrReplayInTx attempts to claim an idempotency key inside an active DB transaction.
// If the key already exists, it locks the row to determine whether to replay (completed),
// reject with 422 (hash mismatch), or reject with 409 (in progress).
func (r *Repository) ClaimOrReplayInTx(
	ctx context.Context,
	q sqlcdb.Querier,
	scope string,
	actorID uuid.UUID,
	key string,
	requestHash string,
) (ClaimResult, error) {
	if key == "" {
		return ClaimResult{}, ErrMissingKey
	}

	_, err := q.ClaimIdempotencyKey(ctx, sqlcdb.ClaimIdempotencyKeyParams{
		Scope:       scope,
		ActorID:     actorID,
		Key:         key,
		RequestHash: requestHash,
	})
	if err == nil {
		return ClaimResult{Claimed: true}, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return ClaimResult{}, fmt.Errorf("claim idempotency key: %w", err)
	}

	existing, err := q.GetIdempotencyKeyForUpdate(ctx, sqlcdb.GetIdempotencyKeyForUpdateParams{
		Scope:   scope,
		ActorID: actorID,
		Key:     key,
	})
	if err != nil {
		return ClaimResult{}, fmt.Errorf("lock existing idempotency key: %w", err)
	}

	if existing.RequestHash != requestHash {
		return ClaimResult{}, ErrHashMismatch
	}

	if existing.Status == "processing" {
		return ClaimResult{}, ErrInProgress
	}

	return ClaimResult{
		Replayed:       true,
		ResponseStatus: int(existing.ResponseStatus.Int32),
		ResponseBody:   existing.ResponseBody,
	}, nil
}

// CompleteInTx stores the final HTTP status code and JSON body in the same financial transaction.
func (r *Repository) CompleteInTx(
	ctx context.Context,
	q sqlcdb.Querier,
	scope string,
	actorID uuid.UUID,
	key string,
	statusCode int,
	body any,
) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("marshal idempotency response body: %w", err)
	}

	_, err = q.CompleteIdempotencyKey(ctx, sqlcdb.CompleteIdempotencyKeyParams{
		Scope:          scope,
		ActorID:        actorID,
		Key:            key,
		ResponseStatus: pgtype.Int4{Int32: int32(statusCode), Valid: true},
		ResponseBody:   raw,
	})
	if err != nil {
		return fmt.Errorf("complete idempotency key: %w", err)
	}
	return nil
}
