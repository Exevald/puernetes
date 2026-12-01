-- +goose Up
CREATE TABLE tea_session (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id uuid NOT NULL REFERENCES workspace(id),
    master_id uuid NOT NULL,
    chat_id bigint NOT NULL,
    thread_id bigint NOT NULL DEFAULT 0,
    title text NOT NULL DEFAULT '',
    tea_type text NOT NULL DEFAULT '',
    format text NOT NULL DEFAULT 'unspecified' CHECK (format IN ('gongfu','mugs','unspecified')),
    place text NOT NULL DEFAULT '',
    status text NOT NULL CHECK (status IN ('PLANNED','PREPARING','BREWING','READY','COMPLETED','CANCELED')),
    capacity integer CHECK (capacity > 0),
    planned_at timestamptz,
    started_at timestamptz,
    brewed_at timestamptz,
    ready_at timestamptz,
    completed_at timestamptz,
    canceled_at timestamptz,
    version bigint NOT NULL DEFAULT 1,
    card_message_id bigint,
    card_applied_version bigint NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, id),
    FOREIGN KEY (workspace_id, master_id) REFERENCES membership(workspace_id, user_id)
);
CREATE UNIQUE INDEX tea_session_active_master_idx ON tea_session
    (workspace_id, master_id, chat_id, thread_id, place)
    WHERE planned_at IS NULL AND status IN ('PREPARING','BREWING','READY');
CREATE INDEX tea_session_workspace_status_idx ON tea_session (workspace_id, status, planned_at);

-- +goose Down
DROP TABLE tea_session;
