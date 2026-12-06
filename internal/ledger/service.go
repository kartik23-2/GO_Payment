package ledger

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kartik/financial-infrastructure/internal/audit"
	"github.com/kartik/financial-infrastructure/internal/db"
	"github.com/kartik/financial-infrastructure/internal/db/sqlcdb"
	"github.com/kartik/financial-infrastructure/internal/reservations"
)

// Service orchestrates double-entry ledger postings, balance derivation, and simulated funding.
// It uses a dedicated ledgerPool backed by the least-privilege ledger_writer role.
type Service struct {
	apiPool      *pgxpool.Pool
	ledgerPool   *pgxpool.Pool
	repo         *Repository
	reservations *reservations.Repository
	audit        *audit.Repository
}

// NewService creates a ledger Service.
func NewService(apiPool, ledgerPool *pgxpool.Pool, repo *Repository, resRepo *reservations.Repository, auditRepo *audit.Repository) *Service {
	return &Service{
		apiPool:      apiPool,
		ledgerPool:   ledgerPool,
		repo:         repo,
		reservations: resRepo,
		audit:        auditRepo,
	}
}

// DeriveBalanceInTx computes posted and available balances using the supplied transactional Querier.
func (s *Service) DeriveBalanceInTx(ctx context.Context, q sqlcdb.Querier, account sqlcdb.Account) (BalanceSummary, error) {
	debitNet, err := q.GetAccountDebitNetBalance(ctx, account.ID)
	if err != nil {
		return BalanceSummary{}, fmt.Errorf("get debit net balance: %w", err)
	}

	posted, err := ComputeBalance(account.NormalBalance, debitNet)
	if err != nil {
		return BalanceSummary{}, err
	}

	reserved, err := s.reservations.ActiveAmount(ctx, q, account.ID)
	if err != nil {
		return BalanceSummary{}, fmt.Errorf("get active reserved amount: %w", err)
	}

	return BalanceSummary{
		AccountID:             account.ID,
		AccountClass:          account.AccountClass,
		NormalBalance:         account.NormalBalance,
		Currency:              account.Currency,
		PostedMinor:           posted,
		ReservedOutgoingMinor: reserved,
		AvailableMinor:        ComputeAvailable(posted, reserved),
	}, nil
}

// GetBalance fetches the posted and available balance for an account.
func (s *Service) GetBalance(ctx context.Context, accountID uuid.UUID) (BalanceSummary, error) {
	q := sqlcdb.New(s.apiPool)
	account, err := q.GetAccountByID(ctx, accountID)
	if err != nil {
		return BalanceSummary{}, err
	}
	return s.DeriveBalanceInTx(ctx, q, account)
}

// ListEntries returns paginated ledger entries for an account.
func (s *Service) ListEntries(ctx context.Context, accountID uuid.UUID, limit, offset int32) ([]sqlcdb.LedgerEntry, error) {
	q := sqlcdb.New(s.apiPool)
	return s.repo.ListByAccount(ctx, q, accountID, limit, offset)
}

// PostTransferEntries atomically posts balanced debit/credit entries for an existing pending transfer.
func (s *Service) PostTransferEntries(ctx context.Context, q sqlcdb.Querier, transferID, fromAccountID, toAccountID uuid.UUID, amountMinor int64) error {
	_, err := s.repo.PostBalancedEntries(ctx, q, transferID, []EntrySpec{
		{AccountID: fromAccountID, Direction: DirectionDebit, AmountMinor: amountMinor},
		{AccountID: toAccountID, Direction: DirectionCredit, AmountMinor: amountMinor},
	})
	return err
}

// FundAccount creates an opening or top-up funding transfer via double-entry accounting:
//
//	DEBIT  provider settlement asset account  (debit-normal, increases)
//	CREDIT target customer/merchant liability (credit-normal, increases)
func (s *Service) FundAccount(ctx context.Context, req FundRequest) (FundResult, error) {
	if req.AmountMinor <= 0 {
		return FundResult{}, ErrInvalidAmount
	}
	currency := strings.ToUpper(strings.TrimSpace(req.Currency))
	if len(currency) != 3 {
		return FundResult{}, ErrCurrencyMismatch
	}

	providerAccountID, err := s.EnsureProviderSettlementAccount(ctx, currency)
	if err != nil {
		return FundResult{}, fmt.Errorf("ensure provider settlement account: %w", err)
	}

	var result FundResult
	err = db.WithTx(ctx, s.ledgerPool, func(tx pgx.Tx) error {
		var txErr error
		result, txErr = s.FundAccountInTx(ctx, sqlcdb.New(tx), providerAccountID, FundRequest{
			TargetAccountID:   req.TargetAccountID,
			AmountMinor:       req.AmountMinor,
			Currency:          currency,
			ProviderReference: req.ProviderReference,
			ActorID:           req.ActorID,
			ActorRole:         req.ActorRole,
		})
		return txErr
	})
	if err != nil {
		return FundResult{}, err
	}

	return result, nil
}

// FundAccountInTx executes the double-entry funding posting inside the caller's ledger transaction.
func (s *Service) FundAccountInTx(ctx context.Context, q sqlcdb.Querier, providerAccountID uuid.UUID, req FundRequest) (FundResult, error) {
	if req.AmountMinor <= 0 {
		return FundResult{}, ErrInvalidAmount
	}
	currency := strings.ToUpper(strings.TrimSpace(req.Currency))
	if len(currency) != 3 {
		return FundResult{}, ErrCurrencyMismatch
	}

	// Lock target and provider accounts in deterministic UUID order to prevent deadlocks.
	if err := lockAccountsOrdered(ctx, q, providerAccountID, req.TargetAccountID); err != nil {
		return FundResult{}, err
	}

	target, err := q.GetAccountByID(ctx, req.TargetAccountID)
	if err != nil {
		return FundResult{}, fmt.Errorf("get target account: %w", err)
	}
	if target.Status != "active" {
		return FundResult{}, ErrAccountNotActive
	}
	if target.Currency != currency {
		return FundResult{}, ErrCurrencyMismatch
	}

	provRef := req.ProviderReference
	if provRef == "" {
		provRef = "fund_" + uuid.NewString()[:12]
	}

	var actorPtr *uuid.UUID
	var createdByPG = db.UUIDToPG(req.ActorID)
	if req.ActorID != uuid.Nil {
		idCopy := req.ActorID
		actorPtr = &idCopy
	}

	transferID := uuid.New()
	transfer, err := q.CreateTransfer(ctx, sqlcdb.CreateTransferParams{
		ID:                transferID,
		Kind:              "funding",
		FromAccountID:     providerAccountID,
		ToAccountID:       target.ID,
		AmountMinor:       req.AmountMinor,
		Currency:          currency,
		Status:            "pending",
		ProviderReference: db.ToPGText(provRef),
		CreatedBy:         createdByPG,
	})
	if err != nil {
		return FundResult{}, fmt.Errorf("create funding transfer: %w", err)
	}

	if err := s.PostTransferEntries(ctx, q, transfer.ID, providerAccountID, target.ID, req.AmountMinor); err != nil {
		return FundResult{}, err
	}

	posted, err := q.UpdateTransferStatus(ctx, sqlcdb.UpdateTransferStatusParams{
		ID:     transfer.ID,
		Status: "posted",
	})
	if err != nil {
		return FundResult{}, fmt.Errorf("mark funding transfer posted: %w", err)
	}

	if err := s.audit.Record(ctx, q, "transfer", transfer.ID, "funding.posted", actorPtr, req.ActorRole, map[string]any{
		"target_account_id":  target.ID,
		"amount_minor":       req.AmountMinor,
		"currency":           currency,
		"provider_reference": provRef,
	}); err != nil {
		return FundResult{}, err
	}

	outboxPayload, err := json.Marshal(map[string]any{
		"transfer_id": transfer.ID,
		"kind":        "funding",
		"amount":      req.AmountMinor,
		"currency":    currency,
	})
	if err != nil {
		return FundResult{}, err
	}

	if _, err := q.InsertOutboxEvent(ctx, sqlcdb.InsertOutboxEventParams{
		ID:            uuid.New(),
		EventType:     "transfer.posted",
		AggregateType: "transfer",
		AggregateID:   transfer.ID,
		Payload:       outboxPayload,
	}); err != nil {
		return FundResult{}, fmt.Errorf("insert funding outbox event: %w", err)
	}

	bal, err := s.DeriveBalanceInTx(ctx, q, target)
	if err != nil {
		return FundResult{}, err
	}

	return FundResult{
		TransferID: posted.ID,
		Status:     posted.Status,
		Balance:    bal,
		CreatedAt:  posted.CreatedAt,
	}, nil
}

// CheckInvariants inspects the entire ledger using the read-capable API pool.
func (s *Service) CheckInvariants(ctx context.Context) (InvariantReport, error) {
	return s.repo.CheckInvariants(ctx, sqlcdb.New(s.apiPool))
}

// EnsureProviderSettlementAccount finds or provisions the system asset account for a currency.
func (s *Service) EnsureProviderSettlementAccount(ctx context.Context, currency string) (uuid.UUID, error) {
	q := sqlcdb.New(s.apiPool)
	existing, err := q.GetSystemAccountByTypeAndCurrency(ctx, sqlcdb.GetSystemAccountByTypeAndCurrencyParams{
		AccountType:  "system",
		AccountClass: AccountClassAsset,
		Currency:     currency,
	})
	if err == nil {
		return existing.ID, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, err
	}

	created, err := q.CreateAccount(ctx, sqlcdb.CreateAccountParams{
		ID:            uuid.New(),
		AccountType:   "system",
		AccountClass:  AccountClassAsset,
		NormalBalance: NormalBalanceDebit,
		Currency:      currency,
		Status:        "active",
	})
	if err != nil {
		// Re-read in case of concurrent creation race.
		again, retryErr := q.GetSystemAccountByTypeAndCurrency(ctx, sqlcdb.GetSystemAccountByTypeAndCurrencyParams{
			AccountType:  "system",
			AccountClass: AccountClassAsset,
			Currency:     currency,
		})
		if retryErr == nil {
			return again.ID, nil
		}
		return uuid.Nil, err
	}
	return created.ID, nil
}

func lockAccountsOrdered(ctx context.Context, q sqlcdb.Querier, a, b uuid.UUID) error {
	first, second := a, b
	if b.String() < a.String() {
		first, second = b, a
	}
	if _, err := q.LockAccountForUpdate(ctx, first); err != nil {
		return fmt.Errorf("lock account %s: %w", first, err)
	}
	if first != second {
		if _, err := q.LockAccountForUpdate(ctx, second); err != nil {
			return fmt.Errorf("lock account %s: %w", second, err)
		}
	}
	return nil
}
