-- +goose Up
CREATE TABLE tea_import_draft (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id uuid NOT NULL REFERENCES workspace(id),
    actor_id uuid NOT NULL,
    chat_id bigint NOT NULL,
    items jsonb NOT NULL,
    errors jsonb NOT NULL,
    status text NOT NULL DEFAULT 'DRAFT' CHECK (status IN ('DRAFT','CONFIRMED')),
    result_item_ids uuid[] NOT NULL DEFAULT '{}',
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    confirmed_at timestamptz,
    FOREIGN KEY (workspace_id,actor_id) REFERENCES membership(workspace_id,user_id),
    CHECK ((status='CONFIRMED')=(confirmed_at IS NOT NULL))
);
CREATE INDEX tea_import_draft_expiry_idx ON tea_import_draft (expires_at);

-- +goose Down
DROP TABLE tea_import_draft;
