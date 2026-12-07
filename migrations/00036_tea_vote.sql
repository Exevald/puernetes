-- +goose Up
CREATE TABLE tea_vote (
    workspace_id uuid NOT NULL,
    poll_id uuid NOT NULL,
    voter_id uuid NOT NULL,
    position smallint NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (poll_id,voter_id),
    FOREIGN KEY (workspace_id,poll_id) REFERENCES tea_poll(workspace_id,id),
    FOREIGN KEY (poll_id,position) REFERENCES tea_poll_option(poll_id,position),
    FOREIGN KEY (workspace_id,voter_id) REFERENCES membership(workspace_id,user_id)
);
CREATE INDEX tea_vote_poll_position_idx ON tea_vote(poll_id,position);

-- +goose Down
DROP TABLE tea_vote;
