package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v5"
	"github.com/redis/go-redis/v9"

	"github.com/kartik/financial-infrastructure/internal/accounts"
	"github.com/kartik/financial-infrastructure/internal/audit"
	"github.com/kartik/financial-infrastructure/internal/auth"
	"github.com/kartik/financial-infrastructure/internal/db"
	"github.com/kartik/financial-infrastructure/internal/db/sqlcdb"
	"github.com/kartik/financial-infrastructure/internal/idempotency"
	"github.com/kartik/financial-infrastructure/internal/ledger"
	"github.com/kartik/financial-infrastructure/internal/observability"
	"github.com/kartik/financial-infrastructure/internal/outbox"
	"github.com/kartik/financial-infrastructure/internal/provider"
	"github.com/kartik/financial-infrastructure/internal/reconciliation"
	"github.com/kartik/financial-infrastructure/internal/reservations"
	"github.com/kartik/financial-infrastructure/internal/risk"
	"github.com/kartik/financial-infrastructure/internal/transfers"
)

type testHarness struct {
	adminPool      *pgxpool.Pool
	apiPool        *pgxpool.Pool
	ledgerPool     *pgxpool.Pool
	riskPool       *pgxpool.Pool
	reconcilerPool *pgxpool.Pool
	rdb            *redis.Client
	accSvc         *accounts.Service
	ledgerSvc      *ledger.Service
	trSvc          *transfers.Service
	reconSvc       *reconciliation.Service
	riskWorker     *risk.Worker
	workflowWorker *transfers.WorkflowWorker
	outboxRepo     *outbox.Repository
	auditRepo      *audit.Repository
	webhookHandler *provider.WebhookHandler
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func newTestHarness(t *testing.T) *testHarness {
	t.Helper()
	ctx := context.Background()

	adminDSN := envOr("DATABASE_URL", "postgres://postgres:postgres@localhost:5434/finance?sslmode=disable")
	apiDSN := envOr("API_DATABASE_URL", "postgres://api_user:api_password@localhost:5434/finance?sslmode=disable")
	ledgerDSN := envOr("LEDGER_DATABASE_URL", "postgres://ledger_writer:ledger_password@localhost:5434/finance?sslmode=disable")
	riskDSN := envOr("RISK_DATABASE_URL", "postgres://risk_worker:risk_password@localhost:5434/finance?sslmode=disable")
	reconDSN := envOr("RECONCILER_DATABASE_URL", "postgres://reconciliation_worker:reconciler_password@localhost:5434/finance?sslmode=disable")
	redisAddr := envOr("REDIS_ADDR", "localhost:6380")

	mustPool := func(dsn string) *pgxpool.Pool {
		p, err := db.NewPool(ctx, dsn)
		if err != nil {
			t.Skipf("skipping integration test; database unavailable (%s): %v", dsn, err)
		}
		t.Cleanup(p.Close)
		return p
	}

	adminPool := mustPool(adminDSN)
	apiPool := mustPool(apiDSN)
	ledgerPool := mustPool(ledgerDSN)
	riskPool := mustPool(riskDSN)
	reconcilerPool := mustPool(reconDSN)

	// Reset tables cleanly in reverse FK order before each integration test.
	_, err := adminPool.Exec(ctx, `
		TRUNCATE TABLE
			reconciliation_items,
			reconciliation_runs,
			balance_snapshots,
			provider_events,
			review_actions,
			risk_assessments,
			processed_events,
			outbox_events,
			audit_log,
			idempotency_keys,
			reservations,
			ledger_entries,
			transfers,
			accounts
		CASCADE;
	`)
	if err != nil {
		t.Fatalf("reset tables: %v", err)
	}

	rdb := redis.NewClient(&redis.Options{Addr: redisAddr})
	t.Cleanup(func() { _ = rdb.Close() })
	if err := rdb.FlushDB(ctx).Err(); err != nil {
		t.Logf("redis unavailable for integration test (fail-open active): %v", err)
		rdb = nil
	}

	logger := observability.NewLogger("integration-test", "error")
	metrics := observability.NewMetrics()
	auditRepo := audit.NewRepository()
	resRepo := reservations.NewRepository()
	accRepo := accounts.NewRepository()
	ledgerRepo := ledger.NewRepository()
	idemRepo := idempotency.NewRepository()
	trRepo := transfers.NewRepository()
	outboxRepo := outbox.NewRepository()
	riskRepo := risk.NewRepository()

	ledgerSvc := ledger.NewService(apiPool, ledgerPool, ledgerRepo, resRepo, auditRepo)
	accSvc := accounts.NewService(apiPool, accRepo, ledgerSvc, auditRepo)
	trSvc := transfers.NewService(apiPool, ledgerPool, trRepo, accRepo, ledgerSvc, resRepo, idemRepo, auditRepo, metrics)
	reconSvc := reconciliation.NewService(reconcilerPool, nil, auditRepo, metrics)
	riskWorker := risk.NewWorker(riskPool, riskRepo, risk.NewVelocityStore(rdb, true), risk.NewScorer(), outboxRepo, auditRepo, logger, metrics)
	workflowWorker := transfers.NewWorkflowWorker(ledgerPool, trSvc, outboxRepo, logger)
	webhookHandler := provider.NewWebhookHandler(apiPool, "test-secret", auditRepo)

	return &testHarness{
		adminPool:      adminPool,
		apiPool:        apiPool,
		ledgerPool:     ledgerPool,
		riskPool:       riskPool,
		reconcilerPool: reconcilerPool,
		rdb:            rdb,
		accSvc:         accSvc,
		ledgerSvc:      ledgerSvc,
		trSvc:          trSvc,
		reconSvc:       reconSvc,
		riskWorker:     riskWorker,
		workflowWorker: workflowWorker,
		outboxRepo:     outboxRepo,
		auditRepo:      auditRepo,
		webhookHandler: webhookHandler,
	}
}

func TestAccountsFundingAndBalancedTransferLifecycle(t *testing.T) {
	h := newTestHarness(t)
	ctx := context.Background()

	adminActor := auth.Actor{UserID: uuid.New(), Roles: []string{auth.RoleAdmin}}
	aliceID := uuid.New()
	bobID := uuid.New()
	aliceActor := auth.Actor{UserID: aliceID, Roles: []string{auth.RoleCustomer}}
	bobActor := auth.Actor{UserID: bobID, Roles: []string{auth.RoleCustomer}}

	aliceAcc, err := h.accSvc.Create(ctx, aliceActor, accounts.CreateAccountRequest{
		AccountType: "user",
		Currency:    "INR",
	})
	if err != nil {
		t.Fatalf("create alice account: %v", err)
	}
	bobAcc, err := h.accSvc.Create(ctx, bobActor, accounts.CreateAccountRequest{
		AccountType: "user",
		Currency:    "INR",
	})
	if err != nil {
		t.Fatalf("create bob account: %v", err)
	}

	// Fund Alice with ₹1,000 (100000 paise)
	fundRes, err := h.ledgerSvc.FundAccount(ctx, ledger.FundRequest{
		TargetAccountID: aliceAcc.ID,
		AmountMinor:     100_000,
		Currency:        "INR",
		ActorID:         adminActor.UserID,
		ActorRole:       auth.RoleAdmin,
	})
	if err != nil {
		t.Fatalf("fund alice: %v", err)
	}
	if fundRes.Balance.PostedMinor != 100_000 || fundRes.Balance.AvailableMinor != 100_000 {
		t.Fatalf("unexpected alice balance after funding: %+v", fundRes.Balance)
	}

	// Alice initiates pending transfer of ₹400 (40000 paise) to Bob
	outcome, err := h.trSvc.CreatePendingTransfer(ctx, aliceActor, "tx-life-1", transfers.CreateTransferRequest{
		FromAccountID: aliceAcc.ID,
		ToAccountID:   bobAcc.ID,
		AmountMinor:   40_000,
		Currency:      "INR",
	})
	if err != nil {
		t.Fatalf("create pending transfer: %v", err)
	}
	if outcome.Response.Status != transfers.StatusPending {
		t.Fatalf("expected pending, got %s", outcome.Response.Status)
	}

	// While pending, Alice's posted is still 100,000 but available is 60,000!
	aliceBal, err := h.ledgerSvc.GetBalance(ctx, aliceAcc.ID)
	if err != nil {
		t.Fatalf("get alice balance: %v", err)
	}
	if aliceBal.PostedMinor != 100_000 || aliceBal.ReservedOutgoingMinor != 40_000 || aliceBal.AvailableMinor != 60_000 {
		t.Fatalf("unexpected pending reservation balance: %+v", aliceBal)
	}

	// Simulate risk allow + workflow posting
	posted, err := h.trSvc.PostPendingTransfer(ctx, outcome.Response.ID, nil, "system-worker")
	if err != nil {
		t.Fatalf("post pending transfer: %v", err)
	}
	if posted.Status != transfers.StatusPosted {
		t.Fatalf("expected posted, got %s", posted.Status)
	}

	aliceBalAfter, _ := h.ledgerSvc.GetBalance(ctx, aliceAcc.ID)
	bobBalAfter, _ := h.ledgerSvc.GetBalance(ctx, bobAcc.ID)
	if aliceBalAfter.PostedMinor != 60_000 || aliceBalAfter.AvailableMinor != 60_000 || aliceBalAfter.ReservedOutgoingMinor != 0 {
		t.Fatalf("unexpected alice balance after post: %+v", aliceBalAfter)
	}
	if bobBalAfter.PostedMinor != 40_000 || bobBalAfter.AvailableMinor != 40_000 {
		t.Fatalf("unexpected bob balance after post: %+v", bobBalAfter)
	}

	inv, err := h.ledgerSvc.CheckInvariants(ctx)
	if err != nil || !inv.Balanced {
		t.Fatalf("ledger invariants violated: inv=%+v err=%v", inv, err)
	}
}

func TestIdempotencyStormAndHashMismatch(t *testing.T) {
	h := newTestHarness(t)
	ctx := context.Background()

	adminActor := auth.Actor{UserID: uuid.New(), Roles: []string{auth.RoleAdmin}}
	aliceActor := auth.Actor{UserID: uuid.New(), Roles: []string{auth.RoleCustomer}}
	bobActor := auth.Actor{UserID: uuid.New(), Roles: []string{auth.RoleCustomer}}

	aliceAcc, _ := h.accSvc.Create(ctx, aliceActor, accounts.CreateAccountRequest{AccountType: "user", Currency: "INR"})
	bobAcc, _ := h.accSvc.Create(ctx, bobActor, accounts.CreateAccountRequest{AccountType: "user", Currency: "INR"})
	_, err := h.ledgerSvc.FundAccount(ctx, ledger.FundRequest{
		TargetAccountID: aliceAcc.ID,
		AmountMinor:     500_000,
		Currency:        "INR",
		ActorID:         adminActor.UserID,
		ActorRole:       auth.RoleAdmin,
	})
	if err != nil {
		t.Fatalf("fund: %v", err)
	}

	req := transfers.CreateTransferRequest{
		FromAccountID: aliceAcc.ID,
		ToAccountID:   bobAcc.ID,
		AmountMinor:   25_000,
		Currency:      "INR",
	}

	const workers = 50
	var wg sync.WaitGroup
	results := make(chan transfers.CreateOutcome, workers)
	errs := make(chan error, workers)

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out, callErr := h.trSvc.CreatePendingTransfer(ctx, aliceActor, "retry-storm-key-1", req)
			if callErr != nil {
				errs <- callErr
				return
			}
			results <- out
		}()
	}
	wg.Wait()
	close(results)
	close(errs)

	for callErr := range errs {
		t.Fatalf("unexpected error in idempotency storm: %v", callErr)
	}

	createdCount := 0
	replayCount := 0
	for out := range results {
		if out.Replayed {
			replayCount++
		} else {
			createdCount++
		}
	}
	if createdCount != 1 || replayCount != workers-1 {
		t.Fatalf("expected 1 created and %d replayed, got created=%d replayed=%d", workers-1, createdCount, replayCount)
	}

	// Verify only 1 logical transfer row exists (plus 1 funding transfer = 2 total).
	var transferCount int
	if err := h.adminPool.QueryRow(ctx, `SELECT COUNT(*) FROM transfers WHERE kind = 'transfer'`).Scan(&transferCount); err != nil {
		t.Fatalf("count transfers: %v", err)
	}
	if transferCount != 1 {
		t.Fatalf("expected exactly 1 logical transfer, got %d", transferCount)
	}

	// Same key with modified payload must return ErrHashMismatch (422).
	differentReq := req
	differentReq.AmountMinor = 30_000
	_, mismatchErr := h.trSvc.CreatePendingTransfer(ctx, aliceActor, "retry-storm-key-1", differentReq)
	if !errors.Is(mismatchErr, idempotency.ErrHashMismatch) {
		t.Fatalf("expected ErrHashMismatch, got %v", mismatchErr)
	}
}

func TestPartialRefundsAndConcurrentRefundLimit(t *testing.T) {
	h := newTestHarness(t)
	ctx := context.Background()

	adminActor := auth.Actor{UserID: uuid.New(), Roles: []string{auth.RoleAdmin}}
	aliceActor := auth.Actor{UserID: uuid.New(), Roles: []string{auth.RoleCustomer}}
	bobActor := auth.Actor{UserID: uuid.New(), Roles: []string{auth.RoleMerchant}}

	aliceAcc, _ := h.accSvc.Create(ctx, aliceActor, accounts.CreateAccountRequest{AccountType: "user", Currency: "INR"})
	bobAcc, _ := h.accSvc.Create(ctx, bobActor, accounts.CreateAccountRequest{AccountType: "merchant", Currency: "INR"})
	_, _ = h.ledgerSvc.FundAccount(ctx, ledger.FundRequest{
		TargetAccountID: aliceAcc.ID,
		AmountMinor:     20_000,
		Currency:        "INR",
		ActorID:         adminActor.UserID,
		ActorRole:       auth.RoleAdmin,
	})

	orig, err := h.trSvc.PostDirectTransfer(ctx, aliceActor, "orig-1", transfers.CreateTransferRequest{
		FromAccountID: aliceAcc.ID,
		ToAccountID:   bobAcc.ID,
		AmountMinor:   10_000,
		Currency:      "INR",
	}, "")
	if err != nil {
		t.Fatalf("post direct transfer: %v", err)
	}

	// 3,000 -> success
	if _, err := h.trSvc.CreateRefund(ctx, bobActor, "ref-1", orig.Response.ID, transfers.CreateRefundRequest{AmountMinor: 3_000}); err != nil {
		t.Fatalf("refund 3000: %v", err)
	}
	// 5,000 -> success
	if _, err := h.trSvc.CreateRefund(ctx, bobActor, "ref-2", orig.Response.ID, transfers.CreateRefundRequest{AmountMinor: 5_000}); err != nil {
		t.Fatalf("refund 5000: %v", err)
	}
	// 3,000 -> reject (only 2,000 remaining)
	if _, err := h.trSvc.CreateRefund(ctx, bobActor, "ref-3", orig.Response.ID, transfers.CreateRefundRequest{AmountMinor: 3_000}); !errors.Is(err, transfers.ErrRefundExceedsRemaining) {
		t.Fatalf("expected ErrRefundExceedsRemaining, got %v", err)
	}

	// Two concurrent attempts for remaining 2,000 -> only one succeeds!
	var wg sync.WaitGroup
	succ := 0
	var mu sync.Mutex
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, refErr := h.trSvc.CreateRefund(ctx, bobActor, "ref-race-"+strconv.Itoa(idx), orig.Response.ID, transfers.CreateRefundRequest{AmountMinor: 2_000})
			if refErr == nil {
				mu.Lock()
				succ++
				mu.Unlock()
			}
		}(i)
	}
	wg.Wait()
	if succ != 1 {
		t.Fatalf("expected exactly 1 concurrent final refund to succeed, got %d", succ)
	}

	// Original transfer must now be reversed
	updatedOrig, err := h.trSvc.Get(ctx, aliceActor, orig.Response.ID)
	if err != nil {
		t.Fatalf("get orig: %v", err)
	}
	if updatedOrig.Status != transfers.StatusReversed {
		t.Fatalf("expected original transfer to be reversed after full refund, got %s", updatedOrig.Status)
	}
}

func TestDatabaseImmutabilityAndLeastPrivilegeRoles(t *testing.T) {
	h := newTestHarness(t)
	ctx := context.Background()

	adminActor := auth.Actor{UserID: uuid.New(), Roles: []string{auth.RoleAdmin}}
	aliceActor := auth.Actor{UserID: uuid.New(), Roles: []string{auth.RoleCustomer}}
	aliceAcc, _ := h.accSvc.Create(ctx, aliceActor, accounts.CreateAccountRequest{AccountType: "user", Currency: "INR"})
	_, err := h.ledgerSvc.FundAccount(ctx, ledger.FundRequest{
		TargetAccountID: aliceAcc.ID,
		AmountMinor:     10_000,
		Currency:        "INR",
		ActorID:         adminActor.UserID,
		ActorRole:       auth.RoleAdmin,
	})
	if err != nil {
		t.Fatalf("fund: %v", err)
	}

	var entryID uuid.UUID
	if err := h.adminPool.QueryRow(ctx, `SELECT id FROM ledger_entries LIMIT 1`).Scan(&entryID); err != nil {
		t.Fatalf("fetch entry id: %v", err)
	}

	// 1. UPDATE ledger_entries must fail (both trigger and privilege)
	if _, err := h.adminPool.Exec(ctx, `UPDATE ledger_entries SET amount_minor = 1 WHERE id = $1`, entryID); err == nil {
		t.Fatalf("expected UPDATE on ledger_entries to fail")
	}
	if _, err := h.ledgerPool.Exec(ctx, `UPDATE ledger_entries SET amount_minor = 1 WHERE id = $1`, entryID); err == nil {
		t.Fatalf("expected ledger_writer UPDATE on ledger_entries to fail")
	}

	// 2. DELETE and TRUNCATE on ledger_entries must fail for ledger_writer
	if _, err := h.ledgerPool.Exec(ctx, `DELETE FROM ledger_entries WHERE id = $1`, entryID); err == nil {
		t.Fatalf("expected ledger_writer DELETE on ledger_entries to fail")
	}
	if _, err := h.ledgerPool.Exec(ctx, `TRUNCATE TABLE ledger_entries`); err == nil {
		t.Fatalf("expected ledger_writer TRUNCATE on ledger_entries to fail")
	}

	// 3. UPDATE and DELETE on audit_log must fail
	if _, err := h.adminPool.Exec(ctx, `UPDATE audit_log SET action = 'tampered'`); err == nil {
		t.Fatalf("expected UPDATE on audit_log to fail")
	}
	if _, err := h.adminPool.Exec(ctx, `DELETE FROM audit_log`); err == nil {
		t.Fatalf("expected DELETE on audit_log to fail")
	}

	// 4. risk_worker and reconciliation_worker cannot INSERT into ledger_entries
	if _, err := h.riskPool.Exec(ctx, `INSERT INTO ledger_entries (id, transfer_id, account_id, direction, amount_minor, sequence_no) VALUES ($1, $1, $1, 'debit', 100, 99)`, uuid.New()); err == nil {
		t.Fatalf("expected risk_worker INSERT into ledger_entries to fail with permission denied")
	}
	if _, err := h.reconcilerPool.Exec(ctx, `INSERT INTO ledger_entries (id, transfer_id, account_id, direction, amount_minor, sequence_no) VALUES ($1, $1, $1, 'debit', 100, 99)`, uuid.New()); err == nil {
		t.Fatalf("expected reconciliation_worker INSERT into ledger_entries to fail with permission denied")
	}
}

func TestOutboxDuplicateDeliveryAndRiskReviewWorkflow(t *testing.T) {
	h := newTestHarness(t)
	ctx := context.Background()

	adminActor := auth.Actor{UserID: uuid.New(), Roles: []string{auth.RoleAdmin}}
	aliceActor := auth.Actor{UserID: uuid.New(), Roles: []string{auth.RoleCustomer}}
	bobActor := auth.Actor{UserID: uuid.New(), Roles: []string{auth.RoleCustomer}}

	aliceAcc, _ := h.accSvc.Create(ctx, aliceActor, accounts.CreateAccountRequest{AccountType: "user", Currency: "INR"})
	bobAcc, _ := h.accSvc.Create(ctx, bobActor, accounts.CreateAccountRequest{AccountType: "user", Currency: "INR"})
	_, _ = h.ledgerSvc.FundAccount(ctx, ledger.FundRequest{
		TargetAccountID: aliceAcc.ID,
		AmountMinor:     1_000_000,
		Currency:        "INR",
		ActorID:         adminActor.UserID,
		ActorRole:       auth.RoleAdmin,
	})

	// Trigger high-risk transfer: near-threshold structured amount (460000) + new beneficiary + new device
	out, err := h.trSvc.CreatePendingTransfer(ctx, aliceActor, "risk-tx-1", transfers.CreateTransferRequest{
		FromAccountID: aliceAcc.ID,
		ToAccountID:   bobAcc.ID,
		AmountMinor:   460_000,
		Currency:      "INR",
		DeviceID:      "brand-new-device-99",
	})
	if err != nil {
		t.Fatalf("create risky transfer: %v", err)
	}

	// Build risk:assess task payload from outbox_events row
	var outboxID uuid.UUID
	var payload []byte
	if err := h.adminPool.QueryRow(ctx, `SELECT id, payload FROM outbox_events WHERE aggregate_id = $1 AND event_type = 'risk.requested'`, out.Response.ID).Scan(&outboxID, &payload); err != nil {
		t.Fatalf("load outbox event: %v", err)
	}
	envBytes, _ := json.Marshal(outbox.Envelope{
		EventID:       outboxID,
		EventType:     "risk.requested",
		AggregateType: "transfer",
		AggregateID:   out.Response.ID,
		Payload:       payload,
	})
	task := asynq.NewTask(outbox.TaskRiskAssess, envBytes)

	// Deliver twice to simulate at-least-once duplicate execution
	if err := h.riskWorker.HandlePrePostAssess(ctx, task); err != nil {
		t.Fatalf("risk handle 1: %v", err)
	}
	if err := h.riskWorker.HandlePrePostAssess(ctx, task); err != nil {
		t.Fatalf("risk handle 2 (duplicate): %v", err)
	}

	// Risk decision should hold/review and transfer stays pending with reservation active
	ra, err := risk.NewRepository().GetByTransferID(ctx, sqlcdb.New(h.riskPool), out.Response.ID)
	if err != nil {
		t.Fatalf("get risk assessment: %v", err)
	}
	if ra.Decision != risk.DecisionReview && ra.Decision != risk.DecisionHold {
		t.Fatalf("expected review or hold decision, got %s (score=%d)", ra.Decision, ra.Score)
	}

	tr, _ := h.trSvc.Get(ctx, aliceActor, out.Response.ID)
	if tr.Status != transfers.StatusPending {
		t.Fatalf("expected transfer to remain pending during manual review, got %s", tr.Status)
	}

	// Reviewer rejects -> transfer becomes failed, reservation released, zero transfer ledger entries
	if _, err := h.trSvc.FailPendingTransfer(ctx, out.Response.ID, &adminActor.UserID, auth.RoleReviewer, "manual reject"); err != nil {
		t.Fatalf("reject transfer: %v", err)
	}
	aliceBal, _ := h.ledgerSvc.GetBalance(ctx, aliceAcc.ID)
	if aliceBal.AvailableMinor != 1_000_000 || aliceBal.ReservedOutgoingMinor != 0 {
		t.Fatalf("expected full reservation release after reject, got %+v", aliceBal)
	}

	// Test workflow duplicate delivery on HandleRiskAllowed
	out2, err := h.trSvc.CreatePendingTransfer(ctx, aliceActor, "allow-tx-1", transfers.CreateTransferRequest{
		FromAccountID: aliceAcc.ID,
		ToAccountID:   bobAcc.ID,
		AmountMinor:   10_000,
		Currency:      "INR",
	})
	if err != nil {
		t.Fatalf("create low-risk transfer: %v", err)
	}
	allowPayload, _ := json.Marshal(map[string]any{"transfer_id": out2.Response.ID, "decision": "allow", "score": 0})
	allowEnv, _ := json.Marshal(outbox.Envelope{
		EventID:       uuid.New(),
		EventType:     "transfer.risk_allowed",
		AggregateType: "transfer",
		AggregateID:   out2.Response.ID,
		Payload:       allowPayload,
	})
	allowTask := asynq.NewTask(outbox.TaskTransferRiskAllow, allowEnv)
	if err := h.workflowWorker.HandleRiskAllowed(ctx, allowTask); err != nil {
		t.Fatalf("workflow handle 1: %v", err)
	}
	if err := h.workflowWorker.HandleRiskAllowed(ctx, allowTask); err != nil {
		t.Fatalf("workflow handle 2 (duplicate): %v", err)
	}
	tr2, _ := h.trSvc.Get(ctx, aliceActor, out2.Response.ID)
	if tr2.Status != transfers.StatusPosted {
		t.Fatalf("expected posted after workflow handle, got %s", tr2.Status)
	}
}

func TestWebhookOutOfOrderAndReconciliationDiscrepancies(t *testing.T) {
	h := newTestHarness(t)
	ctx := context.Background()

	adminActor := auth.Actor{UserID: uuid.New(), Roles: []string{auth.RoleAdmin}}
	aliceActor := auth.Actor{UserID: uuid.New(), Roles: []string{auth.RoleCustomer}}
	bobActor := auth.Actor{UserID: uuid.New(), Roles: []string{auth.RoleCustomer}}

	aliceAcc, _ := h.accSvc.Create(ctx, aliceActor, accounts.CreateAccountRequest{AccountType: "user", Currency: "INR"})
	bobAcc, _ := h.accSvc.Create(ctx, bobActor, accounts.CreateAccountRequest{AccountType: "user", Currency: "INR"})
	_, _ = h.ledgerSvc.FundAccount(ctx, ledger.FundRequest{
		TargetAccountID: aliceAcc.ID,
		AmountMinor:     100_000,
		Currency:        "INR",
		ActorID:         adminActor.UserID,
		ActorRole:       auth.RoleAdmin,
	})

	t1, _ := h.trSvc.PostDirectTransfer(ctx, aliceActor, "rec-1", transfers.CreateTransferRequest{FromAccountID: aliceAcc.ID, ToAccountID: bobAcc.ID, AmountMinor: 10_000, Currency: "INR"}, "")
	t2, _ := h.trSvc.PostDirectTransfer(ctx, aliceActor, "rec-2", transfers.CreateTransferRequest{FromAccountID: aliceAcc.ID, ToAccountID: bobAcc.ID, AmountMinor: 20_000, Currency: "INR"}, "")
	t3, _ := h.trSvc.PostDirectTransfer(ctx, aliceActor, "rec-3", transfers.CreateTransferRequest{FromAccountID: aliceAcc.ID, ToAccountID: bobAcc.ID, AmountMinor: 15_000, Currency: "INR"}, "")
	t4, _ := h.trSvc.PostDirectTransfer(ctx, aliceActor, "rec-4", transfers.CreateTransferRequest{FromAccountID: aliceAcc.ID, ToAccountID: bobAcc.ID, AmountMinor: 5_000, Currency: "INR"}, "")

	// Webhook out-of-order check: send settled (seq 2), then processing (seq 1)
	e := echo.New()
	h.webhookHandler.RegisterRoutes(e.Group("/v1"))

	sendWebhook := func(ev provider.WebhookPayload) map[string]any {
		body, _ := json.Marshal(ev)
		ts := strconv.FormatInt(time.Now().UTC().Unix(), 10)
		sig := provider.ComputeSignature("test-secret", ts, body)
		req := httptest.NewRequest(http.MethodPost, "/v1/provider/webhooks", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Provider-Event-Id", ev.EventID)
		req.Header.Set("X-Provider-Timestamp", ts)
		req.Header.Set("X-Provider-Signature", sig)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("webhook returned %d: %s", rec.Code, rec.Body.String())
		}
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out
	}

	res1 := sendWebhook(provider.WebhookPayload{
		EventID:           "evt_settled_1",
		ProviderReference: "p_1",
		TransferID:        t1.Response.ID,
		Status:            "settled",
		AmountMinor:       10_000,
		Currency:          "INR",
		EventSeq:          2,
	})
	if res1["processing_status"] != "accepted" {
		t.Fatalf("expected accepted, got %v", res1)
	}

	res2 := sendWebhook(provider.WebhookPayload{
		EventID:           "evt_processing_late",
		ProviderReference: "p_1",
		TransferID:        t1.Response.ID,
		Status:            "processing",
		AmountMinor:       10_000,
		Currency:          "INR",
		EventSeq:          1,
	})
	if res2["processing_status"] != "ignored_out_of_order" {
		t.Fatalf("expected ignored_out_of_order, got %v", res2)
	}

	// Reconciliation fixture with injected discrepancies:
	// - t1: matched
	// - t2: missing_provider
	// - t3: amount_mismatch
	// - t4: duplicate_provider
	// - unknownID: unknown_provider
	// (plus funding transfer is also missing_provider unless included; we include or verify counts)
	now := time.Now().UTC()
	report, err := h.reconSvc.Run(ctx, now.Add(-1*time.Hour), now.Add(1*time.Hour), []reconciliation.ProviderRecord{
		{ProviderReference: "p_t1", TransferID: t1.Response.ID, AmountMinor: 10_000, Currency: "INR", Status: "settled"},
		{ProviderReference: "p_t3", TransferID: t3.Response.ID, AmountMinor: 14_900, Currency: "INR", Status: "settled"},
		{ProviderReference: "p_t4_a", TransferID: t4.Response.ID, AmountMinor: 5_000, Currency: "INR", Status: "settled"},
		{ProviderReference: "p_t4_b", TransferID: t4.Response.ID, AmountMinor: 5_000, Currency: "INR", Status: "settled"},
		{ProviderReference: "p_unknown", TransferID: uuid.New(), AmountMinor: 8_888, Currency: "INR", Status: "settled"},
	})
	if err != nil {
		t.Fatalf("run reconciliation: %v", err)
	}

	if report.Summary.Matched != 1 {
		t.Errorf("Matched = %d, want 1", report.Summary.Matched)
	}
	if report.Summary.MissingProvider < 1 { // t2 + funding transfer
		t.Errorf("MissingProvider = %d, want >= 1", report.Summary.MissingProvider)
	}
	if report.Summary.AmountMismatch != 1 {
		t.Errorf("AmountMismatch = %d, want 1", report.Summary.AmountMismatch)
	}
	if report.Summary.DuplicateProvider != 2 {
		t.Errorf("DuplicateProvider = %d, want 2", report.Summary.DuplicateProvider)
	}
	if report.Summary.UnknownProvider != 1 {
		t.Errorf("UnknownProvider = %d, want 1", report.Summary.UnknownProvider)
	}
	_ = t2
}
