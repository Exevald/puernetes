-- +goose Up
CREATE TABLE tea_favorite (
    workspace_id uuid NOT NULL,
    tea_item_id uuid NOT NULL,
    user_id uuid NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (tea_item_id,user_id),
    FOREIGN KEY (workspace_id,tea_item_id) REFERENCES tea_item(workspace_id,id),
    FOREIGN KEY (workspace_id,user_id) REFERENCES membership(workspace_id,user_id)
);
CREATE INDEX tea_favorite_user_idx ON tea_favorite (workspace_id,user_id,created_at DESC);

-- +goose Down
DROP TABLE tea_favorite;
