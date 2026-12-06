-- name: CreateReservation :one
INSERT INTO reservations (
    id, transfer_id, account_id, amount_minor, status
) VALUES (
    $1, $2, $3, $4, 'active'
)
RETURNING *;

-- name: GetActiveReservedAmount :one
SELECT COALESCE(SUM(amount_minor), 0)::bigint AS reserved_minor
FROM reservations
WHERE account_id = $1
  AND status = 'active';

-- name: LockReservationByTransferID :one
SELECT * FROM reservations
WHERE transfer_id = $1
FOR UPDATE;

-- name: ConsumeReservation :one
UPDATE reservations
SET status = 'consumed',
    released_at = now()
WHERE id = $1
  AND status = 'active'
RETURNING *;

-- name: ReleaseReservation :one
UPDATE reservations
SET status = 'released',
    released_at = now()
WHERE id = $1
  AND status = 'active'
RETURNING *;
