-- +goose Up
CREATE TABLE transfers (
    id                  uuid PRIMARY KEY,
    kind                text NOT NULL DEFAULT 'transfer',
    parent_transfer_id  uuid REFERENCES transfers(id),

    from_account_id     uuid NOT NULL REFERENCES accounts(id),
    to_account_id       uuid NOT NULL REFERENCES accounts(id),

    amount_minor        bigint NOT NULL,
    currency            char(3) NOT NULL,

    status              text NOT NULL,
    request_hash        char(64),
    provider_reference  text,

    created_by          uuid,
    created_at          timestamptz NOT NULL DEFAULT now(),
    updated_at          timestamptz NOT NULL DEFAULT now(),

    CHECK (amount_minor > 0),
    CHECK (from_account_id <> to_account_id),
    CHECK (status IN ('pending', 'posted', 'failed', 'reversed')),
    CHECK (kind IN ('transfer', 'funding', 'refund', 'adjustment'))
);

-- +goose Down
DROP TABLE IF EXISTS transfers;
