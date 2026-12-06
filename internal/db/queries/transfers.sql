-- name: CreateTransfer :one
INSERT INTO transfers (
    id, kind, parent_transfer_id, from_account_id, to_account_id,
    amount_minor, currency, status, request_hash, provider_reference, created_by
) VALUES (
    $1, $2, $3, $4, $5,
    $6, $7, $8, $9, $10, $11
)
RETURNING *;

-- name: GetTransferByID :one
SELECT * FROM transfers
WHERE id = $1;

-- name: LockTransferByID :one
SELECT * FROM transfers
WHERE id = $1
FOR UPDATE;

-- name: UpdateTransferStatus :one
UPDATE transfers
SET status = $2
WHERE id = $1
RETURNING *;

-- name: GetPostedRefundSum :one
SELECT COALESCE(SUM(amount_minor), 0)::bigint AS refunded_minor
FROM transfers
WHERE parent_transfer_id = $1
  AND kind = 'refund'
  AND status = 'posted';

-- name: CountRecentTransfersByAccount :one
SELECT COUNT(*)::bigint AS transfer_count
FROM transfers
WHERE from_account_id = $1
  AND created_at >= $2;

-- name: GetAverageTransferAmountByAccount :one
SELECT COALESCE(AVG(amount_minor), 0)::bigint AS avg_minor
FROM transfers
WHERE from_account_id = $1
  AND status = 'posted';

-- name: HasPriorTransferToBeneficiary :one
SELECT EXISTS(
    SELECT 1
    FROM transfers
    WHERE from_account_id = $1
      AND to_account_id = $2
      AND status = 'posted'
) AS exists_prior;

-- name: ListPostedTransfersInPeriod :many
SELECT * FROM transfers
WHERE status IN ('posted', 'reversed')
  AND kind IN ('transfer', 'funding', 'refund')
  AND created_at >= $1
  AND created_at <= $2
ORDER BY created_at ASC;
