-- +goose Up
CREATE INDEX idx_accounts_owner_id ON accounts(owner_id);
CREATE INDEX idx_transfers_from_account ON transfers(from_account_id, created_at DESC);
CREATE INDEX idx_transfers_to_account ON transfers(to_account_id, created_at DESC);
CREATE INDEX idx_transfers_parent ON transfers(parent_transfer_id) WHERE parent_transfer_id IS NOT NULL;
CREATE INDEX idx_transfers_status ON transfers(status);
CREATE INDEX idx_ledger_entries_account ON ledger_entries(account_id, created_at DESC);
CREATE INDEX idx_ledger_entries_transfer ON ledger_entries(transfer_id);
CREATE INDEX idx_reservations_account_active ON reservations(account_id) WHERE status = 'active';
CREATE INDEX idx_outbox_unpublished ON outbox_events(created_at) WHERE published_at IS NULL;
CREATE INDEX idx_risk_assessments_decision ON risk_assessments(decision, created_at DESC);
CREATE INDEX idx_reconciliation_items_run ON reconciliation_items(run_id, discrepancy_type);
CREATE INDEX idx_provider_events_transfer ON provider_events(transfer_id) WHERE transfer_id IS NOT NULL;

-- +goose Down
DROP INDEX IF EXISTS idx_provider_events_transfer;
DROP INDEX IF EXISTS idx_reconciliation_items_run;
DROP INDEX IF EXISTS idx_risk_assessments_decision;
DROP INDEX IF EXISTS idx_outbox_unpublished;
DROP INDEX IF EXISTS idx_reservations_account_active;
DROP INDEX IF EXISTS idx_ledger_entries_transfer;
DROP INDEX IF EXISTS idx_ledger_entries_account;
DROP INDEX IF EXISTS idx_transfers_status;
DROP INDEX IF EXISTS idx_transfers_parent;
DROP INDEX IF EXISTS idx_transfers_to_account;
DROP INDEX IF EXISTS idx_transfers_from_account;
DROP INDEX IF EXISTS idx_accounts_owner_id;
