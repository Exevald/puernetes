-- +goose Up
CREATE TABLE fact_delivery (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id uuid NOT NULL REFERENCES workspace(id),
    fact_id uuid NOT NULL REFERENCES fact(id),
    thread_id bigint,
    local_date date NOT NULL,
    kind text NOT NULL CHECK (kind IN ('DAILY','MANUAL')),
    bot_id bigint,
    update_id bigint,
    status text NOT NULL DEFAULT 'PENDING' CHECK (status IN ('PENDING','SENT','SKIPPED','FAILED','UNCERTAIN')),
    telegram_message_id bigint,
    created_at timestamptz NOT NULL DEFAULT now(),
    sent_at timestamptz,
    CHECK ((kind='DAILY' AND bot_id IS NULL AND update_id IS NULL)
        OR (kind='MANUAL' AND bot_id IS NOT NULL AND update_id IS NOT NULL))
);
CREATE UNIQUE INDEX fact_delivery_daily_idx ON fact_delivery (workspace_id,local_date) WHERE kind='DAILY';
CREATE UNIQUE INDEX fact_delivery_manual_idx ON fact_delivery (bot_id,update_id) WHERE kind='MANUAL';
CREATE INDEX fact_delivery_recent_idx ON fact_delivery (workspace_id,fact_id,local_date DESC);

-- +goose Down
DROP TABLE fact_delivery;
