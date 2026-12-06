-- +goose Up
CREATE TABLE accounts (
    id              uuid PRIMARY KEY,
    owner_id        uuid,
    account_type    text NOT NULL,
    account_class   text NOT NULL,
    normal_balance  text NOT NULL,
    currency        char(3) NOT NULL,
    status          text NOT NULL DEFAULT 'active',
    created_at      timestamptz NOT NULL DEFAULT now(),

    CHECK (account_type IN ('user', 'merchant', 'system', 'fees', 'suspense')),
    CHECK (account_class IN ('asset', 'liability', 'revenue', 'expense')),
    CHECK (normal_balance IN ('debit', 'credit')),
    CHECK (status IN ('active', 'frozen', 'closed')),
    CHECK (
        (account_class IN ('asset', 'expense') AND normal_balance = 'debit') OR
        (account_class IN ('liability', 'revenue') AND normal_balance = 'credit')
    )
);

-- +goose Down
DROP TABLE IF EXISTS accounts;
