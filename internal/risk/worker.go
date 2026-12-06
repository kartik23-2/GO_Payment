package risk

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kartik/financial-infrastructure/internal/audit"
	"github.com/kartik/financial-infrastructure/internal/db"
	"github.com/kartik/financial-infrastructure/internal/db/sqlcdb"
	"github.com/kartik/financial-infrastructure/internal/observability"
	"github.com/kartik/financial-infrastructure/internal/outbox"
)

type riskRequestPayload struct {
	TransferID    uuid.UUID `json:"transfer_id"`
	FromAccountID uuid.UUID `json:"from_account_id"`
	ToAccountID   uuid.UUID `json:"to_account_id"`
	AmountMinor   int64     `json:"amount_minor"`
	Currency      string    `json:"currency"`
	DeviceID      string    `json:"device_id"`
}

// Worker processes pre-post risk evaluations and post-post monitoring events
// using a dedicated risk_worker PostgreSQL role that cannot write ledger entries.
type Worker struct {
	riskPool *pgxpool.Pool
	repo     *Repository
	velocity *VelocityStore
	scorer   *Scorer
	outbox   *outbox.Repository
	audit    *audit.Repository
	logger   *slog.Logger
	metrics  *observability.Metrics
}

// NewWorker creates a risk Worker.
func NewWorker(
	riskPool *pgxpool.Pool,
	repo *Repository,
	velocity *VelocityStore,
	scorer *Scorer,
	outboxRepo *outbox.Repository,
	auditRepo *audit.Repository,
	logger *slog.Logger,
	metrics *observability.Metrics,
) *Worker {
	return &Worker{
		riskPool: riskPool,
		repo:     repo,
		velocity: velocity,
		scorer:   scorer,
		outbox:   outboxRepo,
		audit:    auditRepo,
		logger:   logger,
		metrics:  metrics,
	}
}

// RegisterHandlers binds Asynq task handlers to the worker mux.
func (w *Worker) RegisterHandlers(mux *asynq.ServeMux) {
	mux.HandleFunc(outbox.TaskRiskAssess, w.HandlePrePostAssess)
	mux.HandleFunc(outbox.TaskTransferPosted, w.HandlePostPostMonitor)
}

// HandlePrePostAssess evaluates risk before a pending transfer posts to the ledger.
func (w *Worker) HandlePrePostAssess(ctx context.Context, task *asynq.Task) error {
	var env outbox.Envelope
	if err := json.Unmarshal(task.Payload(), &env); err != nil {
		return fmt.Errorf("unmarshal outbox envelope: %w", err)
	}

	var p riskRequestPayload
	if err := json.Unmarshal(env.Payload, &p); err != nil {
		return fmt.Errorf("unmarshal risk payload: %w", err)
	}

	velCount, firstSeenDev, redisOK, err := w.velocity.RecordAndGet5m(ctx, p.FromAccountID, p.DeviceID)
	if err != nil {
		return err
	}

	var decision string
	err = db.WithTx(ctx, w.riskPool, func(tx pgx.Tx) error {
		q := sqlcdb.New(tx)

		fresh, err := w.outbox.TryMarkProcessed(ctx, q, "risk-worker", env.EventID)
		if err != nil {
			return err
		}
		if !fresh {
			return nil
		}

		tr, err := q.GetTransferByID(ctx, p.TransferID)
		if err != nil {
			return err
		}
		if tr.Status != "pending" {
			return nil
		}

		if !redisOK {
			dbCount, dbErr := q.CountRecentTransfersByAccount(ctx, sqlcdb.CountRecentTransfersByAccountParams{
				FromAccountID: p.FromAccountID,
				CreatedAt:     time.Now().UTC().Add(-5 * time.Minute),
			})
			if dbErr == nil {
				velCount = dbCount
			}
		}

		avgMinor, err := q.GetAverageTransferAmountByAccount(ctx, p.FromAccountID)
		if err != nil {
			return err
		}
		hasPrior, err := q.HasPriorTransferToBeneficiary(ctx, sqlcdb.HasPriorTransferToBeneficiaryParams{
			FromAccountID: p.FromAccountID,
			ToAccountID:   p.ToAccountID,
		})
		if err != nil {
			return err
		}

		assessment := w.scorer.Evaluate(EvaluationInput{
			TransferID:          tr.ID,
			FromAccountID:       tr.FromAccountID,
			ToAccountID:         tr.ToAccountID,
			AmountMinor:         tr.AmountMinor,
			Currency:            tr.Currency,
			Velocity5m:          velCount,
			RedisAvailable:      redisOK,
			HistoricalAvgMinor:  avgMinor,
			HasPriorBeneficiary: hasPrior,
			IsFirstSeenDevice:   firstSeenDev,
			HighValueThreshold:  100_000,
		})
		decision = assessment.Decision

		saved, err := w.repo.SaveAssessment(ctx, q, tr.ID, assessment, "pre_post")
		if err != nil {
			return err
		}

		if err := w.audit.Record(ctx, q, "transfer", tr.ID, "risk.assessed", nil, "risk-worker", map[string]any{
			"assessment_id": saved.ID,
			"score":         assessment.Score,
			"decision":      assessment.Decision,
			"reasons":       assessment.Reasons,
		}); err != nil {
			return err
		}

		var nextEvent string
		switch assessment.Decision {
		case DecisionAllow:
			nextEvent = "transfer.risk_allowed"
		case DecisionReject:
			nextEvent = "transfer.risk_rejected"
		default:
			nextEvent = "transfer.risk_review_required"
		}

		outPayload, err := json.Marshal(map[string]any{
			"transfer_id": tr.ID,
			"decision":    assessment.Decision,
			"score":       assessment.Score,
		})
		if err != nil {
			return err
		}

		if _, err := q.InsertOutboxEvent(ctx, sqlcdb.InsertOutboxEventParams{
			ID:            uuid.New(),
			EventType:     nextEvent,
			AggregateType: "transfer",
			AggregateID:   tr.ID,
			Payload:       outPayload,
		}); err != nil {
			return fmt.Errorf("insert risk decision outbox event: %w", err)
		}

		return nil
	})
	if err != nil {
		return err
	}

	if decision != "" {
		if w.metrics != nil {
			w.metrics.RiskDecisionsTotal.WithLabelValues(decision).Inc()
		}
		w.logger.Info("pre-post risk assessed",
			"queue_event_id", env.EventID.String(),
			"transfer_id", p.TransferID.String(),
			"risk_decision", decision,
		)
	}

	return nil
}

// HandlePostPostMonitor performs asynchronous post-posting monitoring without ever mutating ledger entries.
func (w *Worker) HandlePostPostMonitor(ctx context.Context, task *asynq.Task) error {
	var env outbox.Envelope
	if err := json.Unmarshal(task.Payload(), &env); err != nil {
		return fmt.Errorf("unmarshal envelope: %w", err)
	}

	return db.WithTx(ctx, w.riskPool, func(tx pgx.Tx) error {
		q := sqlcdb.New(tx)

		fresh, err := w.outbox.TryMarkProcessed(ctx, q, "risk-post-monitor", env.EventID)
		if err != nil {
			return err
		}
		if !fresh {
			return nil
		}

		tr, err := q.GetTransferByID(ctx, env.AggregateID)
		if err != nil {
			return err
		}

		// Flag unusually high single posted movements for post-post investigation without altering accounting.
		if tr.AmountMinor >= 500_000 {
			if _, err := w.repo.RecordReviewAction(ctx, q, tr.ID, nil, uuid.Nil, "flag", "post-post monitoring: high value settled transfer"); err != nil {
				return err
			}
			if err := w.audit.Record(ctx, q, "transfer", tr.ID, "risk.post_post_flagged", nil, "risk-post-monitor", map[string]any{
				"amount_minor": tr.AmountMinor,
				"currency":     tr.Currency,
			}); err != nil {
				return err
			}
		}

		return nil
	})
}
