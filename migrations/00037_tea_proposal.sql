-- +goose Up
CREATE TABLE tea_proposal (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id uuid NOT NULL REFERENCES workspace(id),
    proposer_id uuid NOT NULL,
    chat_id bigint NOT NULL,
    thread_id bigint NOT NULL DEFAULT 0,
    title text NOT NULL CHECK (char_length(title) BETWEEN 1 AND 80),
    tea_item_id uuid,
    status text NOT NULL DEFAULT 'OPEN' CHECK (status IN ('OPEN','SELECTED','CLOSED')),
    selected_session_id uuid,
    version bigint NOT NULL DEFAULT 1,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (workspace_id,id),
    FOREIGN KEY (workspace_id,proposer_id) REFERENCES membership(workspace_id,user_id),
    FOREIGN KEY (workspace_id,tea_item_id) REFERENCES tea_item(workspace_id,id),
    FOREIGN KEY (workspace_id,selected_session_id) REFERENCES tea_session(workspace_id,id)
);
CREATE INDEX tea_proposal_open_idx ON tea_proposal(workspace_id,chat_id,thread_id,created_at DESC)
    WHERE status='OPEN';

-- +goose Down
DROP TABLE tea_proposal;
