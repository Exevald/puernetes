-- +goose Up
CREATE TABLE tea_proposal_vote (
    workspace_id uuid NOT NULL,
    proposal_id uuid NOT NULL,
    voter_id uuid NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (proposal_id,voter_id),
    FOREIGN KEY (workspace_id,proposal_id) REFERENCES tea_proposal(workspace_id,id),
    FOREIGN KEY (workspace_id,voter_id) REFERENCES membership(workspace_id,user_id)
);

-- +goose Down
DROP TABLE tea_proposal_vote;
