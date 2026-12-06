package ledger

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/kartik/financial-infrastructure/internal/db/sqlcdb"
)

// Repository handles persistence of immutable double-entry ledger lines and balance queries.
type Repository struct{}

// NewRepository constructs a ledger Repository.
func NewRepository() *Repository {
	return &Repository{}
}

// PostBalancedEntries validates double-entry balance and inserts all legs sequentially in the given tx.
func (r *Repository) PostBalancedEntries(ctx context.Context, q sqlcdb.Querier, transferID uuid.UUID, specs []EntrySpec) ([]sqlcdb.LedgerEntry, error) {
	if len(specs) < 2 {
		return nil, ErrInvalidEntryCount
	}

	var debits, credits int64
	for _, s := range specs {
		if s.AmountMinor <= 0 {
			return nil, ErrInvalidAmount
		}
		switch s.Direction {
		case DirectionDebit:
			debits += s.AmountMinor
		case DirectionCredit:
			credits += s.AmountMinor
		default:
			return nil, fmt.Errorf("invalid direction %q", s.Direction)
		}
	}

	if debits <= 0 || debits != credits {
		return nil, ErrUnbalancedEntries
	}

	inserted := make([]sqlcdb.LedgerEntry, 0, len(specs))
	for i, s := range specs {
		entry, err := q.InsertLedgerEntry(ctx, sqlcdb.InsertLedgerEntryParams{
			ID:          uuid.New(),
			TransferID:  transferID,
			AccountID:   s.AccountID,
			Direction:   s.Direction,
			AmountMinor: s.AmountMinor,
			SequenceNo:  int32(i + 1),
		})
		if err != nil {
			return nil, fmt.Errorf("insert ledger entry seq %d: %w", i+1, err)
		}
		inserted = append(inserted, entry)
	}

	return inserted, nil
}

// ListByAccount returns paginated ledger history for an account.
func (r *Repository) ListByAccount(ctx context.Context, q sqlcdb.Querier, accountID uuid.UUID, limit, offset int32) ([]sqlcdb.LedgerEntry, error) {
	return q.ListLedgerEntriesByAccount(ctx, sqlcdb.ListLedgerEntriesByAccountParams{
		AccountID: accountID,
		Limit:     limit,
		Offset:    offset,
	})
}

// CheckInvariants verifies global debit == credit equality and zero unbalanced posted transfers.
func (r *Repository) CheckInvariants(ctx context.Context, q sqlcdb.Querier) (InvariantReport, error) {
	totals, err := q.GetGlobalLedgerTotals(ctx)
	if err != nil {
		return InvariantReport{}, fmt.Errorf("get global ledger totals: %w", err)
	}

	unbalanced, err := q.CountUnbalancedPostedTransfers(ctx)
	if err != nil {
		return InvariantReport{}, fmt.Errorf("count unbalanced posted transfers: %w", err)
	}

	return InvariantReport{
		TotalDebits:      totals.TotalDebits,
		TotalCredits:     totals.TotalCredits,
		UnbalancedPosted: unbalanced,
		Balanced:         totals.TotalDebits == totals.TotalCredits && unbalanced == 0,
	}, nil
}
