-- +goose Up
CREATE TABLE app_user (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tg_user_id bigint NOT NULL UNIQUE,
    display_name text NOT NULL DEFAULT '',
    private_chat_id bigint UNIQUE,
    dm_unreachable boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE app_user;
