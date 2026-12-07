-- +goose Up
CREATE TABLE tea_poll_option (
    workspace_id uuid NOT NULL,
    poll_id uuid NOT NULL,
    position smallint NOT NULL CHECK (position BETWEEN 1 AND 8),
    title text NOT NULL CHECK (char_length(title) BETWEEN 1 AND 80),
    tea_item_id uuid,
    PRIMARY KEY (poll_id,position),
    FOREIGN KEY (workspace_id,poll_id) REFERENCES tea_poll(workspace_id,id),
    FOREIGN KEY (workspace_id,tea_item_id) REFERENCES tea_item(workspace_id,id)
);
CREATE INDEX tea_poll_option_workspace_idx ON tea_poll_option(workspace_id,poll_id);

-- +goose Down
DROP TABLE tea_poll_option;
