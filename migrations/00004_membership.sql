-- +goose Up
CREATE TABLE membership (
    workspace_id uuid NOT NULL REFERENCES workspace(id),
    user_id uuid NOT NULL REFERENCES app_user(id),
    role text NOT NULL DEFAULT 'MEMBER' CHECK (role IN ('MEMBER', 'ADMIN')),
    status text NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('ACTIVE', 'INACTIVE')),
    dm_opt_in boolean NOT NULL DEFAULT false,
    observed_at timestamptz,
    PRIMARY KEY (workspace_id, user_id)
);
CREATE INDEX membership_user_idx ON membership (user_id, status);

-- +goose Down
DROP TABLE membership;
