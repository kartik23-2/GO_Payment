-- +goose Up
CREATE TABLE reconciliation_runs (
    id              uuid PRIMARY KEY,
    period_start    timestamptz NOT NULL,
    period_end      timestamptz NOT NULL,
    status          text NOT NULL,
    summary         jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at      timestamptz NOT NULL DEFAULT now(),
    completed_at    timestamptz,

    CHECK (status IN ('running', 'completed', 'failed'))
);

CREATE TABLE reconciliation_items (
    id                      uuid PRIMARY KEY,
    run_id                  uuid NOT NULL REFERENCES reconciliation_runs(id),
    transfer_id             uuid,
    provider_reference      text,
    discrepancy_type        text NOT NULL,
    internal_amount_minor   bigint,
    provider_amount_minor   bigint,
    internal_status         text,
    provider_status         text,
    resolution_status       text NOT NULL DEFAULT 'open',
    created_at              timestamptz NOT NULL DEFAULT now(),

    CHECK (discrepancy_type IN (
        'MATCHED',
        'MISSING_PROVIDER',
        'UNKNOWN_PROVIDER',
        'AMOUNT_MISMATCH',
        'DUPLICATE_PROVIDER',
        'STATUS_MISMATCH'
    )),
    CHECK (resolution_status IN ('open', 'resolved', 'adjusted', 'ignored'))
);

CREATE TABLE balance_snapshots (
    id                      uuid PRIMARY KEY,
    account_id              uuid NOT NULL REFERENCES accounts(id),
    posted_balance_minor    bigint NOT NULL,
    as_of_entry_created_at  timestamptz NOT NULL,
    created_at              timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE IF EXISTS balance_snapshots;
DROP TABLE IF EXISTS reconciliation_items;
DROP TABLE IF EXISTS reconciliation_runs;
