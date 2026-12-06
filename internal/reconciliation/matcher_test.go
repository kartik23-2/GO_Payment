package reconciliation

import (
	"testing"

	"github.com/google/uuid"
)

func TestMatchAllDiscrepancyClasses(t *testing.T) {
	idMatched := uuid.New()
	idMissing := uuid.New()
	idMismatch := uuid.New()
	idDuplicate := uuid.New()
	idStatus := uuid.New()
	idUnknown := uuid.New()

	internal := []InternalRecord{
		{TransferID: idMatched, AmountMinor: 5000, Currency: "INR", Status: "posted"},
		{TransferID: idMissing, AmountMinor: 3000, Currency: "INR", Status: "posted"},
		{TransferID: idMismatch, AmountMinor: 4000, Currency: "INR", Status: "posted"},
		{TransferID: idDuplicate, AmountMinor: 2000, Currency: "INR", Status: "posted"},
		{TransferID: idStatus, AmountMinor: 1000, Currency: "INR", Status: "posted"},
	}

	prov := []ProviderRecord{
		{ProviderReference: "p1", TransferID: idMatched, AmountMinor: 5000, Currency: "INR", Status: "settled"},
		{ProviderReference: "p2", TransferID: idMismatch, AmountMinor: 4500, Currency: "INR", Status: "settled"},
		{ProviderReference: "p3a", TransferID: idDuplicate, AmountMinor: 2000, Currency: "INR", Status: "settled"},
		{ProviderReference: "p3b", TransferID: idDuplicate, AmountMinor: 2000, Currency: "INR", Status: "settled"},
		{ProviderReference: "p4", TransferID: idStatus, AmountMinor: 1000, Currency: "INR", Status: "failed"},
		{ProviderReference: "p5", TransferID: idUnknown, AmountMinor: 9999, Currency: "INR", Status: "settled"},
	}

	_, summary := Match(internal, prov)

	if summary.Matched != 1 {
		t.Errorf("Matched = %d, want 1", summary.Matched)
	}
	if summary.MissingProvider != 1 {
		t.Errorf("MissingProvider = %d, want 1", summary.MissingProvider)
	}
	if summary.AmountMismatch != 1 {
		t.Errorf("AmountMismatch = %d, want 1", summary.AmountMismatch)
	}
	if summary.DuplicateProvider != 2 {
		t.Errorf("DuplicateProvider = %d, want 2", summary.DuplicateProvider)
	}
	if summary.StatusMismatch != 1 {
		t.Errorf("StatusMismatch = %d, want 1", summary.StatusMismatch)
	}
	if summary.UnknownProvider != 1 {
		t.Errorf("UnknownProvider = %d, want 1", summary.UnknownProvider)
	}
}
