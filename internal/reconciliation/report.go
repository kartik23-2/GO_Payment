package reconciliation

import (
	"time"

	"github.com/google/uuid"
)

// RunRequest triggers an ad-hoc or scheduled reconciliation comparison.
type RunRequest struct {
	PeriodStart     *time.Time       `json:"period_start,omitempty"`
	PeriodEnd       *time.Time       `json:"period_end,omitempty"`
	ProviderRecords []ProviderRecord `json:"provider_records,omitempty"`
}

// ReportItem is the JSON view of a single reconciliation line item.
type ReportItem struct {
	ID                  uuid.UUID  `json:"id"`
	TransferID          *uuid.UUID `json:"transfer_id,omitempty"`
	ProviderReference   string     `json:"provider_reference,omitempty"`
	DiscrepancyType     string     `json:"discrepancy_type"`
	InternalAmountMinor *int64     `json:"internal_amount_minor,omitempty"`
	ProviderAmountMinor *int64     `json:"provider_amount_minor,omitempty"`
	InternalStatus      string     `json:"internal_status,omitempty"`
	ProviderStatus      string     `json:"provider_status,omitempty"`
	ResolutionStatus    string     `json:"resolution_status"`
}

// Report represents a completed reconciliation run with summary counts and items.
type Report struct {
	RunID       uuid.UUID    `json:"run_id"`
	PeriodStart time.Time    `json:"period_start"`
	PeriodEnd   time.Time    `json:"period_end"`
	Status      string       `json:"status"`
	Summary     Summary      `json:"summary"`
	Items       []ReportItem `json:"items"`
	CreatedAt   time.Time    `json:"created_at"`
	CompletedAt *time.Time   `json:"completed_at,omitempty"`
}
