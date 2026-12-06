package risk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"

	"github.com/kartik/financial-infrastructure/internal/db"
	"github.com/kartik/financial-infrastructure/internal/db/sqlcdb"
)

var (
	ErrAssessmentNotFound = errors.New("risk assessment not found")
	ErrRedisUnavailable   = errors.New("redis velocity store unavailable")
)

// PendingReviewItem represents an item in the manual review queue.
type PendingReviewItem struct {
	TransferID    uuid.UUID `json:"transfer_id"`
	FromAccountID uuid.UUID `json:"from_account_id"`
	ToAccountID   uuid.UUID `json:"to_account_id"`
	AmountMinor   int64     `json:"amount_minor"`
	Currency      string    `json:"currency"`
	Status        string    `json:"status"`
	AssessmentID  uuid.UUID `json:"assessment_id"`
	Score         int32     `json:"score"`
	Decision      string    `json:"decision"`
	Reasons       []Signal  `json:"reasons"`
	CreatedAt     time.Time `json:"created_at"`
}

// Repository manages risk assessments, review actions, and historical DB feature queries.
type Repository struct{}

// NewRepository constructs a risk Repository.
func NewRepository() *Repository {
	return &Repository{}
}

// SaveAssessment inserts or updates a transfer's risk assessment.
func (r *Repository) SaveAssessment(ctx context.Context, q sqlcdb.Querier, transferID uuid.UUID, a Assessment, phase string) (sqlcdb.RiskAssessment, error) {
	reasonsJSON, err := json.Marshal(a.Reasons)
	if err != nil {
		return sqlcdb.RiskAssessment{}, fmt.Errorf("marshal reasons: %w", err)
	}

	return q.UpsertRiskAssessment(ctx, sqlcdb.UpsertRiskAssessmentParams{
		ID:         uuid.New(),
		TransferID: transferID,
		Score:      int32(a.Score),
		Decision:   a.Decision,
		Reasons:    reasonsJSON,
		Phase:      phase,
	})
}

// GetByTransferID fetches a risk assessment by transfer ID.
func (r *Repository) GetByTransferID(ctx context.Context, q sqlcdb.Querier, transferID uuid.UUID) (sqlcdb.RiskAssessment, error) {
	ra, err := q.GetRiskAssessmentByTransferID(ctx, transferID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return sqlcdb.RiskAssessment{}, ErrAssessmentNotFound
		}
		return sqlcdb.RiskAssessment{}, err
	}
	return ra, nil
}

// RecordReviewAction appends an immutable reviewer action row.
func (r *Repository) RecordReviewAction(ctx context.Context, q sqlcdb.Querier, transferID uuid.UUID, assessmentID *uuid.UUID, reviewerID uuid.UUID, action, reason string) (sqlcdb.ReviewAction, error) {
	return q.InsertReviewAction(ctx, sqlcdb.InsertReviewActionParams{
		ID:           uuid.New(),
		TransferID:   transferID,
		AssessmentID: db.ToPGUUID(assessmentID),
		ReviewerID:   reviewerID,
		Action:       action,
		Reason:       reason,
	})
}

// ListPendingReviews returns pending transfers currently held for manual review.
func (r *Repository) ListPendingReviews(ctx context.Context, q sqlcdb.Querier, limit, offset int32) ([]PendingReviewItem, error) {
	rows, err := q.ListPendingReviews(ctx, sqlcdb.ListPendingReviewsParams{
		Limit:  limit,
		Offset: offset,
	})
	if err != nil {
		return nil, err
	}

	items := make([]PendingReviewItem, 0, len(rows))
	for _, row := range rows {
		var reasons []Signal
		if len(row.Reasons) > 0 {
			_ = json.Unmarshal(row.Reasons, &reasons)
		}
		items = append(items, PendingReviewItem{
			TransferID:    row.TransferID,
			FromAccountID: row.FromAccountID,
			ToAccountID:   row.ToAccountID,
			AmountMinor:   row.AmountMinor,
			Currency:      row.Currency,
			Status:        row.TransferStatus,
			AssessmentID:  row.AssessmentID,
			Score:         row.Score,
			Decision:      row.Decision,
			Reasons:       reasons,
			CreatedAt:     row.CreatedAt,
		})
	}
	return items, nil
}

// VelocityStore tracks short-lived per-account transfer velocity and seen devices in Redis.
// Redis is never financial truth; when unavailable, failOpen triggers a fallback to manual review.
type VelocityStore struct {
	redis    *redis.Client
	failOpen bool
}

// NewVelocityStore creates a Redis-backed VelocityStore.
func NewVelocityStore(client *redis.Client, failOpen bool) *VelocityStore {
	return &VelocityStore{redis: client, failOpen: failOpen}
}

// RecordAndGet5m increments the 5-minute counter for accountID and checks device novelty.
func (v *VelocityStore) RecordAndGet5m(ctx context.Context, accountID uuid.UUID, deviceID string) (count int64, firstSeenDevice bool, redisOK bool, err error) {
	if v.redis == nil {
		if v.failOpen {
			return 0, false, false, nil
		}
		return 0, false, false, ErrRedisUnavailable
	}

	velKey := fmt.Sprintf("risk:velocity:account:%s:5m", accountID.String())
	pipe := v.redis.TxPipeline()
	incr := pipe.Incr(ctx, velKey)
	pipe.Expire(ctx, velKey, 5*time.Minute)
	if _, execErr := pipe.Exec(ctx); execErr != nil {
		if v.failOpen {
			return 0, false, false, nil
		}
		return 0, false, false, fmt.Errorf("%w: %v", ErrRedisUnavailable, execErr)
	}

	count = incr.Val()

	if deviceID != "" {
		devKey := fmt.Sprintf("risk:devices:account:%s", accountID.String())
		added, devErr := v.redis.SAdd(ctx, devKey, deviceID).Result()
		if devErr == nil {
			_ = v.redis.Expire(ctx, devKey, 30*24*time.Hour).Err()
			firstSeenDevice = added == 1
		}
	}

	return count, firstSeenDevice, true, nil
}
