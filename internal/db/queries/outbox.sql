-- name: InsertOutboxEvent :one
INSERT INTO outbox_events (
    id, event_type, aggregate_type, aggregate_id, payload
) VALUES (
    $1, $2, $3, $4, $5
)
RETURNING *;

-- name: ClaimUnpublishedOutboxEvents :many
SELECT * FROM outbox_events
WHERE published_at IS NULL
ORDER BY created_at ASC
FOR UPDATE SKIP LOCKED
LIMIT $1;

-- name: MarkOutboxEventPublished :exec
UPDATE outbox_events
SET published_at = now()
WHERE id = $1;

-- name: RecordOutboxPublishError :exec
UPDATE outbox_events
SET attempts = attempts + 1,
    last_error = $2
WHERE id = $1;

-- name: CountPendingOutboxEvents :one
SELECT COUNT(*)::bigint AS pending_count
FROM outbox_events
WHERE published_at IS NULL;

-- name: TryMarkEventProcessed :one
INSERT INTO processed_events (
    consumer_name, event_id
) VALUES (
    $1, $2
)
ON CONFLICT (consumer_name, event_id) DO NOTHING
RETURNING event_id;
