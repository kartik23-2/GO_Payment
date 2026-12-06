package accounts

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kartik/financial-infrastructure/internal/audit"
	"github.com/kartik/financial-infrastructure/internal/auth"
	"github.com/kartik/financial-infrastructure/internal/db"
	"github.com/kartik/financial-infrastructure/internal/db/sqlcdb"
	"github.com/kartik/financial-infrastructure/internal/ledger"
)

// Service implements account provisioning, authorization checks, and balance/entry queries.
type Service struct {
	apiPool *pgxpool.Pool
	repo    *Repository
	ledger  *ledger.Service
	audit   *audit.Repository
}

// NewService constructs an accounts Service.
func NewService(apiPool *pgxpool.Pool, repo *Repository, ledgerSvc *ledger.Service, auditRepo *audit.Repository) *Service {
	return &Service{
		apiPool: apiPool,
		repo:    repo,
		ledger:  ledgerSvc,
		audit:   auditRepo,
	}
}

// Create provisions a new ledger account with explicit accounting class and normal balance.
func (s *Service) Create(ctx context.Context, actor auth.Actor, req CreateAccountRequest) (AccountResponse, error) {
	currency := strings.ToUpper(strings.TrimSpace(req.Currency))
	if len(currency) != 3 {
		return AccountResponse{}, ErrInvalidCurrency
	}

	accountClass, normalBalance, err := resolveAccountingClassification(req.AccountType, req.AccountClass)
	if err != nil {
		return AccountResponse{}, err
	}

	var ownerID *uuid.UUID
	if actor.HasRole(auth.RoleAdmin) {
		ownerID = req.OwnerID
		if ownerID == nil && (req.AccountType == "user" || req.AccountType == "merchant") {
			uid := actor.UserID
			ownerID = &uid
		}
	} else {
		if req.AccountType != "user" && req.AccountType != "merchant" {
			return AccountResponse{}, auth.ErrForbidden
		}
		if req.OwnerID != nil && *req.OwnerID != actor.UserID {
			return AccountResponse{}, auth.ErrForbidden
		}
		uid := actor.UserID
		ownerID = &uid
	}

	var created sqlcdb.Account
	err = db.WithTx(ctx, s.apiPool, func(tx pgx.Tx) error {
		q := sqlcdb.New(tx)
		acc, err := s.repo.Create(ctx, q, sqlcdb.CreateAccountParams{
			ID:            uuid.New(),
			OwnerID:       db.ToPGUUID(ownerID),
			AccountType:   req.AccountType,
			AccountClass:  accountClass,
			NormalBalance: normalBalance,
			Currency:      currency,
			Status:        "active",
		})
		if err != nil {
			return err
		}

		if err := s.audit.Record(ctx, q, "account", acc.ID, "account.created", &actor.UserID, actor.PrimaryRole(), map[string]any{
			"account_type":   acc.AccountType,
			"account_class":  acc.AccountClass,
			"normal_balance": acc.NormalBalance,
			"currency":       acc.Currency,
		}); err != nil {
			return err
		}

		created = acc
		return nil
	})
	if err != nil {
		return AccountResponse{}, err
	}

	return toResponse(created), nil
}

// Get retrieves account metadata after verifying read authorization.
func (s *Service) Get(ctx context.Context, actor auth.Actor, accountID uuid.UUID) (AccountResponse, error) {
	acc, err := s.repo.GetByID(ctx, sqlcdb.New(s.apiPool), accountID)
	if err != nil {
		return AccountResponse{}, err
	}
	if !auth.CanViewAccount(actor, db.FromPGUUID(acc.OwnerID)) {
		return AccountResponse{}, auth.ErrForbidden
	}
	return toResponse(acc), nil
}

// GetBalance returns the ledger-derived posted balance and available balance for an account.
func (s *Service) GetBalance(ctx context.Context, actor auth.Actor, accountID uuid.UUID) (ledger.BalanceSummary, error) {
	acc, err := s.repo.GetByID(ctx, sqlcdb.New(s.apiPool), accountID)
	if err != nil {
		return ledger.BalanceSummary{}, err
	}
	if !auth.CanViewAccount(actor, db.FromPGUUID(acc.OwnerID)) {
		return ledger.BalanceSummary{}, auth.ErrForbidden
	}
	return s.ledger.GetBalance(ctx, accountID)
}

// ListEntries returns paginated ledger history for an account.
func (s *Service) ListEntries(ctx context.Context, actor auth.Actor, accountID uuid.UUID, limit, offset int32) ([]sqlcdb.LedgerEntry, error) {
	acc, err := s.repo.GetByID(ctx, sqlcdb.New(s.apiPool), accountID)
	if err != nil {
		return nil, err
	}
	if !auth.CanViewAccount(actor, db.FromPGUUID(acc.OwnerID)) {
		return nil, auth.ErrForbidden
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	return s.ledger.ListEntries(ctx, accountID, limit, offset)
}

func resolveAccountingClassification(accountType, requestedClass string) (string, string, error) {
	switch accountType {
	case "user", "merchant":
		return ledger.AccountClassLiability, ledger.NormalBalanceCredit, nil
	case "fees":
		return ledger.AccountClassRevenue, ledger.NormalBalanceCredit, nil
	case "system":
		if requestedClass == ledger.AccountClassLiability {
			return ledger.AccountClassLiability, ledger.NormalBalanceCredit, nil
		}
		return ledger.AccountClassAsset, ledger.NormalBalanceDebit, nil
	case "suspense":
		switch requestedClass {
		case "", ledger.AccountClassAsset:
			return ledger.AccountClassAsset, ledger.NormalBalanceDebit, nil
		case ledger.AccountClassLiability:
			return ledger.AccountClassLiability, ledger.NormalBalanceCredit, nil
		default:
			return "", "", fmt.Errorf("%w: %s", ErrInvalidAccountClass, requestedClass)
		}
	default:
		return "", "", fmt.Errorf("%w: %s", ErrInvalidAccountType, accountType)
	}
}
