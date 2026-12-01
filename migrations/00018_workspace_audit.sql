-- +goose Up
CREATE TABLE workspace_audit (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id uuid NOT NULL REFERENCES workspace(id),
    actor_id uuid NOT NULL REFERENCES app_user(id),
    setting text NOT NULL,
    old_value text NOT NULL,
    new_value text NOT NULL,
    changed_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX workspace_audit_workspace_changed_idx ON workspace_audit (workspace_id,changed_at DESC);

-- +goose Down
DROP TABLE workspace_audit;
