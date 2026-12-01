-- +goose Up
CREATE TABLE session_stat_daily (
    workspace_id uuid NOT NULL REFERENCES workspace(id),
    local_date date NOT NULL,
    category text NOT NULL,
    announced integer NOT NULL DEFAULT 0,
    completed integer NOT NULL DEFAULT 0,
    canceled integer NOT NULL DEFAULT 0,
    unconfirmed integer NOT NULL DEFAULT 0,
    attended integer NOT NULL DEFAULT 0,
    PRIMARY KEY (workspace_id,local_date,category)
);

-- +goose Down
DROP TABLE session_stat_daily;
