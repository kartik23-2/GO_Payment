-- +goose Up
CREATE TABLE idempotency_keys (
    scope               text NOT NULL,
    actor_id            uuid NOT NULL,
    key                 text NOT NULL,
    request_hash        char(64) NOT NULL,

    status              text NOT NULL,
    response_status     integer,
    response_body       jsonb,

    created_at          timestamptz NOT NULL DEFAULT now(),
    completed_at        timestamptz,

    CHECK (status IN ('processing', 'completed')),
    PRIMARY KEY (scope, actor_id, key)
);

-- +goose Down
DROP TABLE IF EXISTS idempotency_keys;
