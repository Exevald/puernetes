-- +goose Up
ALTER TABLE workspace_audit ADD COLUMN subject_id uuid REFERENCES app_user(id);

-- +goose Down
ALTER TABLE workspace_audit DROP COLUMN subject_id;
