package reconciliation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kartik/financial-infrastructure/internal/audit"
	"github.com/kartik/financial-infrastructure/internal/db"
	"github.com/kartik/financial-infrastructure/internal/db/sqlcdb"
	"github.com/kartik/financial-infrastructure/internal/observability"
	"github.com/kartik/financial-infrastructure/internal/provider"
)

var ErrRunNotFound = errors.New("reconciliation run not found")

// Service compares internal posted/reversed transfers against external provider settlements
// using the least-privilege reconciliation_worker PostgreSQL role.
type Service struct {
	reconcilerPool *pgxpool.Pool
	providerClient *provider.Client
	audit          *audit.Repository
	metrics        *observability.Metrics
}

// NewService creates a reconciliation Service.
func NewService(
	reconcilerPool *pgxpool.Pool,
	providerClient *provider.Client,
	auditRepo *audit.Repository,
	metrics *observability.Metrics,
) *Service {
	return &Service{
		reconcilerPool: reconcilerPool,
		providerClient: providerClient,
		audit:          auditRepo,
		metrics:        metrics,
	}
}

// Run executes a reconciliation comparison for [periodStart, periodEnd] and persists the report.
// If providerRecords is nil, it fetches settlements from the configured providerClient.
func (s *Service) Run(ctx context.Context, periodStart, periodEnd time.Time, providerRecords []ProviderRecord) (Report, error) {
	if providerRecords == nil && s.providerClient != nil {
		rows, err := s.providerClient.FetchSettlementsCSV(ctx)
		if err != nil {
			return Report{}, fmt.Errorf("fetch provider settlements: %w", err)
		}
		providerRecords = make([]ProviderRecord, 0, len(rows))
		for _, r := range rows {
			providerRecords = append(providerRecords, ProviderRecord{
				ProviderReference: r.ProviderReference,
				TransferID:        r.TransferID,
				AmountMinor:       r.AmountMinor,
				Currency:          r.Currency,
				Status:            r.Status,
			})
		}
	}

	var report Report
	err := db.WithTx(ctx, s.reconcilerPool, func(tx pgx.Tx) error {
		q := sqlcdb.New(tx)

		runID := uuid.New()
		run, err := q.CreateReconciliationRun(ctx, sqlcdb.CreateReconciliationRunParams{
			ID:          runID,
			PeriodStart: periodStart,
			PeriodEnd:   periodEnd,
		})
		if err != nil {
			return fmt.Errorf("create reconciliation run: %w", err)
		}

		transfers, err := q.ListPostedTransfersInPeriod(ctx, sqlcdb.ListPostedTransfersInPeriodParams{
			CreatedAt:   periodStart,
			CreatedAt_2: periodEnd,
		})
		if err != nil {
			return fmt.Errorf("list posted transfers: %w", err)
		}

		internal := make([]InternalRecord, 0, len(transfers))
		for _, t := range transfers {
			internal = append(internal, InternalRecord{
				TransferID:  t.ID,
				AmountMinor: t.AmountMinor,
				Currency:    t.Currency,
				Status:      t.Status,
			})
		}

		items, summary := Match(internal, providerRecords)
		reportItems := make([]ReportItem, 0, len(items))

		for _, item := range items {
			resStatus := "open"
			if item.DiscrepancyType == DiscrepancyMatched {
				resStatus = "resolved"
			} else if s.metrics != nil {
				s.metrics.ReconciliationDiscrepancies.WithLabelValues(item.DiscrepancyType).Inc()
			}

			saved, err := q.InsertReconciliationItem(ctx, sqlcdb.InsertReconciliationItemParams{
				ID:                  uuid.New(),
				RunID:               run.ID,
				TransferID:          db.ToPGUUID(item.TransferID),
				ProviderReference:   db.ToPGText(item.ProviderReference),
				DiscrepancyType:     item.DiscrepancyType,
				InternalAmountMinor: db.ToPGInt8(item.InternalAmountMinor),
				ProviderAmountMinor: db.ToPGInt8(item.ProviderAmountMinor),
				InternalStatus:      db.ToPGText(item.InternalStatus),
				ProviderStatus:      db.ToPGText(item.ProviderStatus),
				ResolutionStatus:    resStatus,
			})
			if err != nil {
				return fmt.Errorf("insert reconciliation item: %w", err)
			}

			reportItems = append(reportItems, toReportItem(saved))
		}

		summaryBytes, err := json.Marshal(summary)
		if err != nil {
			return err
		}

		completed, err := q.CompleteReconciliationRun(ctx, sqlcdb.CompleteReconciliationRunParams{
			ID:      run.ID,
			Status:  "completed",
			Summary: summaryBytes,
		})
		if err != nil {
			return fmt.Errorf("complete reconciliation run: %w", err)
		}

		if err := s.audit.Record(ctx, q, "reconciliation_run", run.ID, "reconciliation.completed", nil, "reconciliation-worker", summary); err != nil {
			return err
		}

		var completedAt *time.Time
		if completed.CompletedAt.Valid {
			t := completed.CompletedAt.Time
			completedAt = &t
		}

		report = Report{
			RunID:       completed.ID,
			PeriodStart: completed.PeriodStart,
			PeriodEnd:   completed.PeriodEnd,
			Status:      completed.Status,
			Summary:     summary,
			Items:       reportItems,
			CreatedAt:   completed.CreatedAt,
			CompletedAt: completedAt,
		}
		return nil
	})
	if err != nil {
		return Report{}, err
	}

	return report, nil
}

// GetReport retrieves a persisted reconciliation run and all of its classified items.
func (s *Service) GetReport(ctx context.Context, runID uuid.UUID) (Report, error) {
	q := sqlcdb.New(s.reconcilerPool)
	run, err := q.GetReconciliationRun(ctx, runID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Report{}, ErrRunNotFound
		}
		return Report{}, err
	}

	items, err := q.ListReconciliationItemsByRun(ctx, runID)
	if err != nil {
		return Report{}, err
	}

	var summary Summary
	if len(run.Summary) > 0 {
		_ = json.Unmarshal(run.Summary, &summary)
	}

	reportItems := make([]ReportItem, 0, len(items))
	for _, it := range items {
		reportItems = append(reportItems, toReportItem(it))
	}

	var completedAt *time.Time
	if run.CompletedAt.Valid {
		t := run.CompletedAt.Time
		completedAt = &t
	}

	return Report{
		RunID:       run.ID,
		PeriodStart: run.PeriodStart,
		PeriodEnd:   run.PeriodEnd,
		Status:      run.Status,
		Summary:     summary,
		Items:       reportItems,
		CreatedAt:   run.CreatedAt,
		CompletedAt: completedAt,
	}, nil
}

func toReportItem(it sqlcdb.ReconciliationItem) ReportItem {
	var inAmt, provAmt *int64
	if it.InternalAmountMinor.Valid {
		v := it.InternalAmountMinor.Int64
		inAmt = &v
	}
	if it.ProviderAmountMinor.Valid {
		v := it.ProviderAmountMinor.Int64
		provAmt = &v
	}

	return ReportItem{
		ID:                  it.ID,
		TransferID:          db.FromPGUUID(it.TransferID),
		ProviderReference:   it.ProviderReference.String,
		DiscrepancyType:     it.DiscrepancyType,
		InternalAmountMinor: inAmt,
		ProviderAmountMinor: provAmt,
		InternalStatus:      it.InternalStatus.String,
		ProviderStatus:      it.ProviderStatus.String,
		ResolutionStatus:    it.ResolutionStatus,
	}
}
