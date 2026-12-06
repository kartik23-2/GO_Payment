package risk

// Scorer evaluates a transfer against a configured set of risk rules.
type Scorer struct {
	rules []Rule
}

// NewScorer constructs a Scorer with DefaultRules if none are passed.
func NewScorer(rules ...Rule) *Scorer {
	if len(rules) == 0 {
		rules = DefaultRules()
	}
	return &Scorer{rules: rules}
}

// Evaluate aggregates rule weights into a clamped [0, 100] score and decision.
// Decision bands:
//   - 0-29:  allow
//   - 30-69: review
//   - 70-100: hold
func (s *Scorer) Evaluate(in EvaluationInput) Assessment {
	score := 0
	reasons := make([]Signal, 0)

	for _, r := range s.rules {
		if sig, matched := r(in); matched {
			score += sig.Weight
			reasons = append(reasons, sig)
		}
	}

	if score > 100 {
		score = 100
	}

	decision := DecisionAllow
	switch {
	case score >= 70:
		decision = DecisionHold
	case score >= 30:
		decision = DecisionReview
	}

	return Assessment{
		Score:    score,
		Reasons:  reasons,
		Decision: decision,
	}
}
