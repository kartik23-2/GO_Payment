# Financial Infrastructure + Risk Engine in Go & Echo v5

A financial correctness system built in **Go 1.27** and **Echo v5**, with **PostgreSQL 19** (`pgx/v5` + `sqlc` + `Goose`) as the durable financial source of truth, **Redis 8** for ephemeral velocity counters and queue infrastructure, and **Asynq** for at-least-once background job execution.

> **Production-Readiness Disclaimer**: This repository demonstrates financial-ledger invariants, idempotency, concurrency control, auditability, reconciliation, and risk-workflow architecture. It is **not** a regulated payment processor and does not implement real payment rails, KYC/AML compliance, PCI card processing, production key management, multi-region consensus, disaster-recovery certification, or regulated accounting policy.

---

## Project Purpose

This system treats financial correctness as the primary engineering goal: retries, process crashes, concurrent double-spend races, malicious payloads, duplicated queue/webhook events, and reconciliation discrepancies cannot silently corrupt the ledger.

## Scope & Non-Goals

- **Included (MVP)**: Accounts with explicit accounting classes/normal balances, simulated opening funding, immutable double-entry ledger, spending reservations, scoped transactional idempotency, transfer state machine, partial/full linked refunds, immutable audit log, pre-post & post-post risk engine, manual review workflow, Redis 5-minute velocity counters, transactional outbox (`FOR UPDATE SKIP LOCKED`) + Asynq workers, simulated payment provider with signed HMAC-SHA256 webhooks, reconciliation discrepancy engine, Prometheus metrics, structured logging with secret redaction, Docker Compose, k6 load scripts, and GitHub Actions CI.
- **Explicitly Excluded**: Real PSP integration, KYC, cards, banking rails, FX/multi-currency conversion, and compliance certification.

---

## Financial Invariants

1. **Double-Entry Balance**: For every posted transfer and across the entire `ledger_entries` table, $\sum \text{Debit} = \sum \text{Credit}$, enforced at commit time by a `DEFERRABLE INITIALLY DEFERRED` constraint trigger (`transfer_posted_balanced`).
2. **No Mutable Balances**: `accounts` has no authoritative `balance` column. Posted balances are derived from immutable `ledger_entries` via `internal/ledger/balance.go`, and spendable funds are $\text{available} = \text{posted} - \text{active\_reservations}$.
3. **Zero Negative Available Balances**: Source accounts are locked (`SELECT ... FOR UPDATE`) in deterministic UUID order before checking available funds and creating reservations or postings.
4. **Bounded Linked Refunds**: Refunds are new transfers (`kind = 'refund'`, `parent_transfer_id = original.id`). Total posted refunds never exceed the original transfer amount; partial refunds leave the original transfer `posted` until fully refunded (`posted -> reversed`).
5. **Ledger & Audit Immutability**: Enforced simultaneously by PostgreSQL triggers (`ledger_no_update`, `audit_no_update`) and least-privilege database roles (`REVOKE UPDATE, DELETE, TRUNCATE`).

---

## Accounting Model

Balances respect each account's normal side:

| Account Type | Account Class | Normal Balance | Formula |
| :--- | :--- | :--- | :--- |
| `user` | `liability` | `credit` | `total_credits - total_debits` |
| `merchant` | `liability` | `credit` | `total_credits - total_debits` |
| `fees` | `revenue` | `credit` | `total_credits - total_debits` |
| `system` (provider settlement) | `asset` | `debit` | `total_debits - total_credits` |
| `suspense` | `asset` / `liability` | `debit` / `credit` | per `normal_balance` |

Opening funding creates balanced double-entry records (`DEBIT provider settlement asset`, `CREDIT user wallet liability`) through the same `ledger.Service` used by all financial movements.

---

## Architecture

### Component Architecture

```mermaid
flowchart LR
    Client["Client"] --> API["Echo v5 API (:8080)"]
    API --> Auth["JWT v5 + Per-Account AuthZ"]
    Auth --> Transfers["Transfer Service"]
    Auth --> Accounts["Account Service"]
    Auth --> Reviews["Review Handler"]
    Transfers --> PG[("PostgreSQL 19")]
    Accounts --> PG
    Reviews --> Ledger["Ledger Service (ledger_writer)"]
    Ledger --> PG
    PG --> Outbox["Outbox Publisher (SKIP LOCKED)"]
    Outbox --> Asynq["Asynq / Redis 8"]
    Asynq --> RiskW["Risk Worker (risk_worker)"]
    Asynq --> WorkW["Workflow Worker (ledger_writer)"]
    RiskW --> PG
    RiskW --> Redis[("Redis 8 Velocity")]
    WorkW --> Ledger
    Sim["Provider Simulator (:8090)"] -->|HMAC Webhooks| API
    Reconciler["Reconciler (reconciliation_worker)"] --> PG
    Reconciler --> Sim
```

### Successful Transfer Sequence

```mermaid
sequenceDiagram
    participant C as Client
    participant A as Echo API
    participant PG as PostgreSQL
    participant O as Outbox Publisher
    participant R as Risk Worker
    participant W as Workflow Worker

    C->>A: POST /v1/transfers + Idempotency-Key
    A->>PG: BEGIN -> Claim key -> Lock account -> Check available -> Insert pending transfer + reservation + risk.requested -> COMMIT
    A-->>C: 202 Accepted (pending)
    O->>PG: Claim unpublished (SKIP LOCKED)
    O->>R: Enqueue risk:assess
    R->>PG: Evaluate velocity/rules -> Save assessment -> Insert transfer.risk_allowed -> COMMIT
    O->>W: Enqueue transfer:risk_allowed
    W->>PG: BEGIN -> Consume reservation -> Insert debit & credit -> Mark posted -> Audit -> COMMIT
```

### Risk & Manual Review Sequence

```mermaid
sequenceDiagram
    participant R as Risk Worker
    participant PG as PostgreSQL
    participant Rev as Reviewer API
    participant L as Ledger Service (ledger_writer)

    R->>PG: Score 30..100 -> decision=review/hold (transfer stays pending + reservation active)
    Rev->>PG: GET /v1/reviews
    alt Approve
        Rev->>PG: Record review_actions(approve)
        Rev->>L: PostPendingTransfer (consume reservation, insert debit/credit, posted)
    else Reject
        Rev->>PG: Record review_actions(reject)
        Rev->>L: FailPendingTransfer (release reservation, pending -> failed, no ledger entries)
    end
```

### Crash-After-Commit Failure Recovery

```mermaid
flowchart TD
    A["DB COMMIT succeeds (transfer + reservation + idempotency completed)"] --> B["Process crashes / TCP connection drops before HTTP reply"]
    B --> C["Client retries POST /v1/transfers with same Idempotency-Key"]
    C --> D["Idempotency lookup finds completed record with matching request_hash"]
    D --> E["Original 202 response replayed — zero duplicate transfers or ledger entries"]
```

---

## Technology Choices

- **Go 1.27** + **Echo v5 (`v5.4.7`)**: Strong static typing, structured concurrency, fast HTTP routing with built-in request ID, body limits, rate limiting, and graceful shutdown.
- **PostgreSQL 19** + **`pgx/v5` (`v5.13.0`)** + **`sqlc` (`v1.31.1`)** + **Goose**: Explicit, auditable SQL with compile-time query type safety, `SELECT ... FOR UPDATE`, `SKIP LOCKED`, `DEFERRABLE` constraint triggers, and role-level privilege isolation (`api_user`, `ledger_writer`, `risk_worker`, `reconciliation_worker`).
- **Redis 8** (`go-redis/v9`) + **Asynq (`v0.26.0`)**: Ephemeral 5-minute velocity counters and at-least-once background job delivery paired with PostgreSQL `processed_events` deduplication.

---

## Database Model & Least-Privilege Roles

Migrations live in [`migrations/`](migrations) (`00001_roles.sql` through `00015_privileges.sql`):

- `ledger_writer`: `SELECT, INSERT` on `ledger_entries` (no `UPDATE`, `DELETE`, `TRUNCATE`).
- `risk_worker`: `SELECT` on `accounts`, `transfers`, `ledger_entries`, `reservations`; writes only `risk_assessments`, `review_actions`, `audit_log`, `outbox_events`, `processed_events`. Zero write permissions on `ledger_entries`, `transfers`, or `reservations`.
- `reconciliation_worker`: Read-only on financial truth; writes only `reconciliation_runs`, `reconciliation_items`, `audit_log`.

---

## Idempotency, Concurrency, Reservations, Risk, Outbox & Reconciliation

- **Idempotency**: Scoped by `(scope, actor_id, key)`. The SHA-256 `request_hash` binds HTTP method, route, API version, actor, and canonical request body. Reusing a key with a different payload returns `422 Unprocessable Entity`; concurrent in-flight keys return `409 Conflict`; completed keys replay the exact stored response.
- **Concurrency & Deadlock Avoidance**: Multi-account transactions lock accounts in deterministic UUID order (`from < to` vs `to < from`). `internal/db/transaction.go` also provides `WithRetryableTx` for `Serializable` (`40001`) / deadlock (`40P01`) benchmarks.
- **Risk Boundary**: Pre-post risk evaluates before ledger posting using deterministic rules (`internal/risk/rules.go`). **Note**: Rule weights (`velocity_5m > 5` +25, `>3x avg` +20, `new beneficiary + >=100000` +20, `first-seen device` +15, `structured near-threshold` +15, `Redis unavailable high-value fallback` +30) and decision bands (`0-29 allow`, `30-69 review`, `70-100 hold`) are educational project heuristics, not production fraud models. Post-post monitoring flags large settled transfers without ever mutating ledger entries.
- **Outbox Semantics**: Every financial state change writes an `outbox_events` row in the same transaction. `outbox.Publisher` polls with `FOR UPDATE SKIP LOCKED` and dispatches to Asynq. Consumers call `TryMarkProcessed(consumer_name, event_id)` so at-least-once redelivery is a safe no-op.
- **Reconciliation**: Compares internal `posted`/`reversed` transfers against provider settlement CSVs (`provider_reference,transfer_id,amount_minor,currency,status`) and classifies `MATCHED`, `MISSING_PROVIDER`, `UNKNOWN_PROVIDER`, `AMOUNT_MISMATCH`, `DUPLICATE_PROVIDER`, and `STATUS_MISMATCH` without mutating original ledger entries.

---

## Security Controls

- All SQL is parameterized via `sqlc` + `pgx/v5`.
- Bearer JWT authentication (`golang-jwt/jwt/v5`) validates HS256 algorithm, issuer, audience, expiration, and issued-at claims, followed by per-account ownership checks and role RBAC.
- Optional provider webhooks (`POST /v1/provider/webhooks`) enforce `HMAC-SHA256(secret, timestamp + "." + raw_body)` using constant-time comparison, a 5-minute replay window, durable `event_id` deduplication, and monotonic status rank progression (`StatusRank`).
- Echo middleware enforces 64 KB body size limits, 15s request context deadlines, rate limiting, security headers, and log redaction for `Authorization`, `token`, `secret`, `password`, and raw payloads.

---

## How to Run

1. Copy `.env.example` to `.env`:
   ```bash
   cp .env.example .env
   ```
2. Start PostgreSQL 19 and Redis 8:
   ```bash
   docker compose up -d postgres redis --wait
   ```
3. Apply migrations:
   ```bash
   goose -dir migrations postgres "postgres://postgres:postgres@localhost:5434/finance?sslmode=disable" up
   ```
4. Start the services (in separate terminals, or all together with `docker compose up --build`):
   ```bash
   go run ./cmd/api
   go run ./cmd/worker
   go run ./cmd/risk-worker
   go run ./cmd/reconciler
   go run ./cmd/provider-sim
   ```
5. Verify health:
   ```bash
   curl http://localhost:8080/health/live
   curl http://localhost:8080/health/ready
   ```

### Testing with Razorpay Test Mode (Sandbox)

1. Generate **Test Mode** API keys (`rzp_test_...`) in the Razorpay Dashboard (`Settings -> API Keys`) and set them in `.env`:
   ```dotenv
   RAZORPAY_KEY_ID=rzp_test_xxxxxxxxxxxxx
   RAZORPAY_KEY_SECRET=your_test_secret
   RAZORPAY_WEBHOOK_SECRET=your_webhook_secret
   RAZORPAY_ALLOW_LIVE=false
   ```
   > `RAZORPAY_ALLOW_LIVE=false` blocks any `rzp_live_` key as a safety guard.
2. Mint a customer JWT (`go run ./scripts/devtoken -roles customer -sub <USER_UUID>`), create an INR account (`POST /v1/accounts`), and create a Razorpay deposit order:
   ```bash
   curl -X POST http://localhost:8080/v1/payments/razorpay/orders \
     -H "Authorization: Bearer $TOKEN" \
     -H "Content-Type: application/json" \
     -d '{"target_account_id":"<ACCOUNT_UUID>","amount_minor":50000,"currency":"INR"}'
   ```
3. Open `http://localhost:8080/pay/<razorpay_order_id>` in your browser, pay with a Razorpay Test Card or Test UPI (`success@razorpay`), and watch Checkout verify the HMAC-SHA256 signature, fetch authoritative payment status from Razorpay, and atomically post double-entry funding entries (`DEBIT` provider settlement asset, `CREDIT` wallet liability).
4. Optional webhook testing: point Razorpay Test Mode webhooks (`payment.captured`) via a tunnel (e.g., `ngrok http 8080`) to `POST /v1/webhooks/razorpay`. Concurrent Checkout verification and webhook delivery are idempotent via `SELECT ... FOR UPDATE` on `razorpay_orders`.

---

## How to Test

```bash
# Unit, integration, immutability, concurrency, and property tests
go test -p 1 -v ./...

# With race detector (on Linux/macOS or 64-bit CGO toolchain)
go test -race -p 1 -v ./...

# Fuzz ledger invariants
go test ./test/property -fuzz=FuzzLedgerInvariant -fuzztime=30s
```

---

## Benchmark Methodology & Results

Load test scripts live in [`loadtest/`](loadtest):
- [`loadtest/transfer.js`](loadtest/transfer.js)
- [`loadtest/contention.js`](loadtest/contention.js)
- [`loadtest/idempotency.js`](loadtest/idempotency.js)

Run with `k6`:
```bash
k6 run -e JWT_TOKEN=$TOKEN -e FROM_ACCOUNTS=$ACC1,$ACC2 -e TO_ACCOUNT=$DEST loadtest/transfer.js
k6 run -e JWT_TOKEN=$TOKEN -e FROM_ACCOUNT=$HOT_ACC -e TO_ACCOUNT=$DEST loadtest/contention.js
k6 run -e JWT_TOKEN=$TOKEN -e FROM_ACCOUNT=$ACC1 -e TO_ACCOUNT=$DEST loadtest/idempotency.js
```

Record observed results in this template after executing on target hardware (never invent numbers):

```text
Hardware:
CPU:
RAM:
OS:
Docker version:
Go version:
PostgreSQL version:
k6 command:
test duration:
virtual users:

Observed p50:
Observed p95:
Observed p99:
Observed req/s:
duplicate transfers:
invariant violations:
```

---

## Trade-Offs, Production Limitations & Future Work

- **Row Locking (`FOR UPDATE`) vs `Serializable`**: `FOR UPDATE` provides predictable serialization on contended accounts without whole-transaction retries; hot settlement accounts serialize at high TPS (addressed later via sub-accounts/sharded clearing buckets).
- **Single PostgreSQL Primary**: Keeps every multi-account transfer ACID. Horizontal sharding across primaries would require distributed coordination (e.g., saga/2PC) and is intentionally out of scope for this modular monolith.
- **Future Work**: Automated suspense adjustment endpoints, payout batching, multi-currency FX clearing legs, and OpenTelemetry tracing export.
