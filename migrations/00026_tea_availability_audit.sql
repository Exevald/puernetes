-- +goose Up
CREATE TABLE tea_availability_audit (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id uuid NOT NULL,
    tea_item_id uuid NOT NULL,
    actor_id uuid NOT NULL,
    old_status text NOT NULL CHECK (old_status IN ('','AVAILABLE','UNAVAILABLE','ARCHIVED')),
    new_status text NOT NULL CHECK (new_status IN ('AVAILABLE','UNAVAILABLE','ARCHIVED')),
    reason text NOT NULL DEFAULT '' CHECK (char_length(reason) <= 500),
    item_version bigint NOT NULL CHECK (item_version > 0),
    changed_at timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (workspace_id,tea_item_id) REFERENCES tea_item(workspace_id,id),
    FOREIGN KEY (workspace_id,actor_id) REFERENCES membership(workspace_id,user_id),
    UNIQUE (tea_item_id,item_version)
);
CREATE INDEX tea_availability_audit_item_idx ON tea_availability_audit (workspace_id,tea_item_id,changed_at DESC);

-- +goose Down
DROP TABLE tea_availability_audit;
