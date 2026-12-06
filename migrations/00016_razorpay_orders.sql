-- +goose Up
CREATE TABLE razorpay_orders (
    id                  uuid PRIMARY KEY,
    razorpay_order_id   text NOT NULL UNIQUE,
    razorpay_payment_id text,
    target_account_id   uuid NOT NULL REFERENCES accounts(id),
    amount_minor        bigint NOT NULL,
    currency            char(3) NOT NULL,
    receipt             text NOT NULL,
    status              text NOT NULL DEFAULT 'created',
    funding_transfer_id uuid REFERENCES transfers(id),
    created_by          uuid NOT NULL,
    created_at          timestamptz NOT NULL DEFAULT now(),
    updated_at          timestamptz NOT NULL DEFAULT now(),

    CHECK (amount_minor > 0),
    CHECK (status IN ('created', 'paid', 'failed'))
);

CREATE INDEX idx_razorpay_orders_account ON razorpay_orders(target_account_id, created_at DESC);

GRANT SELECT, INSERT, UPDATE ON razorpay_orders TO api_user;
GRANT SELECT, UPDATE ON razorpay_orders TO ledger_writer;

-- +goose Down
DROP TABLE IF EXISTS razorpay_orders;
