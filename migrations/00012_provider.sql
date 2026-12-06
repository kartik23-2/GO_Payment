-- +goose Up
CREATE TABLE provider_events (
    event_id            text PRIMARY KEY,
    provider_reference  text,
    transfer_id         uuid,
    status              text NOT NULL,
    amount_minor        bigint,
    currency            char(3),
    event_seq           integer NOT NULL DEFAULT 0,
    received_at         timestamptz NOT NULL DEFAULT now(),
    payload             jsonb NOT NULL,
    processing_status   text NOT NULL,

    CHECK (processing_status IN ('accepted', 'ignored_out_of_order', 'rejected'))
);

-- +goose Down
DROP TABLE IF EXISTS provider_events;
