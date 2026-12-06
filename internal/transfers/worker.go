package transfers

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kartik/financial-infrastructure/internal/db"
	"github.com/kartik/financial-infrastructure/internal/db/sqlcdb"
	"github.com/kartik/financial-infrastructure/internal/outbox"
)

type riskDecisionPayload struct {
	TransferID uuid.UUID `json:"transfer_id"`
	Decision   string    `json:"decision"`
	Score      int       `json:"score"`
}

// WorkflowWorker consumes risk decision events from Asynq and finalizes transfers via transfers.Service.
type WorkflowWorker struct {
	ledgerPool *pgxpool.Pool
	svc        *Service
	outbox     *outbox.Repository
	logger     *slog.Logger
}

// NewWorkflowWorker creates a WorkflowWorker.
func NewWorkflowWorker(ledgerPool *pgxpool.Pool, svc *Service, outboxRepo *outbox.Repository, logger *slog.Logger) *WorkflowWorker {
	return &WorkflowWorker{
		ledgerPool: ledgerPool,
		svc:        svc,
		outbox:     outboxRepo,
		logger:     logger,
	}
}

// RegisterHandlers binds transfer workflow tasks to an Asynq ServeMux.
func (w *WorkflowWorker) RegisterHandlers(mux *asynq.ServeMux) {
	mux.HandleFunc(outbox.TaskTransferRiskAllow, w.HandleRiskAllowed)
	mux.HandleFunc(outbox.TaskTransferRiskReject, w.HandleRiskRejected)
}

// HandleRiskAllowed idempotently posts a transfer once pre-post risk approves it.
func (w *WorkflowWorker) HandleRiskAllowed(ctx context.Context, task *asynq.Task) error {
	var env outbox.Envelope
	if err := json.Unmarshal(task.Payload(), &env); err != nil {
		return fmt.Errorf("unmarshal outbox envelope: %w", err)
	}

	var p riskDecisionPayload
	if err := json.Unmarshal(env.Payload, &p); err != nil {
		return fmt.Errorf("unmarshal risk allowed payload: %w", err)
	}

	fresh, err := w.claimConsumerEvent(ctx, "transfer-workflow", env.EventID)
	if err != nil {
		return err
	}
	if !fresh {
		return nil
	}

	posted, err := w.svc.PostPendingTransfer(ctx, p.TransferID, nil, "system-worker")
	if err != nil {
		return err
	}

	w.logger.Info("transfer posted via workflow worker",
		"queue_event_id", env.EventID.String(),
		"transfer_id", posted.ID.String(),
		"result", posted.Status,
	)
	return nil
}

// HandleRiskRejected idempotently fails a transfer and releases its reservation.
func (w *WorkflowWorker) HandleRiskRejected(ctx context.Context, task *asynq.Task) error {
	var env outbox.Envelope
	if err := json.Unmarshal(task.Payload(), &env); err != nil {
		return fmt.Errorf("unmarshal outbox envelope: %w", err)
	}

	var p riskDecisionPayload
	if err := json.Unmarshal(env.Payload, &p); err != nil {
		return fmt.Errorf("unmarshal risk rejected payload: %w", err)
	}

	fresh, err := w.claimConsumerEvent(ctx, "transfer-workflow", env.EventID)
	if err != nil {
		return err
	}
	if !fresh {
		return nil
	}

	failed, err := w.svc.FailPendingTransfer(ctx, p.TransferID, nil, "system-worker", "pre-post risk rejection")
	if err != nil {
		return err
	}

	w.logger.Info("transfer failed via workflow worker",
		"queue_event_id", env.EventID.String(),
		"transfer_id", failed.ID.String(),
		"result", failed.Status,
	)
	return nil
}

func (w *WorkflowWorker) claimConsumerEvent(ctx context.Context, consumer string, eventID uuid.UUID) (bool, error) {
	var fresh bool
	err := db.WithTx(ctx, w.ledgerPool, func(tx pgx.Tx) error {
		var err error
		fresh, err = w.outbox.TryMarkProcessed(ctx, sqlcdb.New(tx), consumer, eventID)
		return err
	})
	return fresh, err
}
