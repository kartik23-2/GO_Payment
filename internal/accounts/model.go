package accounts

import (
	"errors"
	"time"

	"github.com/google/uuid"
)

var (
	ErrInvalidAccountType  = errors.New("invalid account_type")
	ErrInvalidAccountClass = errors.New("invalid account_class for account_type")
	ErrInvalidCurrency     = errors.New("currency must be a 3-letter ISO code")
	ErrAccountNotFound     = errors.New("account not found")
)

// CreateAccountRequest defines the payload for POST /v1/accounts.
type CreateAccountRequest struct {
	OwnerID     *uuid.UUID `json:"owner_id,omitempty"`
	AccountType string     `json:"account_type"`
	Currency    string     `json:"currency"`
	// Optional override for suspense accounts ('asset' or 'liability').
	AccountClass string `json:"account_class,omitempty"`
}

// AccountResponse is the API representation of an account.
type AccountResponse struct {
	ID            uuid.UUID  `json:"id"`
	OwnerID       *uuid.UUID `json:"owner_id,omitempty"`
	AccountType   string     `json:"account_type"`
	AccountClass  string     `json:"account_class"`
	NormalBalance string     `json:"normal_balance"`
	Currency      string     `json:"currency"`
	Status        string     `json:"status"`
	CreatedAt     time.Time  `json:"created_at"`
}

// AdminFundRequest defines the payload for POST /v1/admin/funding.
type AdminFundRequest struct {
	TargetAccountID   uuid.UUID `json:"target_account_id"`
	AmountMinor       int64     `json:"amount_minor"`
	Currency          string    `json:"currency"`
	ProviderReference string    `json:"provider_reference,omitempty"`
}
