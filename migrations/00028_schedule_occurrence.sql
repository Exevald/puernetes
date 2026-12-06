-- +goose Up
CREATE TABLE schedule_occurrence (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id uuid NOT NULL REFERENCES workspace(id),
    schedule_rule_id uuid NOT NULL,
    occurrence_key text NOT NULL,
    session_id uuid NOT NULL,
    scheduled_at timestamptz NOT NULL,
    status text NOT NULL DEFAULT 'SCHEDULED' CHECK (status IN ('SCHEDULED','CANCELED')),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (schedule_rule_id, occurrence_key),
    UNIQUE (session_id),
    FOREIGN KEY (workspace_id, schedule_rule_id) REFERENCES schedule_rule(workspace_id, id),
    FOREIGN KEY (workspace_id, session_id) REFERENCES tea_session(workspace_id, id)
);
CREATE INDEX schedule_occurrence_workspace_due_idx ON schedule_occurrence (workspace_id, scheduled_at);

-- +goose Down
DROP TABLE schedule_occurrence;
