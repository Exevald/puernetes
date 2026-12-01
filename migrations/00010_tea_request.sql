-- +goose Up
CREATE TABLE tea_request (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id uuid NOT NULL REFERENCES workspace(id),
    requester_id uuid NOT NULL,
    chat_id bigint NOT NULL,
    thread_id bigint NOT NULL DEFAULT 0,
    tea_type text NOT NULL DEFAULT '',
    status text NOT NULL DEFAULT 'OPEN' CHECK (status IN ('OPEN','ACCEPTED','EXPIRED','CANCELED')),
    accepted_by uuid,
    accepted_session_id uuid,
    message_id bigint,
    card_applied_version bigint NOT NULL DEFAULT 0,
    expires_at timestamptz NOT NULL,
    version bigint NOT NULL DEFAULT 1,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, id),
    FOREIGN KEY (workspace_id, requester_id) REFERENCES membership(workspace_id, user_id),
    FOREIGN KEY (workspace_id, accepted_by) REFERENCES membership(workspace_id, user_id),
    FOREIGN KEY (workspace_id, accepted_session_id) REFERENCES tea_session(workspace_id, id)
);
CREATE INDEX tea_request_due_idx ON tea_request (expires_at) WHERE status='OPEN';

-- +goose Down
DROP TABLE tea_request;
