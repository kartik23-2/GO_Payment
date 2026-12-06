package outbox

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/kartik/financial-infrastructure/internal/db/sqlcdb"
)

const (
	TaskRiskAssess         = "risk:assess"
	TaskTransferRiskAllow  = "transfer:risk_allowed"
	TaskTransferRiskReject = "transfer:risk_rejected"
	TaskTransferPosted     = "transfer:posted"
)

// Envelope wraps an outbox event dispatched to Asynq consumers.
type Envelope struct {
	EventID       uuid.UUID `json:"event_id"`
	EventType     string    `json:"event_type"`
	AggregateType string    `json:"aggregate_type"`
	AggregateID   uuid.UUID `json:"aggregate_id"`
	Payload       []byte    `json:"payload"`
}

// Repository manages transactional outbox events and consumer deduplication records.
type Repository struct{}

// NewRepository constructs an outbox Repository.
func NewRepository() *Repository {
	return &Repository{}
}

// ClaimUnpublished locks up to limit unpublished outbox rows using FOR UPDATE SKIP LOCKED.
func (r *Repository) ClaimUnpublished(ctx context.Context, q sqlcdb.Querier, limit int32) ([]sqlcdb.OutboxEvent, error) {
	return q.ClaimUnpublishedOutboxEvents(ctx, limit)
}

// MarkPublished sets published_at on an outbox event.
func (r *Repository) MarkPublished(ctx context.Context, q sqlcdb.Querier, id uuid.UUID) error {
	return q.MarkOutboxEventPublished(ctx, id)
}

// RecordError increments attempts and stores last_error.
func (r *Repository) RecordError(ctx context.Context, q sqlcdb.Querier, id uuid.UUID, errMsg string) error {
	return q.RecordOutboxPublishError(ctx, sqlcdb.RecordOutboxPublishErrorParams{
		ID:        id,
		LastError: toPGText(errMsg),
	})
}

// CountPending returns the number of unpublished outbox events.
func (r *Repository) CountPending(ctx context.Context, q sqlcdb.Querier) (int64, error) {
	return q.CountPendingOutboxEvents(ctx)
}

// TryMarkProcessed records (consumer_name, event_id) idempotently.
// It returns true if this consumer has not processed the event yet, false if duplicate.
func (r *Repository) TryMarkProcessed(ctx context.Context, q sqlcdb.Querier, consumerName string, eventID uuid.UUID) (bool, error) {
	_, err := q.TryMarkEventProcessed(ctx, sqlcdb.TryMarkEventProcessedParams{
		ConsumerName: consumerName,
		EventID:      eventID,
	})
	if err == nil {
		return true, nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return false, err
}
