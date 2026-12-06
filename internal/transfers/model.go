package transfers

import (
	"errors"
	"time"

	"github.com/google/uuid"
)

var (
	ErrTransferNotFound       = errors.New("transfer not found")
	ErrSameAccount            = errors.New("from_account_id and to_account_id must differ")
	ErrIllegalTransition      = errors.New("illegal transfer status transition")
	ErrTransferNotRefundable  = errors.New("transfer is not in a refundable state")
	ErrRefundExceedsRemaining = errors.New("refund amount exceeds remaining refundable amount")
	ErrInvalidCurrency        = errors.New("currency must be a 3-letter ISO code")
)

// CreateTransferRequest defines the HTTP/service input for POST /v1/transfers.
type CreateTransferRequest struct {
	FromAccountID uuid.UUID `json:"from_account_id"`
	ToAccountID   uuid.UUID `json:"to_account_id"`
	AmountMinor   int64     `json:"amount_minor"`
	Currency      string    `json:"currency"`
	DeviceID      string    `json:"device_id,omitempty"`
}

// CreateRefundRequest defines the HTTP/service input for POST /v1/transfers/:id/refunds.
type CreateRefundRequest struct {
	AmountMinor int64  `json:"amount_minor"`
	Reason      string `json:"reason,omitempty"`
}

// TransferResponse is the public JSON view of a transfer.
type TransferResponse struct {
	ID                uuid.UUID  `json:"id"`
	Kind              string     `json:"kind"`
	ParentTransferID  *uuid.UUID `json:"parent_transfer_id,omitempty"`
	FromAccountID     uuid.UUID  `json:"from_account_id"`
	ToAccountID       uuid.UUID  `json:"to_account_id"`
	AmountMinor       int64      `json:"amount_minor"`
	Currency          string     `json:"currency"`
	Status            string     `json:"status"`
	ProviderReference string     `json:"provider_reference,omitempty"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
}
