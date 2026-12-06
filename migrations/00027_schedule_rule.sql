-- +goose Up
CREATE TABLE schedule_rule (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id uuid NOT NULL REFERENCES workspace(id),
    master_id uuid NOT NULL,
    chat_id bigint NOT NULL,
    thread_id bigint NOT NULL DEFAULT 0,
    title text NOT NULL DEFAULT '',
    tea_type text NOT NULL DEFAULT '',
    place text NOT NULL DEFAULT '',
    timezone text NOT NULL,
    local_time_minutes integer NOT NULL CHECK (local_time_minutes BETWEEN 0 AND 1439),
    weekdays_mask integer NOT NULL CHECK (weekdays_mask BETWEEN 1 AND 127),
    duration_minutes integer NOT NULL DEFAULT 20 CHECK (duration_minutes BETWEEN 1 AND 1440),
    capacity integer CHECK (capacity > 0),
    enabled boolean NOT NULL DEFAULT true,
    version bigint NOT NULL DEFAULT 1,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, id),
    FOREIGN KEY (workspace_id, master_id) REFERENCES membership(workspace_id, user_id)
);
CREATE INDEX schedule_rule_workspace_enabled_idx ON schedule_rule (workspace_id, enabled, id);

-- +goose Down
DROP TABLE schedule_rule;
