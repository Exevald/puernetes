-- +goose Up
CREATE TABLE telegram_outbound (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    bot_id bigint NOT NULL,
    update_id bigint NOT NULL,
    purpose text NOT NULL,
    method text NOT NULL DEFAULT 'send' CHECK (method IN ('send', 'edit')),
    chat_id bigint NOT NULL,
    message_thread_id bigint,
    payload jsonb NOT NULL,
    status text NOT NULL DEFAULT 'PENDING' CHECK (status IN ('PENDING', 'LEASED', 'SENT', 'FAILED')),
    attempts integer NOT NULL DEFAULT 0,
    next_attempt_at timestamptz NOT NULL DEFAULT now(),
    lease_until timestamptz,
    last_error text,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (bot_id, update_id, purpose),
    FOREIGN KEY (bot_id, update_id) REFERENCES telegram_update (bot_id, update_id)
);
CREATE INDEX telegram_outbound_due_idx ON telegram_outbound (next_attempt_at, id)
    WHERE status IN ('PENDING', 'LEASED');

-- +goose Down
DROP TABLE telegram_outbound;
