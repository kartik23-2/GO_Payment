-- name: InsertProviderEvent :one
INSERT INTO provider_events (
    event_id, provider_reference, transfer_id, status, amount_minor, currency, event_seq, payload, processing_status
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8, $9
)
ON CONFLICT (event_id) DO NOTHING
RETURNING *;

-- name: GetLatestProviderEventForTransfer :one
SELECT * FROM provider_events
WHERE transfer_id = $1
  AND processing_status = 'accepted'
ORDER BY event_seq DESC, received_at DESC
LIMIT 1;

-- name: CreateReconciliationRun :one
INSERT INTO reconciliation_runs (
    id, period_start, period_end, status
) VALUES (
    $1, $2, $3, 'running'
)
RETURNING *;

-- name: CompleteReconciliationRun :one
UPDATE reconciliation_runs
SET status = $2,
    summary = $3,
    completed_at = now()
WHERE id = $1
RETURNING *;

-- name: GetReconciliationRun :one
SELECT * FROM reconciliation_runs
WHERE id = $1;

-- name: InsertReconciliationItem :one
INSERT INTO reconciliation_items (
    id, run_id, transfer_id, provider_reference, discrepancy_type,
    internal_amount_minor, provider_amount_minor, internal_status, provider_status, resolution_status
) VALUES (
    $1, $2, $3, $4, $5,
    $6, $7, $8, $9, $10
)
RETURNING *;

-- name: ListReconciliationItemsByRun :many
SELECT * FROM reconciliation_items
WHERE run_id = $1
ORDER BY created_at ASC;
