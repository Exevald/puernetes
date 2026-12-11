-- +goose Up
CREATE TABLE tea_review (
    workspace_id uuid NOT NULL,
    session_id uuid NOT NULL,
    user_id uuid NOT NULL,
    tea_item_id uuid,
    tea_name text NOT NULL,
    score smallint NOT NULL CHECK (score BETWEEN 1 AND 5),
    notes text NOT NULL DEFAULT '' CHECK (char_length(notes) <= 500),
    tags text[] NOT NULL DEFAULT '{}',
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (session_id,user_id),
    FOREIGN KEY (workspace_id,session_id) REFERENCES tea_session(workspace_id,id),
    FOREIGN KEY (workspace_id,user_id) REFERENCES membership(workspace_id,user_id),
    FOREIGN KEY (workspace_id,tea_item_id) REFERENCES tea_item(workspace_id,id)
);
CREATE INDEX tea_review_tea_idx ON tea_review (workspace_id,tea_item_id) WHERE tea_item_id IS NOT NULL;
CREATE INDEX tea_review_user_idx ON tea_review (workspace_id,user_id,updated_at DESC);

-- +goose Down
DROP TABLE tea_review;
