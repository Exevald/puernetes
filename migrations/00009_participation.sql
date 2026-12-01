-- +goose Up
CREATE TABLE participation (
    workspace_id uuid NOT NULL,
    session_id uuid NOT NULL,
    user_id uuid NOT NULL,
    rsvp text CHECK (rsvp IN ('GOING','LATER','SAVE_CUP','SKIP')),
    reserved_at timestamptz,
    expected_at timestamptz,
    attended_at timestamptz,
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (session_id, user_id),
    FOREIGN KEY (workspace_id, session_id) REFERENCES tea_session(workspace_id, id),
    FOREIGN KEY (workspace_id, user_id) REFERENCES membership(workspace_id, user_id)
);
CREATE INDEX participation_session_rsvp_idx ON participation (session_id, rsvp);

-- +goose Down
DROP TABLE participation;
