-- name: InsertAuditLog :one
INSERT INTO audit_log (
    id, entity_type, entity_id, action, actor_id, actor_role, metadata
) VALUES (
    $1, $2, $3, $4, $5, $6, $7
)
RETURNING *;

-- name: ListAuditLogsByEntity :many
SELECT * FROM audit_log
WHERE entity_type = $1
  AND entity_id = $2
ORDER BY created_at ASC;
