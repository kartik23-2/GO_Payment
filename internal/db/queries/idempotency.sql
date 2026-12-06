-- name: ClaimIdempotencyKey :one
INSERT INTO idempotency_keys (
    scope, actor_id, key, request_hash, status
) VALUES (
    $1, $2, $3, $4, 'processing'
)
ON CONFLICT (scope, actor_id, key) DO NOTHING
RETURNING *;

-- name: GetIdempotencyKeyForUpdate :one
SELECT * FROM idempotency_keys
WHERE scope = $1
  AND actor_id = $2
  AND key = $3
FOR UPDATE;

-- name: CompleteIdempotencyKey :one
UPDATE idempotency_keys
SET status = 'completed',
    response_status = $4,
    response_body = $5,
    completed_at = now()
WHERE scope = $1
  AND actor_id = $2
  AND key = $3
RETURNING *;
