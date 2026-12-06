package accounts

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/kartik/financial-infrastructure/internal/db"
	"github.com/kartik/financial-infrastructure/internal/db/sqlcdb"
)

// Repository persists and retrieves account records.
type Repository struct{}

// NewRepository constructs an accounts Repository.
func NewRepository() *Repository {
	return &Repository{}
}

// Create inserts a new account record.
func (r *Repository) Create(ctx context.Context, q sqlcdb.Querier, arg sqlcdb.CreateAccountParams) (sqlcdb.Account, error) {
	acc, err := q.CreateAccount(ctx, arg)
	if err != nil {
		return sqlcdb.Account{}, fmt.Errorf("create account: %w", err)
	}
	return acc, nil
}

// GetByID fetches an account by ID.
func (r *Repository) GetByID(ctx context.Context, q sqlcdb.Querier, id uuid.UUID) (sqlcdb.Account, error) {
	acc, err := q.GetAccountByID(ctx, id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return sqlcdb.Account{}, ErrAccountNotFound
		}
		return sqlcdb.Account{}, fmt.Errorf("get account: %w", err)
	}
	return acc, nil
}

// Lock locks an account row with SELECT ... FOR UPDATE inside a transaction.
func (r *Repository) Lock(ctx context.Context, q sqlcdb.Querier, id uuid.UUID) (sqlcdb.Account, error) {
	acc, err := q.LockAccountForUpdate(ctx, id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return sqlcdb.Account{}, ErrAccountNotFound
		}
		return sqlcdb.Account{}, fmt.Errorf("lock account: %w", err)
	}
	return acc, nil
}

func toResponse(a sqlcdb.Account) AccountResponse {
	return AccountResponse{
		ID:            a.ID,
		OwnerID:       db.FromPGUUID(a.OwnerID),
		AccountType:   a.AccountType,
		AccountClass:  a.AccountClass,
		NormalBalance: a.NormalBalance,
		Currency:      a.Currency,
		Status:        a.Status,
		CreatedAt:     a.CreatedAt,
	}
}
