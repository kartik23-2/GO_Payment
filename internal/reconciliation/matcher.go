package reconciliation

import "github.com/google/uuid"

const (
	DiscrepancyMatched           = "MATCHED"
	DiscrepancyMissingProvider   = "MISSING_PROVIDER"
	DiscrepancyUnknownProvider   = "UNKNOWN_PROVIDER"
	DiscrepancyAmountMismatch    = "AMOUNT_MISMATCH"
	DiscrepancyDuplicateProvider = "DUPLICATE_PROVIDER"
	DiscrepancyStatusMismatch    = "STATUS_MISMATCH"
)

// InternalRecord represents a settled/posted internal transfer for reconciliation.
type InternalRecord struct {
	TransferID  uuid.UUID
	AmountMinor int64
	Currency    string
	Status      string
}

// ProviderRecord represents an external provider settlement line.
type ProviderRecord struct {
	ProviderReference string
	TransferID        uuid.UUID
	AmountMinor       int64
	Currency          string
	Status            string
}

// DiscrepancyItem captures the classification result for one transfer or provider row.
type DiscrepancyItem struct {
	TransferID          *uuid.UUID
	ProviderReference   string
	DiscrepancyType     string
	InternalAmountMinor *int64
	ProviderAmountMinor *int64
	InternalStatus      string
	ProviderStatus      string
}

// Summary counts each classification outcome for a reconciliation run.
type Summary struct {
	TotalInternal     int `json:"total_internal"`
	TotalProvider     int `json:"total_provider"`
	Matched           int `json:"matched"`
	MissingProvider   int `json:"missing_provider"`
	UnknownProvider   int `json:"unknown_provider"`
	AmountMismatch    int `json:"amount_mismatch"`
	DuplicateProvider int `json:"duplicate_provider"`
	StatusMismatch    int `json:"status_mismatch"`
}

// Match compares internal ledger transfers against provider settlement rows deterministically.
func Match(internal []InternalRecord, provider []ProviderRecord) ([]DiscrepancyItem, Summary) {
	summary := Summary{
		TotalInternal: len(internal),
		TotalProvider: len(provider),
	}

	providerByTransfer := make(map[uuid.UUID][]ProviderRecord, len(provider))
	for _, p := range provider {
		providerByTransfer[p.TransferID] = append(providerByTransfer[p.TransferID], p)
	}

	internalByTransfer := make(map[uuid.UUID]InternalRecord, len(internal))
	items := make([]DiscrepancyItem, 0, len(internal)+len(provider))

	for _, inRec := range internal {
		internalByTransfer[inRec.TransferID] = inRec
		tid := inRec.TransferID
		inAmt := inRec.AmountMinor

		matches := providerByTransfer[inRec.TransferID]
		if len(matches) == 0 {
			summary.MissingProvider++
			items = append(items, DiscrepancyItem{
				TransferID:          &tid,
				DiscrepancyType:     DiscrepancyMissingProvider,
				InternalAmountMinor: &inAmt,
				InternalStatus:      inRec.Status,
			})
			continue
		}

		if len(matches) > 1 {
			for _, m := range matches {
				pAmt := m.AmountMinor
				summary.DuplicateProvider++
				items = append(items, DiscrepancyItem{
					TransferID:          &tid,
					ProviderReference:   m.ProviderReference,
					DiscrepancyType:     DiscrepancyDuplicateProvider,
					InternalAmountMinor: &inAmt,
					ProviderAmountMinor: &pAmt,
					InternalStatus:      inRec.Status,
					ProviderStatus:      m.Status,
				})
			}
			continue
		}

		p := matches[0]
		pAmt := p.AmountMinor
		if p.AmountMinor != inRec.AmountMinor || p.Currency != inRec.Currency {
			summary.AmountMismatch++
			items = append(items, DiscrepancyItem{
				TransferID:          &tid,
				ProviderReference:   p.ProviderReference,
				DiscrepancyType:     DiscrepancyAmountMismatch,
				InternalAmountMinor: &inAmt,
				ProviderAmountMinor: &pAmt,
				InternalStatus:      inRec.Status,
				ProviderStatus:      p.Status,
			})
			continue
		}

		if !statusesCompatible(inRec.Status, p.Status) {
			summary.StatusMismatch++
			items = append(items, DiscrepancyItem{
				TransferID:          &tid,
				ProviderReference:   p.ProviderReference,
				DiscrepancyType:     DiscrepancyStatusMismatch,
				InternalAmountMinor: &inAmt,
				ProviderAmountMinor: &pAmt,
				InternalStatus:      inRec.Status,
				ProviderStatus:      p.Status,
			})
			continue
		}

		summary.Matched++
		items = append(items, DiscrepancyItem{
			TransferID:          &tid,
			ProviderReference:   p.ProviderReference,
			DiscrepancyType:     DiscrepancyMatched,
			InternalAmountMinor: &inAmt,
			ProviderAmountMinor: &pAmt,
			InternalStatus:      inRec.Status,
			ProviderStatus:      p.Status,
		})
	}

	for _, p := range provider {
		if _, ok := internalByTransfer[p.TransferID]; ok {
			continue
		}
		tid := p.TransferID
		pAmt := p.AmountMinor
		summary.UnknownProvider++
		items = append(items, DiscrepancyItem{
			TransferID:          &tid,
			ProviderReference:   p.ProviderReference,
			DiscrepancyType:     DiscrepancyUnknownProvider,
			ProviderAmountMinor: &pAmt,
			ProviderStatus:      p.Status,
		})
	}

	return items, summary
}

func statusesCompatible(internalStatus, providerStatus string) bool {
	if internalStatus == "posted" || internalStatus == "reversed" {
		return providerStatus == "settled"
	}
	return internalStatus == providerStatus
}
