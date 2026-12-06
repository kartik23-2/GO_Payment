package outbox

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/hibiken/asynq"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kartik/financial-infrastructure/internal/db"
	"github.com/kartik/financial-infrastructure/internal/db/sqlcdb"
	"github.com/kartik/financial-infrastructure/internal/observability"
)

// Publisher polls outbox_events using SKIP LOCKED and enqueues Asynq tasks cleanly.
type Publisher struct {
	pool     *pgxpool.Pool
	repo     *Repository
	client   *asynq.Client
	logger   *slog.Logger
	metrics  *observability.Metrics
	interval time.Duration
}

// NewPublisher creates a transactional outbox publisher.
func NewPublisher(
	pool *pgxpool.Pool,
	repo *Repository,
	client *asynq.Client,
	logger *slog.Logger,
	metrics *observability.Metrics,
	interval time.Duration,
) *Publisher {
	if interval <= 0 {
		interval = 250 * time.Millisecond
	}
	return &Publisher{
		pool:     pool,
		repo:     repo,
		client:   client,
		logger:   logger,
		metrics:  metrics,
		interval: interval,
	}
}

// Run polls the outbox table until ctx is cancelled, avoiding goroutine leaks on shutdown.
func (p *Publisher) Run(ctx context.Context) {
	ticker := time.NewTicker(p.interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			p.logger.Info("outbox publisher shutting down")
			return
		case <-ticker.C:
			if _, err := p.FlushOnce(ctx, 100); err != nil && !errors.Is(err, context.Canceled) {
				p.logger.Error("outbox flush failed", "error", err)
			}
		}
	}
}

// FlushOnce claims up to batchSize unpublished outbox events and enqueues them to Asynq.
func (p *Publisher) FlushOnce(ctx context.Context, batchSize int32) (int, error) {
	published := 0

	err := db.WithTx(ctx, p.pool, func(tx pgx.Tx) error {
		q := sqlcdb.New(tx)
		events, err := p.repo.ClaimUnpublished(ctx, q, batchSize)
		if err != nil {
			return err
		}

		for _, ev := range events {
			taskType, ok := mapEventTypeToTask(ev.EventType)
			if !ok {
				if err := p.repo.MarkPublished(ctx, q, ev.ID); err != nil {
					return err
				}
				continue
			}

			env := Envelope{
				EventID:       ev.ID,
				EventType:     ev.EventType,
				AggregateType: ev.AggregateType,
				AggregateID:   ev.AggregateID,
				Payload:       ev.Payload,
			}
			body, err := json.Marshal(env)
			if err != nil {
				_ = p.repo.RecordError(ctx, q, ev.ID, err.Error())
				continue
			}

			task := asynq.NewTask(taskType, body, asynq.TaskID(ev.ID.String()), asynq.MaxRetry(5))
			if _, err := p.client.EnqueueContext(ctx, task); err != nil && !errors.Is(err, asynq.ErrTaskIDConflict) {
				if p.metrics != nil {
					p.metrics.QueueFailuresTotal.Inc()
				}
				_ = p.repo.RecordError(ctx, q, ev.ID, err.Error())
				continue
			}

			if err := p.repo.MarkPublished(ctx, q, ev.ID); err != nil {
				return err
			}
			published++
		}

		if p.metrics != nil {
			if pending, err := p.repo.CountPending(ctx, q); err == nil {
				p.metrics.OutboxPendingTotal.Set(float64(pending))
			}
		}
		return nil
	})

	return published, err
}

func mapEventTypeToTask(eventType string) (string, bool) {
	switch eventType {
	case "risk.requested":
		return TaskRiskAssess, true
	case "transfer.risk_allowed":
		return TaskTransferRiskAllow, true
	case "transfer.risk_rejected":
		return TaskTransferRiskReject, true
	case "transfer.posted":
		return TaskTransferPosted, true
	default:
		return "", false
	}
}

func toPGText(s string) pgtype.Text {
	if s == "" {
		return pgtype.Text{}
	}
	return pgtype.Text{String: s, Valid: true}
}
