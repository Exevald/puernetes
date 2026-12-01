-- +goose Up
CREATE TABLE telegram_chat_alias (
    old_chat_id bigint PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspace(id)
);

-- +goose Down
DROP TABLE telegram_chat_alias;
