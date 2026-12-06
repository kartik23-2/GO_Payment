package ledger

import (
	"errors"
	"time"

	"github.com/google/uuid"
)

var (
	ErrUnbalancedEntries = errors.New("ledger entries are not balanced (sum debit != sum credit)")
	ErrInvalidEntryCount = errors.New("at least two ledger entries are required")
	ErrInvalidAmount     = errors.New("ledger entry amount must be strictly positive")
	ErrAccountNotActive  = errors.New("account is not active")
	ErrCurrencyMismatch  = errors.New("account currency does not match operation currency")
	ErrInsufficientFunds = errors.New("insufficient available funds")
)

// EntrySpec defines one leg of a balanced double-entry journal posting.
type EntrySpec struct {
	AccountID   uuid.UUID
	Direction   string
	AmountMinor int64
}

// BalanceSummary represents the ledger-derived posted balance and available balance for an account.
type BalanceSummary struct {
	AccountID             uuid.UUID `json:"account_id"`
	AccountClass          string    `json:"account_class"`
	NormalBalance         string    `json:"normal_balance"`
	Currency              string    `json:"currency"`
	PostedMinor           int64     `json:"posted_minor"`
	ReservedOutgoingMinor int64     `json:"reserved_outgoing_minor"`
	AvailableMinor        int64     `json:"available_minor"`
}

// FundRequest represents an admin-triggered external funding movement into an account.
type FundRequest struct {
	TargetAccountID   uuid.UUID `json:"target_account_id"`
	AmountMinor       int64     `json:"amount_minor"`
	Currency          string    `json:"currency"`
	ProviderReference string    `json:"provider_reference,omitempty"`
	ActorID           uuid.UUID `json:"-"`
	ActorRole         string    `json:"-"`
}

// FundResult returns the posted funding transfer and resulting target balance.
type FundResult struct {
	TransferID uuid.UUID      `json:"transfer_id"`
	Status     string         `json:"status"`
	Balance    BalanceSummary `json:"balance"`
	CreatedAt  time.Time      `json:"created_at"`
}

// InvariantReport summarizes global ledger integrity checks.
type InvariantReport struct {
	TotalDebits      int64 `json:"total_debits"`
	TotalCredits     int64 `json:"total_credits"`
	UnbalancedPosted int64 `json:"unbalanced_posted"`
	Balanced         bool  `json:"balanced"`
}
