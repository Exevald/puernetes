-- +goose Up
CREATE TABLE workspace (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tg_chat_id bigint NOT NULL UNIQUE,
    title text NOT NULL DEFAULT '',
    timezone text NOT NULL,
    enabled boolean NOT NULL DEFAULT true,
    created_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE workspace;
