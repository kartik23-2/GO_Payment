package risk

import "github.com/google/uuid"

const (
	DecisionAllow  = "allow"
	DecisionReview = "review"
	DecisionHold   = "hold"
	DecisionReject = "reject"
)

// Signal captures a single risk rule evaluation and its weight contribution.
type Signal struct {
	Code   string         `json:"code"`
	Weight int            `json:"weight"`
	Detail map[string]any `json:"detail,omitempty"`
}

// Assessment is the result of scoring a transfer against the rule set.
type Assessment struct {
	Score    int      `json:"score"`
	Reasons  []Signal `json:"reasons"`
	Decision string   `json:"decision"`
}

// EvaluationInput contains the features evaluated by the deterministic risk rule engine.
type EvaluationInput struct {
	TransferID          uuid.UUID
	FromAccountID       uuid.UUID
	ToAccountID         uuid.UUID
	AmountMinor         int64
	Currency            string
	Velocity5m          int64
	RedisAvailable      bool
	HistoricalAvgMinor  int64
	HasPriorBeneficiary bool
	IsFirstSeenDevice   bool
	HighValueThreshold  int64
}

// Rule evaluates a single heuristic and returns an optional Signal.
type Rule func(in EvaluationInput) (Signal, bool)

// DefaultRules returns the baseline transparent portfolio risk heuristics.
// Note: These thresholds are educational project heuristics, not production fraud models.
func DefaultRules() []Rule {
	return []Rule{
		ruleVelocity5m,
		ruleAmountSpike,
		ruleNewBeneficiaryLargeAmount,
		ruleFirstSeenDevice,
		ruleStructuredNearThreshold,
		ruleRedisUnavailableHighValue,
	}
}

func ruleVelocity5m(in EvaluationInput) (Signal, bool) {
	if in.Velocity5m > 5 {
		return Signal{
			Code:   "VELOCITY_5M_EXCEEDED",
			Weight: 25,
			Detail: map[string]any{"count_5m": in.Velocity5m, "threshold": 5},
		}, true
	}
	return Signal{}, false
}

func ruleAmountSpike(in EvaluationInput) (Signal, bool) {
	if in.HistoricalAvgMinor > 0 && in.AmountMinor > 3*in.HistoricalAvgMinor {
		return Signal{
			Code:   "AMOUNT_ABOVE_3X_AVG",
			Weight: 20,
			Detail: map[string]any{"amount_minor": in.AmountMinor, "historical_avg_minor": in.HistoricalAvgMinor},
		}, true
	}
	return Signal{}, false
}

func ruleNewBeneficiaryLargeAmount(in EvaluationInput) (Signal, bool) {
	threshold := in.HighValueThreshold
	if threshold <= 0 {
		threshold = 100_000
	}
	if !in.HasPriorBeneficiary && in.AmountMinor >= threshold {
		return Signal{
			Code:   "NEW_BENEFICIARY_LARGE_AMOUNT",
			Weight: 20,
			Detail: map[string]any{"amount_minor": in.AmountMinor, "threshold": threshold},
		}, true
	}
	return Signal{}, false
}

func ruleFirstSeenDevice(in EvaluationInput) (Signal, bool) {
	if in.IsFirstSeenDevice {
		return Signal{
			Code:   "FIRST_SEEN_DEVICE",
			Weight: 15,
		}, true
	}
	return Signal{}, false
}

func ruleStructuredNearThreshold(in EvaluationInput) (Signal, bool) {
	if (in.AmountMinor >= 450_000 && in.AmountMinor < 500_000) ||
		(in.AmountMinor >= 900_000 && in.AmountMinor < 1_000_000) {
		return Signal{
			Code:   "STRUCTURED_NEAR_THRESHOLD",
			Weight: 15,
			Detail: map[string]any{"amount_minor": in.AmountMinor},
		}, true
	}
	return Signal{}, false
}

func ruleRedisUnavailableHighValue(in EvaluationInput) (Signal, bool) {
	threshold := in.HighValueThreshold
	if threshold <= 0 {
		threshold = 100_000
	}
	if !in.RedisAvailable && in.AmountMinor >= threshold {
		return Signal{
			Code:   "REDIS_UNAVAILABLE_FALLBACK_REVIEW",
			Weight: 30,
			Detail: map[string]any{"amount_minor": in.AmountMinor, "threshold": threshold},
		}, true
	}
	return Signal{}, false
}
