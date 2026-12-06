package concurrency_test

import (
	"context"
	"errors"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kartik/financial-infrastructure/internal/accounts"
	"github.com/kartik/financial-infrastructure/internal/audit"
	"github.com/kartik/financial-infrastructure/internal/auth"
	"github.com/kartik/financial-infrastructure/internal/db"
	"github.com/kartik/financial-infrastructure/internal/idempotency"
	"github.com/kartik/financial-infrastructure/internal/ledger"
	"github.com/kartik/financial-infrastructure/internal/observability"
	"github.com/kartik/financial-infrastructure/internal/reservations"
	"github.com/kartik/financial-infrastructure/internal/transfers"
)

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

type concHarness struct {
	adminPool *pgxpool.Pool
	accSvc    *accounts.Service
	ledgerSvc *ledger.Service
	trSvc     *transfers.Service
	metrics   *observability.Metrics
}

func setupConcHarness(t *testing.T) *concHarness {
	t.Helper()
	ctx := context.Background()

	adminPool, err := db.NewPool(ctx, envOr("DATABASE_URL", "postgres://postgres:postgres@localhost:5434/finance?sslmode=disable"))
	if err != nil {
		t.Skipf("skipping concurrency test; database unavailable: %v", err)
	}
	t.Cleanup(adminPool.Close)

	apiPool, err := db.NewPool(ctx, envOr("API_DATABASE_URL", "postgres://api_user:api_password@localhost:5434/finance?sslmode=disable"))
	if err != nil {
		t.Fatalf("api pool: %v", err)
	}
	t.Cleanup(apiPool.Close)

	ledgerPool, err := db.NewPool(ctx, envOr("LEDGER_DATABASE_URL", "postgres://ledger_writer:ledger_password@localhost:5434/finance?sslmode=disable"))
	if err != nil {
		t.Fatalf("ledger pool: %v", err)
	}
	t.Cleanup(ledgerPool.Close)

	_, err = adminPool.Exec(ctx, `
		TRUNCATE TABLE
			reconciliation_items, reconciliation_runs, balance_snapshots,
			provider_events, review_actions, risk_assessments,
			processed_events, outbox_events, audit_log,
			idempotency_keys, reservations, ledger_entries, transfers, accounts
		CASCADE;
	`)
	if err != nil {
		t.Fatalf("reset tables: %v", err)
	}

	metrics := observability.NewMetrics()
	auditRepo := audit.NewRepository()
	resRepo := reservations.NewRepository()
	accRepo := accounts.NewRepository()
	ledgerRepo := ledger.NewRepository()
	idemRepo := idempotency.NewRepository()
	trRepo := transfers.NewRepository()

	ledgerSvc := ledger.NewService(apiPool, ledgerPool, ledgerRepo, resRepo, auditRepo)
	accSvc := accounts.NewService(apiPool, accRepo, ledgerSvc, auditRepo)
	trSvc := transfers.NewService(apiPool, ledgerPool, trRepo, accRepo, ledgerSvc, resRepo, idemRepo, auditRepo, metrics)

	return &concHarness{
		adminPool: adminPool,
		accSvc:    accSvc,
		ledgerSvc: ledgerSvc,
		trSvc:     trSvc,
		metrics:   metrics,
	}
}

// TestConcurrentOverspendProtection fires 100 concurrent ₹100 transfers from a ₹1,000 wallet.
// Guarantees at most 10 succeed, remaining fail, available balance >= 0, and ledger stays balanced.
func TestConcurrentOverspendProtection(t *testing.T) {
	h := setupConcHarness(t)
	ctx := context.Background()

	admin := auth.Actor{UserID: uuid.New(), Roles: []string{auth.RoleAdmin}}
	alice := auth.Actor{UserID: uuid.New(), Roles: []string{auth.RoleCustomer}}
	bob := auth.Actor{UserID: uuid.New(), Roles: []string{auth.RoleCustomer}}

	aliceAcc, _ := h.accSvc.Create(ctx, alice, accounts.CreateAccountRequest{AccountType: "user", Currency: "INR"})
	bobAcc, _ := h.accSvc.Create(ctx, bob, accounts.CreateAccountRequest{AccountType: "user", Currency: "INR"})

	if _, err := h.ledgerSvc.FundAccount(ctx, ledger.FundRequest{
		TargetAccountID: aliceAcc.ID,
		AmountMinor:     100_000, // ₹1,000.00
		Currency:        "INR",
		ActorID:         admin.UserID,
		ActorRole:       auth.RoleAdmin,
	}); err != nil {
		t.Fatalf("fund alice: %v", err)
	}

	const totalRequests = 100
	var succeeded atomic.Int64
	var insufficient atomic.Int64
	var otherErrs atomic.Int64

	startGate := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < totalRequests; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-startGate
			_, err := h.trSvc.CreatePendingTransfer(ctx, alice, "overspend-"+strconv.Itoa(idx), transfers.CreateTransferRequest{
				FromAccountID: aliceAcc.ID,
				ToAccountID:   bobAcc.ID,
				AmountMinor:   10_000, // ₹100.00
				Currency:      "INR",
			})
			switch {
			case err == nil:
				succeeded.Add(1)
			case errors.Is(err, ledger.ErrInsufficientFunds):
				insufficient.Add(1)
			default:
				otherErrs.Add(1)
				t.Logf("unexpected error: %v", err)
			}
		}(i)
	}
	close(startGate)
	wg.Wait()

	if otherErrs.Load() != 0 {
		t.Fatalf("expected 0 unexpected errors, got %d", otherErrs.Load())
	}
	if succeeded.Load() != 10 {
		t.Fatalf("expected exactly 10 transfers to succeed, got %d (insufficient=%d)", succeeded.Load(), insufficient.Load())
	}
	if insufficient.Load() != 90 {
		t.Fatalf("expected 90 ErrInsufficientFunds failures, got %d", insufficient.Load())
	}

	bal, err := h.ledgerSvc.GetBalance(ctx, aliceAcc.ID)
	if err != nil {
		t.Fatalf("get balance: %v", err)
	}
	if bal.AvailableMinor != 0 || bal.ReservedOutgoingMinor != 100_000 {
		t.Fatalf("expected available=0, reserved=100000, got %+v", bal)
	}

	inv, err := h.ledgerSvc.CheckInvariants(ctx)
	if err != nil || !inv.Balanced {
		t.Fatalf("ledger invariants violated: inv=%+v err=%v", inv, err)
	}
}

// TestBidirectionalDeadlockAvoidance runs simultaneous A->B and B->A transfers to verify deterministic locking prevents deadlocks.
func TestBidirectionalDeadlockAvoidance(t *testing.T) {
	h := setupConcHarness(t)
	ctx := context.Background()

	admin := auth.Actor{UserID: uuid.New(), Roles: []string{auth.RoleAdmin}}
	alice := auth.Actor{UserID: uuid.New(), Roles: []string{auth.RoleCustomer}}
	bob := auth.Actor{UserID: uuid.New(), Roles: []string{auth.RoleCustomer}}

	aliceAcc, _ := h.accSvc.Create(ctx, alice, accounts.CreateAccountRequest{AccountType: "user", Currency: "INR"})
	bobAcc, _ := h.accSvc.Create(ctx, bob, accounts.CreateAccountRequest{AccountType: "user", Currency: "INR"})

	_, _ = h.ledgerSvc.FundAccount(ctx, ledger.FundRequest{TargetAccountID: aliceAcc.ID, AmountMinor: 100_000, Currency: "INR", ActorID: admin.UserID, ActorRole: auth.RoleAdmin})
	_, _ = h.ledgerSvc.FundAccount(ctx, ledger.FundRequest{TargetAccountID: bobAcc.ID, AmountMinor: 100_000, Currency: "INR", ActorID: admin.UserID, ActorRole: auth.RoleAdmin})

	startGate := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, 20)

	for i := 0; i < 10; i++ {
		wg.Add(2)
		go func(idx int) {
			defer wg.Done()
			<-startGate
			if _, err := h.trSvc.PostDirectTransfer(ctx, alice, "ab-"+strconv.Itoa(idx), transfers.CreateTransferRequest{
				FromAccountID: aliceAcc.ID, ToAccountID: bobAcc.ID, AmountMinor: 1_000, Currency: "INR",
			}, pgx.ReadCommitted); err != nil {
				errs <- err
			}
		}(i)
		go func(idx int) {
			defer wg.Done()
			<-startGate
			if _, err := h.trSvc.PostDirectTransfer(ctx, bob, "ba-"+strconv.Itoa(idx), transfers.CreateTransferRequest{
				FromAccountID: bobAcc.ID, ToAccountID: aliceAcc.ID, AmountMinor: 1_000, Currency: "INR",
			}, pgx.ReadCommitted); err != nil {
				errs <- err
			}
		}(i)
	}
	close(startGate)
	wg.Wait()
	close(errs)

	for err := range errs {
		t.Fatalf("bidirectional transfer failed (possible deadlock): %v", err)
	}

	aBal, _ := h.ledgerSvc.GetBalance(ctx, aliceAcc.ID)
	bBal, _ := h.ledgerSvc.GetBalance(ctx, bobAcc.ID)
	if aBal.PostedMinor+bBal.PostedMinor != 200_000 {
		t.Fatalf("money not conserved: alice=%d bob=%d", aBal.PostedMinor, bBal.PostedMinor)
	}

	inv, _ := h.ledgerSvc.CheckInvariants(ctx)
	if !inv.Balanced {
		t.Fatalf("ledger unbalanced: %+v", inv)
	}
}

// TestSerializableIsolationComparison verifies Serializable isolation with retryable transactions handles contention cleanly.
func TestSerializableIsolationComparison(t *testing.T) {
	h := setupConcHarness(t)
	ctx := context.Background()

	admin := auth.Actor{UserID: uuid.New(), Roles: []string{auth.RoleAdmin}}
	alice := auth.Actor{UserID: uuid.New(), Roles: []string{auth.RoleCustomer}}
	bob := auth.Actor{UserID: uuid.New(), Roles: []string{auth.RoleCustomer}}

	aliceAcc, _ := h.accSvc.Create(ctx, alice, accounts.CreateAccountRequest{AccountType: "user", Currency: "INR"})
	bobAcc, _ := h.accSvc.Create(ctx, bob, accounts.CreateAccountRequest{AccountType: "user", Currency: "INR"})
	_, _ = h.ledgerSvc.FundAccount(ctx, ledger.FundRequest{TargetAccountID: aliceAcc.ID, AmountMinor: 50_000, Currency: "INR", ActorID: admin.UserID, ActorRole: auth.RoleAdmin})

	var succeeded atomic.Int64
	var wg sync.WaitGroup
	startGate := make(chan struct{})
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-startGate
			if _, err := h.trSvc.PostDirectTransfer(ctx, alice, "ser-"+strconv.Itoa(idx), transfers.CreateTransferRequest{
				FromAccountID: aliceAcc.ID, ToAccountID: bobAcc.ID, AmountMinor: 10_000, Currency: "INR",
			}, pgx.Serializable); err == nil {
				succeeded.Add(1)
			}
		}(i)
	}
	close(startGate)
	wg.Wait()

	if succeeded.Load() != 5 {
		t.Fatalf("expected 5 serializable transfers to succeed, got %d", succeeded.Load())
	}

	inv, _ := h.ledgerSvc.CheckInvariants(ctx)
	if !inv.Balanced {
		t.Fatalf("ledger unbalanced under serializable isolation: %+v", inv)
	}
}
