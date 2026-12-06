-- +goose Up
CREATE TABLE ledger_entries (
    id              uuid PRIMARY KEY,
    transfer_id     uuid NOT NULL REFERENCES transfers(id),
    account_id      uuid NOT NULL REFERENCES accounts(id),
    direction       text NOT NULL,
    amount_minor    bigint NOT NULL,
    sequence_no     integer NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),

    CHECK (direction IN ('debit', 'credit')),
    CHECK (amount_minor > 0),
    UNIQUE (transfer_id, sequence_no)
);

-- +goose Down
DROP TABLE IF EXISTS ledger_entries;
