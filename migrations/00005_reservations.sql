-- +goose Up
CREATE TABLE reservations (
    id              uuid PRIMARY KEY,
    transfer_id     uuid NOT NULL UNIQUE REFERENCES transfers(id),
    account_id      uuid NOT NULL REFERENCES accounts(id),
    amount_minor    bigint NOT NULL,
    status          text NOT NULL DEFAULT 'active',
    created_at      timestamptz NOT NULL DEFAULT now(),
    released_at     timestamptz,

    CHECK (amount_minor > 0),
    CHECK (status IN ('active', 'released', 'consumed'))
);

-- +goose Down
DROP TABLE IF EXISTS reservations;
