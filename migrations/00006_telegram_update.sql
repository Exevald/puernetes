-- +goose Up
CREATE TABLE telegram_update (
    bot_id bigint NOT NULL,
    update_id bigint NOT NULL,
    processed_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (bot_id, update_id)
);
CREATE INDEX telegram_update_processed_idx ON telegram_update (processed_at);

-- +goose Down
DROP TABLE telegram_update;
