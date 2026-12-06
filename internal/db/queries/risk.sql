-- name: UpsertRiskAssessment :one
INSERT INTO risk_assessments (
    id, transfer_id, score, decision, reasons, phase
) VALUES (
    $1, $2, $3, $4, $5, $6
)
ON CONFLICT (transfer_id) DO UPDATE
SET score = EXCLUDED.score,
    decision = EXCLUDED.decision,
    reasons = EXCLUDED.reasons,
    phase = EXCLUDED.phase
RETURNING *;

-- name: GetRiskAssessmentByTransferID :one
SELECT * FROM risk_assessments
WHERE transfer_id = $1;

-- name: InsertReviewAction :one
INSERT INTO review_actions (
    id, transfer_id, assessment_id, reviewer_id, action, reason
) VALUES (
    $1, $2, $3, $4, $5, $6
)
RETURNING *;

-- name: ListPendingReviews :many
SELECT
    t.id AS transfer_id,
    t.from_account_id,
    t.to_account_id,
    t.amount_minor,
    t.currency,
    t.status AS transfer_status,
    t.created_at,
    ra.id AS assessment_id,
    ra.score,
    ra.decision,
    ra.reasons
FROM transfers t
JOIN risk_assessments ra ON ra.transfer_id = t.id
WHERE t.status = 'pending'
  AND ra.decision IN ('review', 'hold')
ORDER BY t.created_at ASC
LIMIT $1 OFFSET $2;
