-- +goose Up
CREATE TABLE notification_delivery (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id uuid NOT NULL,
    session_id uuid NOT NULL,
    user_id uuid NOT NULL,
    kind text NOT NULL CHECK (kind IN ('announced','ready')),
    status text NOT NULL DEFAULT 'PENDING' CHECK (status IN ('PENDING','LEASED','SENT','SKIPPED','FAILED')),
    due_at timestamptz NOT NULL DEFAULT now(),
    lease_until timestamptz,
    attempts integer NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (session_id,user_id,kind),
    FOREIGN KEY (workspace_id,session_id) REFERENCES tea_session(workspace_id,id),
    FOREIGN KEY (workspace_id,user_id) REFERENCES membership(workspace_id,user_id)
);
CREATE INDEX notification_delivery_due_idx ON notification_delivery (due_at,id)
    WHERE status IN ('PENDING','LEASED');

-- +goose Down
DROP TABLE notification_delivery;
