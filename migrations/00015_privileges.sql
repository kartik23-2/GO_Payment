-- +goose Up
-- Grant schema usage
GRANT USAGE ON SCHEMA public TO api_user, ledger_writer, risk_worker, reconciliation_worker;

-- Immutability protections at privilege level
REVOKE ALL ON ledger_entries FROM PUBLIC;
REVOKE ALL ON audit_log FROM PUBLIC;

-- api_user: handles HTTP requests, creates accounts & pending transfers, reads ledger, records webhooks
GRANT SELECT, INSERT, UPDATE ON accounts TO api_user;
GRANT SELECT, INSERT ON transfers TO api_user;
GRANT SELECT ON ledger_entries TO api_user;
GRANT SELECT, INSERT ON reservations TO api_user;
GRANT SELECT, INSERT, UPDATE ON idempotency_keys TO api_user;
GRANT SELECT, INSERT ON audit_log TO api_user;
GRANT SELECT, INSERT ON outbox_events TO api_user;
GRANT SELECT ON risk_assessments TO api_user;
GRANT SELECT, INSERT ON review_actions TO api_user;
GRANT SELECT, INSERT ON provider_events TO api_user;
GRANT SELECT, INSERT, UPDATE ON reconciliation_runs, reconciliation_items TO api_user;

-- ledger_writer: exclusively authorized to post double-entry ledger records and finalize transfer state
-- Note: PostgreSQL SELECT ... FOR UPDATE on accounts requires UPDATE privilege in addition to SELECT.
GRANT SELECT, UPDATE ON accounts TO ledger_writer;
GRANT SELECT, INSERT, UPDATE ON transfers TO ledger_writer;
GRANT SELECT, INSERT ON ledger_entries TO ledger_writer;
GRANT SELECT, INSERT, UPDATE ON reservations TO ledger_writer;
GRANT SELECT, INSERT, UPDATE ON idempotency_keys TO ledger_writer;
GRANT SELECT, INSERT ON audit_log TO ledger_writer;
GRANT SELECT, INSERT, UPDATE ON outbox_events TO ledger_writer;
GRANT SELECT, INSERT ON processed_events TO ledger_writer;
GRANT SELECT ON risk_assessments TO ledger_writer;
GRANT SELECT, INSERT ON review_actions TO ledger_writer;
GRANT SELECT, INSERT ON balance_snapshots TO ledger_writer;

-- risk_worker: strictly forbidden from writing ledger_entries, transfers, or reservations
GRANT SELECT ON accounts, transfers, ledger_entries, reservations TO risk_worker;
GRANT SELECT, INSERT, UPDATE ON risk_assessments TO risk_worker;
GRANT SELECT, INSERT ON review_actions, audit_log, outbox_events, processed_events TO risk_worker;

-- reconciliation_worker: read-only on financial truth, writes only reconciliation reports & audit
GRANT SELECT ON accounts, transfers, ledger_entries, provider_events TO reconciliation_worker;
GRANT SELECT, INSERT, UPDATE ON reconciliation_runs, reconciliation_items TO reconciliation_worker;
GRANT SELECT, INSERT ON audit_log, outbox_events, processed_events TO reconciliation_worker;

-- +goose Down
REVOKE ALL PRIVILEGES ON ALL TABLES IN SCHEMA public FROM api_user, ledger_writer, risk_worker, reconciliation_worker;
REVOKE USAGE ON SCHEMA public FROM api_user, ledger_writer, risk_worker, reconciliation_worker;
