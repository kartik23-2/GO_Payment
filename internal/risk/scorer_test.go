package risk

import (
	"testing"

	"github.com/google/uuid"
)

func TestScorerDecisions(t *testing.T) {
	scorer := NewScorer()

	low := scorer.Evaluate(EvaluationInput{
		TransferID:          uuid.New(),
		AmountMinor:         10_000,
		Velocity5m:          1,
		RedisAvailable:      true,
		HasPriorBeneficiary: true,
	})
	if low.Decision != DecisionAllow || low.Score >= 30 {
		t.Fatalf("expected allow (<30), got decision=%s score=%d", low.Decision, low.Score)
	}

	review := scorer.Evaluate(EvaluationInput{
		TransferID:          uuid.New(),
		AmountMinor:         460_000,
		Velocity5m:          1,
		RedisAvailable:      true,
		HasPriorBeneficiary: false,
		HighValueThreshold:  100_000,
	})
	if review.Decision != DecisionReview {
		t.Fatalf("expected review (30-69), got decision=%s score=%d", review.Decision, review.Score)
	}

	hold := scorer.Evaluate(EvaluationInput{
		TransferID:          uuid.New(),
		AmountMinor:         460_000,
		Velocity5m:          8,
		RedisAvailable:      true,
		HistoricalAvgMinor:  50_000,
		HasPriorBeneficiary: false,
		IsFirstSeenDevice:   true,
		HighValueThreshold:  100_000,
	})
	if hold.Decision != DecisionHold || hold.Score < 70 {
		t.Fatalf("expected hold (>=70), got decision=%s score=%d", hold.Decision, hold.Score)
	}

	redisDown := scorer.Evaluate(EvaluationInput{
		TransferID:          uuid.New(),
		AmountMinor:         150_000,
		RedisAvailable:      false,
		HasPriorBeneficiary: true,
		HighValueThreshold:  100_000,
	})
	if redisDown.Decision != DecisionReview {
		t.Fatalf("expected review fallback when Redis unavailable on high-value tx, got %s (score=%d)", redisDown.Decision, redisDown.Score)
	}
}
