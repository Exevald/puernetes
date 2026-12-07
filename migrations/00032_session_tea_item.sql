-- +goose Up
ALTER TABLE tea_session ADD COLUMN tea_item_id uuid;
ALTER TABLE tea_session ADD CONSTRAINT tea_session_workspace_tea_item_fk
    FOREIGN KEY (workspace_id, tea_item_id) REFERENCES tea_item(workspace_id, id);
CREATE INDEX tea_session_tea_item_idx ON tea_session (workspace_id, tea_item_id)
    WHERE tea_item_id IS NOT NULL;

-- +goose Down
DROP INDEX tea_session_tea_item_idx;
ALTER TABLE tea_session DROP CONSTRAINT tea_session_workspace_tea_item_fk;
ALTER TABLE tea_session DROP COLUMN tea_item_id;
