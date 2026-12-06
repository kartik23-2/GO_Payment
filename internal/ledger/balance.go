package ledger

import "fmt"

const (
	NormalBalanceDebit  = "debit"
	NormalBalanceCredit = "credit"

	AccountClassAsset     = "asset"
	AccountClassLiability = "liability"
	AccountClassRevenue   = "revenue"
	AccountClassExpense   = "expense"

	DirectionDebit  = "debit"
	DirectionCredit = "credit"
)

// ComputeBalance converts a raw (total_debits - total_credits) value into the account's normal balance.
//
// Accounting convention:
//   - normal_balance = debit  (asset, expense)     => total_debits - total_credits
//   - normal_balance = credit (liability, revenue) => total_credits - total_debits
func ComputeBalance(normalBalance string, debitNetMinor int64) (int64, error) {
	switch normalBalance {
	case NormalBalanceDebit:
		return debitNetMinor, nil
	case NormalBalanceCredit:
		return -debitNetMinor, nil
	default:
		return 0, fmt.Errorf("unknown normal balance: %s", normalBalance)
	}
}

// ComputeAvailable computes spendable funds as posted balance minus active outgoing reservations.
func ComputeAvailable(postedMinor, reservedOutgoingMinor int64) int64 {
	return postedMinor - reservedOutgoingMinor
}
