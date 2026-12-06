package transfers

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kartik/financial-infrastructure/internal/accounts"
	"github.com/kartik/financial-infrastructure/internal/audit"
	"github.com/kartik/financial-infrastructure/internal/auth"
	"github.com/kartik/financial-infrastructure/internal/db"
	"github.com/kartik/financial-infrastructure/internal/db/sqlcdb"
	"github.com/kartik/financial-infrastructure/internal/idempotency"
	"github.com/kartik/financial-infrastructure/internal/ledger"
	"github.com/kartik/financial-infrastructure/internal/observability"
	"github.com/kartik/financial-infrastructure/internal/reservations"
)

const (
	ScopeCreateTransfer = "transfers:create:v1"
	ScopeCreateRefund   = "transfers:refund:v1"
)

// CreateOutcome wraps the transfer result along with idempotency replay metadata.
type CreateOutcome struct {
	Response   TransferResponse
	StatusCode int
	RawBody    []byte
	Replayed   bool
}

// Service implements atomic transfer creation with reservations, direct posting,
// async finalization (post/fail), and linked refunds.
type Service struct {
	apiPool      *pgxpool.Pool
	ledgerPool   *pgxpool.Pool
	repo         *Repository
	accounts     *accounts.Repository
	ledger       *ledger.Service
	reservations *reservations.Repository
	idempotency  *idempotency.Repository
	audit        *audit.Repository
	metrics      *observability.Metrics
}

// NewService constructs a transfers Service.
func NewService(
	apiPool *pgxpool.Pool,
	ledgerPool *pgxpool.Pool,
	repo *Repository,
	accountsRepo *accounts.Repository,
	ledgerSvc *ledger.Service,
	resRepo *reservations.Repository,
	idemRepo *idempotency.Repository,
	auditRepo *audit.Repository,
	metrics *observability.Metrics,
) *Service {
	return &Service{
		apiPool:      apiPool,
		ledgerPool:   ledgerPool,
		repo:         repo,
		accounts:     accountsRepo,
		ledger:       ledgerSvc,
		reservations: resRepo,
		idempotency:  idemRepo,
		audit:        auditRepo,
		metrics:      metrics,
	}
}

// CreatePendingTransfer validates inputs, claims idempotency, locks the source account,
// verifies available funds, creates a pending transfer + spending reservation, and emits
// risk.requested to the transactional outbox — all within a single PostgreSQL transaction.
func (s *Service) CreatePendingTransfer(
	ctx context.Context,
	actor auth.Actor,
	idemKey string,
	req CreateTransferRequest,
) (CreateOutcome, error) {
	if err := validateTransferRequest(&req); err != nil {
		return CreateOutcome{}, err
	}

	reqHash, err := idempotency.HashRequest("POST", "/v1/transfers", "v1", actor.UserID.String(), req)
	if err != nil {
		return CreateOutcome{}, err
	}

	var outcome CreateOutcome
	err = db.WithRetryableTx(ctx, s.apiPool, pgx.TxOptions{}, 3, s.onRetry, func(tx pgx.Tx) error {
		q := sqlcdb.New(tx)

		claim, err := s.idempotency.ClaimOrReplayInTx(ctx, q, ScopeCreateTransfer, actor.UserID, idemKey, reqHash)
		if err != nil {
			return err
		}
		if claim.Replayed {
			if s.metrics != nil {
				s.metrics.IdempotencyReplaysTotal.Inc()
			}
			outcome = CreateOutcome{
				StatusCode: claim.ResponseStatus,
				RawBody:    claim.ResponseBody,
				Replayed:   true,
			}
			return nil
		}

		if err := lockAccountsDeterministic(ctx, s.accounts, q, req.FromAccountID, req.ToAccountID); err != nil {
			return err
		}

		fromAcc, err := s.accounts.GetByID(ctx, q, req.FromAccountID)
		if err != nil {
			return err
		}
		toAcc, err := s.accounts.GetByID(ctx, q, req.ToAccountID)
		if err != nil {
			return err
		}

		if !auth.CanOperateAccount(actor, db.FromPGUUID(fromAcc.OwnerID)) {
			return auth.ErrForbidden
		}
		if fromAcc.Status != "active" || toAcc.Status != "active" {
			return ledger.ErrAccountNotActive
		}
		if fromAcc.Currency != req.Currency || toAcc.Currency != req.Currency {
			return ledger.ErrCurrencyMismatch
		}

		bal, err := s.ledger.DeriveBalanceInTx(ctx, q, fromAcc)
		if err != nil {
			return err
		}
		if bal.AvailableMinor < req.AmountMinor {
			return ledger.ErrInsufficientFunds
		}

		transferID := uuid.New()
		tr, err := s.repo.Create(ctx, q, sqlcdb.CreateTransferParams{
			ID:            transferID,
			Kind:          KindTransfer,
			FromAccountID: req.FromAccountID,
			ToAccountID:   req.ToAccountID,
			AmountMinor:   req.AmountMinor,
			Currency:      req.Currency,
			Status:        StatusPending,
			RequestHash:   db.ToPGText(reqHash),
			CreatedBy:     db.UUIDToPG(actor.UserID),
		})
		if err != nil {
			return err
		}

		if _, err := s.reservations.Create(ctx, q, tr.ID, fromAcc.ID, req.AmountMinor); err != nil {
			return err
		}

		if err := s.audit.Record(ctx, q, "transfer", tr.ID, "transfer.pending_created", &actor.UserID, actor.PrimaryRole(), map[string]any{
			"from_account_id": tr.FromAccountID,
			"to_account_id":   tr.ToAccountID,
			"amount_minor":    tr.AmountMinor,
			"currency":        tr.Currency,
		}); err != nil {
			return err
		}

		outboxPayload, err := json.Marshal(map[string]any{
			"transfer_id":     tr.ID,
			"from_account_id": tr.FromAccountID,
			"to_account_id":   tr.ToAccountID,
			"amount_minor":    tr.AmountMinor,
			"currency":        tr.Currency,
			"device_id":       req.DeviceID,
		})
		if err != nil {
			return err
		}

		if _, err := q.InsertOutboxEvent(ctx, sqlcdb.InsertOutboxEventParams{
			ID:            uuid.New(),
			EventType:     "risk.requested",
			AggregateType: "transfer",
			AggregateID:   tr.ID,
			Payload:       outboxPayload,
		}); err != nil {
			return fmt.Errorf("insert outbox risk.requested: %w", err)
		}

		resp := toResponse(tr)
		if err := s.idempotency.CompleteInTx(ctx, q, ScopeCreateTransfer, actor.UserID, idemKey, 202, resp); err != nil {
			return err
		}

		outcome = CreateOutcome{
			Response:   resp,
			StatusCode: 202,
			Replayed:   false,
		}
		return nil
	})
	if err != nil {
		return CreateOutcome{}, err
	}

	if !outcome.Replayed && s.metrics != nil {
		s.metrics.TransfersCreatedTotal.Inc()
	}

	return outcome, nil
}

// PostPendingTransfer finalizes a pending transfer: consumes its reservation,
// inserts balanced debit/credit entries, transitions pending -> posted, and records audit + outbox.
func (s *Service) PostPendingTransfer(ctx context.Context, transferID uuid.UUID, actorID *uuid.UUID, actorRole string) (TransferResponse, error) {
	var resp TransferResponse

	err := db.WithRetryableTx(ctx, s.ledgerPool, pgx.TxOptions{}, 3, s.onRetry, func(tx pgx.Tx) error {
		q := sqlcdb.New(tx)

		tr, err := s.repo.LockByID(ctx, q, transferID)
		if err != nil {
			return err
		}
		if tr.Status == StatusPosted {
			resp = toResponse(tr)
			return nil
		}
		if tr.Status != StatusPending {
			return fmt.Errorf("%w: cannot post transfer in status %s", ErrIllegalTransition, tr.Status)
		}

		if err := lockAccountsDeterministic(ctx, s.accounts, q, tr.FromAccountID, tr.ToAccountID); err != nil {
			return err
		}

		if _, err := s.reservations.ConsumeByTransferID(ctx, q, tr.ID); err != nil {
			return err
		}

		if err := s.ledger.PostTransferEntries(ctx, q, tr.ID, tr.FromAccountID, tr.ToAccountID, tr.AmountMinor); err != nil {
			return err
		}

		posted, err := s.repo.UpdateStatus(ctx, q, tr, StatusPosted)
		if err != nil {
			return err
		}

		if err := s.audit.Record(ctx, q, "transfer", tr.ID, "transfer.posted", actorID, actorRole, map[string]any{
			"amount_minor": tr.AmountMinor,
			"currency":     tr.Currency,
		}); err != nil {
			return err
		}

		payload, err := json.Marshal(map[string]any{
			"transfer_id":     posted.ID,
			"from_account_id": posted.FromAccountID,
			"to_account_id":   posted.ToAccountID,
			"amount_minor":    posted.AmountMinor,
			"currency":        posted.Currency,
		})
		if err != nil {
			return err
		}

		if _, err := q.InsertOutboxEvent(ctx, sqlcdb.InsertOutboxEventParams{
			ID:            uuid.New(),
			EventType:     "transfer.posted",
			AggregateType: "transfer",
			AggregateID:   posted.ID,
			Payload:       payload,
		}); err != nil {
			return fmt.Errorf("insert outbox transfer.posted: %w", err)
		}

		resp = toResponse(posted)
		return nil
	})
	if err != nil {
		return TransferResponse{}, err
	}

	if s.metrics != nil {
		s.metrics.TransfersPostedTotal.Inc()
	}

	return resp, nil
}

// FailPendingTransfer rejects a pending transfer, releases its spending reservation,
// and transitions pending -> failed without touching the ledger.
func (s *Service) FailPendingTransfer(ctx context.Context, transferID uuid.UUID, actorID *uuid.UUID, actorRole, reason string) (TransferResponse, error) {
	var resp TransferResponse

	err := db.WithRetryableTx(ctx, s.ledgerPool, pgx.TxOptions{}, 3, s.onRetry, func(tx pgx.Tx) error {
		q := sqlcdb.New(tx)

		tr, err := s.repo.LockByID(ctx, q, transferID)
		if err != nil {
			return err
		}
		if tr.Status == StatusFailed {
			resp = toResponse(tr)
			return nil
		}
		if tr.Status != StatusPending {
			return fmt.Errorf("%w: cannot fail transfer in status %s", ErrIllegalTransition, tr.Status)
		}

		if _, err := s.reservations.ReleaseByTransferID(ctx, q, tr.ID); err != nil {
			return err
		}

		failed, err := s.repo.UpdateStatus(ctx, q, tr, StatusFailed)
		if err != nil {
			return err
		}

		if err := s.audit.Record(ctx, q, "transfer", tr.ID, "transfer.failed", actorID, actorRole, map[string]any{
			"reason": reason,
		}); err != nil {
			return err
		}

		resp = toResponse(failed)
		return nil
	})
	if err != nil {
		return TransferResponse{}, err
	}

	if s.metrics != nil {
		s.metrics.TransfersFailedTotal.Inc()
	}

	return resp, nil
}

// PostDirectTransfer executes a synchronous atomic transfer (useful for direct ledger verification and concurrency/property tests).
func (s *Service) PostDirectTransfer(
	ctx context.Context,
	actor auth.Actor,
	idemKey string,
	req CreateTransferRequest,
	isoLevel pgx.TxIsoLevel,
) (CreateOutcome, error) {
	if err := validateTransferRequest(&req); err != nil {
		return CreateOutcome{}, err
	}

	reqHash, err := idempotency.HashRequest("POST", "/v1/transfers/direct", "v1", actor.UserID.String(), req)
	if err != nil {
		return CreateOutcome{}, err
	}

	txOpts := pgx.TxOptions{IsoLevel: isoLevel}
	var outcome CreateOutcome

	err = db.WithRetryableTx(ctx, s.ledgerPool, txOpts, 5, s.onRetry, func(tx pgx.Tx) error {
		q := sqlcdb.New(tx)

		if idemKey != "" {
			claim, err := s.idempotency.ClaimOrReplayInTx(ctx, q, ScopeCreateTransfer, actor.UserID, idemKey, reqHash)
			if err != nil {
				return err
			}
			if claim.Replayed {
				outcome = CreateOutcome{
					StatusCode: claim.ResponseStatus,
					RawBody:    claim.ResponseBody,
					Replayed:   true,
				}
				return nil
			}
		}

		if err := lockAccountsDeterministic(ctx, s.accounts, q, req.FromAccountID, req.ToAccountID); err != nil {
			return err
		}

		fromAcc, err := s.accounts.GetByID(ctx, q, req.FromAccountID)
		if err != nil {
			return err
		}
		toAcc, err := s.accounts.GetByID(ctx, q, req.ToAccountID)
		if err != nil {
			return err
		}

		if !auth.CanOperateAccount(actor, db.FromPGUUID(fromAcc.OwnerID)) {
			return auth.ErrForbidden
		}
		if fromAcc.Status != "active" || toAcc.Status != "active" {
			return ledger.ErrAccountNotActive
		}
		if fromAcc.Currency != req.Currency || toAcc.Currency != req.Currency {
			return ledger.ErrCurrencyMismatch
		}

		bal, err := s.ledger.DeriveBalanceInTx(ctx, q, fromAcc)
		if err != nil {
			return err
		}
		if bal.AvailableMinor < req.AmountMinor {
			return ledger.ErrInsufficientFunds
		}

		tr, err := s.repo.Create(ctx, q, sqlcdb.CreateTransferParams{
			ID:            uuid.New(),
			Kind:          KindTransfer,
			FromAccountID: req.FromAccountID,
			ToAccountID:   req.ToAccountID,
			AmountMinor:   req.AmountMinor,
			Currency:      req.Currency,
			Status:        StatusPending,
			RequestHash:   db.ToPGText(reqHash),
			CreatedBy:     db.UUIDToPG(actor.UserID),
		})
		if err != nil {
			return err
		}

		if err := s.ledger.PostTransferEntries(ctx, q, tr.ID, tr.FromAccountID, tr.ToAccountID, tr.AmountMinor); err != nil {
			return err
		}

		posted, err := s.repo.UpdateStatus(ctx, q, tr, StatusPosted)
		if err != nil {
			return err
		}

		if err := s.audit.Record(ctx, q, "transfer", posted.ID, "transfer.posted", &actor.UserID, actor.PrimaryRole(), map[string]any{
			"amount_minor": posted.AmountMinor,
			"currency":     posted.Currency,
		}); err != nil {
			return err
		}

		resp := toResponse(posted)
		if idemKey != "" {
			if err := s.idempotency.CompleteInTx(ctx, q, ScopeCreateTransfer, actor.UserID, idemKey, 201, resp); err != nil {
				return err
			}
		}

		outcome = CreateOutcome{
			Response:   resp,
			StatusCode: 201,
		}
		return nil
	})
	if err != nil {
		return CreateOutcome{}, err
	}
	return outcome, nil
}

// CreateRefund creates a new linked refund transfer without mutating original ledger entries.
// Partial refunds keep the original transfer in 'posted' until total posted refunds equal original amount,
// at which point the original transfer transitions posted -> reversed.
func (s *Service) CreateRefund(
	ctx context.Context,
	actor auth.Actor,
	idemKey string,
	parentTransferID uuid.UUID,
	req CreateRefundRequest,
) (CreateOutcome, error) {
	if req.AmountMinor <= 0 {
		return CreateOutcome{}, ledger.ErrInvalidAmount
	}

	reqHash, err := idempotency.HashRequest("POST", "/v1/transfers/"+parentTransferID.String()+"/refunds", "v1", actor.UserID.String(), req)
	if err != nil {
		return CreateOutcome{}, err
	}

	var outcome CreateOutcome
	err = db.WithRetryableTx(ctx, s.ledgerPool, pgx.TxOptions{}, 3, s.onRetry, func(tx pgx.Tx) error {
		q := sqlcdb.New(tx)

		claim, err := s.idempotency.ClaimOrReplayInTx(ctx, q, ScopeCreateRefund, actor.UserID, idemKey, reqHash)
		if err != nil {
			return err
		}
		if claim.Replayed {
			if s.metrics != nil {
				s.metrics.IdempotencyReplaysTotal.Inc()
			}
			outcome = CreateOutcome{
				StatusCode: claim.ResponseStatus,
				RawBody:    claim.ResponseBody,
				Replayed:   true,
			}
			return nil
		}

		orig, err := s.repo.LockByID(ctx, q, parentTransferID)
		if err != nil {
			return err
		}
		if orig.Kind != KindTransfer || orig.Status != StatusPosted {
			return ErrTransferNotRefundable
		}

		if err := lockAccountsDeterministic(ctx, s.accounts, q, orig.ToAccountID, orig.FromAccountID); err != nil {
			return err
		}

		refundFromAcc, err := s.accounts.GetByID(ctx, q, orig.ToAccountID)
		if err != nil {
			return err
		}
		if !actor.HasAnyRole(auth.RoleAdmin, auth.RoleSystemWorker) && !auth.CanOperateAccount(actor, db.FromPGUUID(refundFromAcc.OwnerID)) {
			return auth.ErrForbidden
		}

		alreadyRefunded, err := q.GetPostedRefundSum(ctx, db.UUIDToPG(orig.ID))
		if err != nil {
			return fmt.Errorf("sum posted refunds: %w", err)
		}
		remaining := orig.AmountMinor - alreadyRefunded
		if req.AmountMinor > remaining {
			return fmt.Errorf("%w: requested %d, remaining %d", ErrRefundExceedsRemaining, req.AmountMinor, remaining)
		}

		bal, err := s.ledger.DeriveBalanceInTx(ctx, q, refundFromAcc)
		if err != nil {
			return err
		}
		if bal.AvailableMinor < req.AmountMinor {
			return ledger.ErrInsufficientFunds
		}

		refundTr, err := s.repo.Create(ctx, q, sqlcdb.CreateTransferParams{
			ID:               uuid.New(),
			Kind:             KindRefund,
			ParentTransferID: db.UUIDToPG(orig.ID),
			FromAccountID:    orig.ToAccountID,
			ToAccountID:      orig.FromAccountID,
			AmountMinor:      req.AmountMinor,
			Currency:         orig.Currency,
			Status:           StatusPending,
			RequestHash:      db.ToPGText(reqHash),
			CreatedBy:        db.UUIDToPG(actor.UserID),
		})
		if err != nil {
			return err
		}

		if err := s.ledger.PostTransferEntries(ctx, q, refundTr.ID, refundTr.FromAccountID, refundTr.ToAccountID, refundTr.AmountMinor); err != nil {
			return err
		}

		postedRefund, err := s.repo.UpdateStatus(ctx, q, refundTr, StatusPosted)
		if err != nil {
			return err
		}

		if alreadyRefunded+req.AmountMinor == orig.AmountMinor {
			if _, err := s.repo.UpdateStatus(ctx, q, orig, StatusReversed); err != nil {
				return err
			}
		}

		if err := s.audit.Record(ctx, q, "transfer", postedRefund.ID, "transfer.refund_posted", &actor.UserID, actor.PrimaryRole(), map[string]any{
			"parent_transfer_id": orig.ID,
			"amount_minor":       req.AmountMinor,
			"reason":             req.Reason,
		}); err != nil {
			return err
		}

		resp := toResponse(postedRefund)
		if err := s.idempotency.CompleteInTx(ctx, q, ScopeCreateRefund, actor.UserID, idemKey, 201, resp); err != nil {
			return err
		}

		outcome = CreateOutcome{
			Response:   resp,
			StatusCode: 201,
		}
		return nil
	})
	if err != nil {
		return CreateOutcome{}, err
	}

	return outcome, nil
}

// Get fetches a transfer after checking read authorization against either side's account owner.
func (s *Service) Get(ctx context.Context, actor auth.Actor, transferID uuid.UUID) (TransferResponse, error) {
	q := sqlcdb.New(s.apiPool)
	tr, err := s.repo.GetByID(ctx, q, transferID)
	if err != nil {
		return TransferResponse{}, err
	}

	fromAcc, err := s.accounts.GetByID(ctx, q, tr.FromAccountID)
	if err != nil {
		return TransferResponse{}, err
	}
	toAcc, err := s.accounts.GetByID(ctx, q, tr.ToAccountID)
	if err != nil {
		return TransferResponse{}, err
	}

	if !auth.CanViewAccount(actor, db.FromPGUUID(fromAcc.OwnerID)) &&
		!auth.CanViewAccount(actor, db.FromPGUUID(toAcc.OwnerID)) {
		return TransferResponse{}, auth.ErrForbidden
	}

	return toResponse(tr), nil
}

func (s *Service) onRetry() {
	if s.metrics != nil {
		s.metrics.DBTransactionRetryTotal.Inc()
	}
}

func validateTransferRequest(req *CreateTransferRequest) error {
	if req.FromAccountID == uuid.Nil || req.ToAccountID == uuid.Nil {
		return accounts.ErrAccountNotFound
	}
	if req.FromAccountID == req.ToAccountID {
		return ErrSameAccount
	}
	if req.AmountMinor <= 0 {
		return ledger.ErrInvalidAmount
	}
	req.Currency = strings.ToUpper(strings.TrimSpace(req.Currency))
	if len(req.Currency) != 3 {
		return ErrInvalidCurrency
	}
	return nil
}

func lockAccountsDeterministic(ctx context.Context, accRepo *accounts.Repository, q sqlcdb.Querier, a, b uuid.UUID) error {
	first, second := a, b
	if b.String() < a.String() {
		first, second = b, a
	}
	if _, err := accRepo.Lock(ctx, q, first); err != nil {
		return err
	}
	if first != second {
		if _, err := accRepo.Lock(ctx, q, second); err != nil {
			return err
		}
	}
	return nil
}
