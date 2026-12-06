-- +goose Up
CREATE TABLE risk_assessments (
    id              uuid PRIMARY KEY,
    transfer_id     uuid NOT NULL UNIQUE REFERENCES transfers(id),
    score           integer NOT NULL,
    decision        text NOT NULL,
    reasons         jsonb NOT NULL DEFAULT '[]'::jsonb,
    phase           text NOT NULL DEFAULT 'pre_post',
    created_at      timestamptz NOT NULL DEFAULT now(),

    CHECK (score >= 0 AND score <= 100),
    CHECK (decision IN ('allow', 'review', 'hold', 'reject')),
    CHECK (phase IN ('pre_post', 'post_post'))
);

CREATE TABLE review_actions (
    id              uuid PRIMARY KEY,
    transfer_id     uuid NOT NULL REFERENCES transfers(id),
    assessment_id   uuid REFERENCES risk_assessments(id),
    reviewer_id     uuid NOT NULL,
    action          text NOT NULL,
    reason          text NOT NULL DEFAULT '',
    created_at      timestamptz NOT NULL DEFAULT now(),

    CHECK (action IN ('approve', 'reject', 'flag'))
);

-- +goose Down
DROP TABLE IF EXISTS review_actions;
DROP TABLE IF EXISTS risk_assessments;
