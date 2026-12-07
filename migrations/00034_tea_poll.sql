-- +goose Up
CREATE TABLE tea_poll (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id uuid NOT NULL REFERENCES workspace(id),
    creator_id uuid NOT NULL,
    chat_id bigint NOT NULL,
    thread_id bigint NOT NULL DEFAULT 0,
    status text NOT NULL DEFAULT 'OPEN' CHECK (status IN ('OPEN','CLOSED')),
    closes_at timestamptz NOT NULL,
    closed_at timestamptz,
    winner_position smallint CHECK (winner_position BETWEEN 1 AND 8),
    version bigint NOT NULL DEFAULT 1,
    card_message_id bigint,
    card_applied_version bigint NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (workspace_id,id),
    FOREIGN KEY (workspace_id,creator_id) REFERENCES membership(workspace_id,user_id),
    CHECK ((status='CLOSED')=(closed_at IS NOT NULL))
);
CREATE INDEX tea_poll_workspace_status_idx ON tea_poll(workspace_id,status,closes_at);

-- +goose Down
DROP TABLE tea_poll;
