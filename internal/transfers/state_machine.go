package transfers

import "fmt"

const (
	StatusPending  = "pending"
	StatusPosted   = "posted"
	StatusFailed   = "failed"
	StatusReversed = "reversed"

	KindTransfer   = "transfer"
	KindFunding    = "funding"
	KindRefund     = "refund"
	KindAdjustment = "adjustment"
)

// CanTransition enforces the allowed transfer status state machine:
//   - pending -> posted | failed
//   - posted  -> reversed
func CanTransition(from, to string) bool {
	if from == to {
		return true
	}
	switch from {
	case StatusPending:
		return to == StatusPosted || to == StatusFailed
	case StatusPosted:
		return to == StatusReversed
	default:
		return false
	}
}

// ValidateTransition returns ErrIllegalTransition when a state change is invalid.
func ValidateTransition(from, to string) error {
	if !CanTransition(from, to) {
		return fmt.Errorf("%w: %s -> %s", ErrIllegalTransition, from, to)
	}
	return nil
}
