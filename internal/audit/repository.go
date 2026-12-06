package audit

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"

	"github.com/kartik/financial-infrastructure/internal/db"
	"github.com/kartik/financial-infrastructure/internal/db/sqlcdb"
)

// Repository appends and queries immutable audit_log records.
type Repository struct{}

// NewRepository creates an audit Repository.
func NewRepository() *Repository {
	return &Repository{}
}

// Record appends an immutable audit event within the caller's database transaction or connection.
func (r *Repository) Record(
	ctx context.Context,
	q sqlcdb.Querier,
	entityType string,
	entityID uuid.UUID,
	action string,
	actorID *uuid.UUID,
	actorRole string,
	metadata any,
) error {
	metaBytes := []byte("{}")
	if metadata != nil {
		b, err := json.Marshal(metadata)
		if err != nil {
			return fmt.Errorf("marshal audit metadata: %w", err)
		}
		metaBytes = b
	}

	_, err := q.InsertAuditLog(ctx, sqlcdb.InsertAuditLogParams{
		ID:         uuid.New(),
		EntityType: entityType,
		EntityID:   entityID,
		Action:     action,
		ActorID:    db.ToPGUUID(actorID),
		ActorRole:  db.ToPGText(actorRole),
		Metadata:   metaBytes,
	})
	if err != nil {
		return fmt.Errorf("insert audit log: %w", err)
	}
	return nil
}

// ListByEntity retrieves audit entries for a given entity ordered chronologically.
func (r *Repository) ListByEntity(ctx context.Context, q sqlcdb.Querier, entityType string, entityID uuid.UUID) ([]sqlcdb.AuditLog, error) {
	return q.ListAuditLogsByEntity(ctx, sqlcdb.ListAuditLogsByEntityParams{
		EntityType: entityType,
		EntityID:   entityID,
	})
}
