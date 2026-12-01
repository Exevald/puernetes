-- +goose Up
CREATE TABLE privacy_request (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id uuid NOT NULL REFERENCES app_user(id),
    kind text NOT NULL CHECK (kind IN ('DELETE')),
    status text NOT NULL DEFAULT 'PENDING' CHECK (status IN ('PENDING','DONE','EXPIRED')),
    expires_at timestamptz NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX privacy_request_user_pending_idx ON privacy_request(user_id,expires_at) WHERE status='PENDING';

-- +goose Down
DROP TABLE privacy_request;
