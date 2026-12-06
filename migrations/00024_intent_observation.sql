-- +goose Up
CREATE TABLE intent_observation (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id uuid NOT NULL REFERENCES workspace(id),
    chat_id bigint NOT NULL,
    thread_id bigint NOT NULL DEFAULT 0,
    message_id bigint NOT NULL,
    source_at timestamptz NOT NULL,
    candidate text NOT NULL CHECK (candidate IN
        ('NO_ACTION','CREATE_SESSION','START_PREPARATION','MARK_BREWING','MARK_READY')),
    reason_code text NOT NULL,
    evaluator_version integer NOT NULL DEFAULT 1,
    expected text CHECK (expected IN
        ('NO_ACTION','CREATE_SESSION','START_PREPARATION','MARK_BREWING','MARK_READY')),
    labeled_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (workspace_id,chat_id,message_id),
    CHECK ((expected IS NULL) = (labeled_at IS NULL))
);
CREATE INDEX intent_observation_review_idx ON intent_observation (workspace_id,created_at,id) WHERE expected IS NULL;
CREATE INDEX intent_observation_retention_idx ON intent_observation (created_at);

-- +goose Down
DROP TABLE intent_observation;
