package property_test

import (
	"context"
	"math/rand/v2"
	"os"
	"strconv"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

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

func runPropertySequence(t *testing.T, seed int64) {
	t.Helper()
	ctx := context.Background()

	adminPool, err := db.NewPool(ctx, envOr("DATABASE_URL", "postgres://postgres:postgres@localhost:5434/finance?sslmode=disable"))
	if err != nil {
		t.Skipf("skipping property test; database unavailable: %v", err)
	}
	defer adminPool.Close()

	apiPool, err := db.NewPool(ctx, envOr("API_DATABASE_URL", "postgres://api_user:api_password@localhost:5434/finance?sslmode=disable"))
	if err != nil {
		t.Fatalf("api pool: %v", err)
	}
	defer apiPool.Close()

	ledgerPool, err := db.NewPool(ctx, envOr("LEDGER_DATABASE_URL", "postgres://ledger_writer:ledger_password@localhost:5434/finance?sslmode=disable"))
	if err != nil {
		t.Fatalf("ledger pool: %v", err)
	}
	defer ledgerPool.Close()

	if _, err := adminPool.Exec(ctx, `
		TRUNCATE TABLE
			reconciliation_items, reconciliation_runs, balance_snapshots,
			provider_events, review_actions, risk_assessments,
			processed_events, outbox_events, audit_log,
			idempotency_keys, reservations, ledger_entries, transfers, accounts
		CASCADE;
	`); err != nil {
		t.Fatalf("truncate: %v", err)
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

	rng := rand.New(rand.NewPCG(uint64(seed), uint64(seed)^uint64(0x9e3779b97f4a7c15)))
	admin := auth.Actor{UserID: uuid.New(), Roles: []string{auth.RoleAdmin}}

	type wallet struct {
		actor auth.Actor
		id    uuid.UUID
	}
	wallets := make([]wallet, 4)
	for i := range wallets {
		actor := auth.Actor{UserID: uuid.New(), Roles: []string{auth.RoleCustomer}}
		acc, accErr := accSvc.Create(ctx, actor, accounts.CreateAccountRequest{AccountType: "user", Currency: "INR"})
		if accErr != nil {
			t.Fatalf("create wallet: %v", accErr)
		}
		wallets[i] = wallet{actor: actor, id: acc.ID}
		_, fundErr := ledgerSvc.FundAccount(ctx, ledger.FundRequest{
			TargetAccountID: acc.ID,
			AmountMinor:     int64(10_000 + rng.IntN(40_000)),
			Currency:        "INR",
			ActorID:         admin.UserID,
			ActorRole:       auth.RoleAdmin,
		})
		if fundErr != nil {
			t.Fatalf("fund wallet: %v", fundErr)
		}
	}

	var postedTransfers []struct {
		id  uuid.UUID
		to  auth.Actor
		amt int64
	}
	var pendingIDs []uuid.UUID

	for step := 0; step < 30; step++ {
		op := rng.IntN(5)
		fromIdx := rng.IntN(len(wallets))
		toIdx := (fromIdx + 1 + rng.IntN(len(wallets)-1)) % len(wallets)
		amt := int64(500 + rng.IntN(8_000))

		switch op {
		case 0, 1: // Direct posted transfer
			out, trErr := trSvc.PostDirectTransfer(ctx, wallets[fromIdx].actor, "prop-dir-"+strconv.Itoa(step), transfers.CreateTransferRequest{
				FromAccountID: wallets[fromIdx].id,
				ToAccountID:   wallets[toIdx].id,
				AmountMinor:   amt,
				Currency:      "INR",
			}, pgx.ReadCommitted)
			if trErr == nil {
				postedTransfers = append(postedTransfers, struct {
					id  uuid.UUID
					to  auth.Actor
					amt int64
				}{id: out.Response.ID, to: wallets[toIdx].actor, amt: amt})
			}
		case 2: // Pending transfer with reservation
			out, trErr := trSvc.CreatePendingTransfer(ctx, wallets[fromIdx].actor, "prop-pend-"+strconv.Itoa(step), transfers.CreateTransferRequest{
				FromAccountID: wallets[fromIdx].id,
				ToAccountID:   wallets[toIdx].id,
				AmountMinor:   amt,
				Currency:      "INR",
			})
			if trErr == nil {
				pendingIDs = append(pendingIDs, out.Response.ID)
			}
		case 3: // Settle or fail a random pending transfer
			if len(pendingIDs) > 0 {
				pid := pendingIDs[0]
				pendingIDs = pendingIDs[1:]
				if rng.IntN(2) == 0 {
					if posted, pErr := trSvc.PostPendingTransfer(ctx, pid, &admin.UserID, auth.RoleAdmin); pErr == nil {
						postedTransfers = append(postedTransfers, struct {
							id  uuid.UUID
							to  auth.Actor
							amt int64
						}{id: posted.ID, to: admin, amt: posted.AmountMinor})
					}
				} else {
					_, _ = trSvc.FailPendingTransfer(ctx, pid, &admin.UserID, auth.RoleAdmin, "property test reject")
				}
			}
		case 4: // Attempt partial or over-limit refund
			if len(postedTransfers) > 0 {
				target := postedTransfers[rng.IntN(len(postedTransfers))]
				refAmt := int64(100 + rng.IntN(int(target.amt)+500))
				_, _ = trSvc.CreateRefund(ctx, admin, "prop-ref-"+strconv.Itoa(step), target.id, transfers.CreateRefundRequest{AmountMinor: refAmt})
			}
		}
	}

	// Assert all 4 global financial invariants:
	// 1. total debit == total credit & zero unbalanced posted transfers
	inv, err := ledgerSvc.CheckInvariants(ctx)
	if err != nil {
		t.Fatalf("check invariants: %v", err)
	}
	if !inv.Balanced || inv.TotalDebits != inv.TotalCredits || inv.UnbalancedPosted != 0 {
		t.Fatalf("ledger invariant failed: %+v", inv)
	}

	// 2. No wallet available balance < 0
	for _, w := range wallets {
		bal, bErr := ledgerSvc.GetBalance(ctx, w.id)
		if bErr != nil {
			t.Fatalf("get balance: %v", bErr)
		}
		if bal.AvailableMinor < 0 || bal.PostedMinor < 0 {
			t.Fatalf("negative wallet balance detected: %+v", bal)
		}
	}

	// 3. Refund sum <= original transfer amount for every transfer
	var overRefunded int
	if err := adminPool.QueryRow(ctx, `
		SELECT COUNT(*) FROM transfers orig
		WHERE orig.kind = 'transfer'
		  AND (SELECT COALESCE(SUM(r.amount_minor), 0) FROM transfers r WHERE r.parent_transfer_id = orig.id AND r.kind = 'refund' AND r.status = 'posted') > orig.amount_minor
	`).Scan(&overRefunded); err != nil {
		t.Fatalf("check refund invariant: %v", err)
	}
	if overRefunded != 0 {
		t.Fatalf("found %d over-refunded transfers", overRefunded)
	}

	// 4. Every posted transfer has >= 2 balanced ledger entries
	var missingEntries int
	if err := adminPool.QueryRow(ctx, `
		SELECT COUNT(*) FROM transfers t
		WHERE t.status = 'posted'
		  AND (SELECT COUNT(*) FROM ledger_entries le WHERE le.transfer_id = t.id) < 2
	`).Scan(&missingEntries); err != nil {
		t.Fatalf("check missing entries: %v", err)
	}
	if missingEntries != 0 {
		t.Fatalf("found %d posted transfers missing journal entries", missingEntries)
	}
}

func TestPropertyLedgerInvariants(t *testing.T) {
	for _, seed := range []int64{42, 1337, 99999} {
		runPropertySequence(t, seed)
	}
}

func FuzzLedgerInvariant(f *testing.F) {
	f.Add(int64(42))
	f.Add(int64(2026))
	f.Fuzz(func(t *testing.T, seed int64) {
		runPropertySequence(t, seed)
	})
}
