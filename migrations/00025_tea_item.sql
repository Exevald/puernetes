-- +goose Up
CREATE TABLE tea_item (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id uuid NOT NULL REFERENCES workspace(id),
    name text NOT NULL CHECK (char_length(btrim(name)) BETWEEN 1 AND 160),
    category text NOT NULL DEFAULT '' CHECK (char_length(category) <= 80),
    tags text[] NOT NULL DEFAULT '{}',
    harvest_year smallint CHECK (harvest_year BETWEEN 1800 AND 2200),
    season text NOT NULL DEFAULT '' CHECK (char_length(season) <= 40),
    region text NOT NULL DEFAULT '' CHECK (char_length(region) <= 120),
    producer text NOT NULL DEFAULT '' CHECK (char_length(producer) <= 120),
    description text NOT NULL DEFAULT '' CHECK (char_length(description) <= 2000),
    source_url text NOT NULL DEFAULT '' CHECK (char_length(source_url) <= 500),
    photo_file_id text NOT NULL DEFAULT '' CHECK (char_length(photo_file_id) <= 256),
    status text NOT NULL DEFAULT 'UNAVAILABLE' CHECK (status IN ('AVAILABLE','UNAVAILABLE','ARCHIVED')),
    version bigint NOT NULL DEFAULT 1 CHECK (version > 0),
    created_by uuid NOT NULL REFERENCES app_user(id),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (workspace_id,id),
    FOREIGN KEY (workspace_id,created_by) REFERENCES membership(workspace_id,user_id)
);
CREATE INDEX tea_item_available_idx ON tea_item (workspace_id,name,id) WHERE status='AVAILABLE';
CREATE INDEX tea_item_catalog_idx ON tea_item (workspace_id,status,name,id);

-- +goose Down
DROP TABLE tea_item;
