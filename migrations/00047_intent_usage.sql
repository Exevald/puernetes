-- +goose Up
CREATE TABLE intent_usage (
    workspace_id uuid NOT NULL REFERENCES workspace(id) ON DELETE CASCADE,
    usage_date date NOT NULL,
    calls integer NOT NULL CHECK (calls >= 0),
    PRIMARY KEY (workspace_id,usage_date)
);

-- +goose Down
DROP TABLE intent_usage;
