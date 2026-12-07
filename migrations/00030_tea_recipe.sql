-- +goose Up
CREATE TABLE tea_recipe (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id uuid NOT NULL,
    tea_item_id uuid NOT NULL,
    scope text NOT NULL CHECK (scope IN ('SHARED','PERSONAL')),
    owner_id uuid,
    created_by uuid NOT NULL,
    water_temp_c smallint NOT NULL CHECK (water_temp_c BETWEEN 1 AND 100),
    mass_milligrams integer NOT NULL CHECK (mass_milligrams BETWEEN 100 AND 100000),
    volume_ml integer NOT NULL CHECK (volume_ml BETWEEN 1 AND 5000),
    format text NOT NULL CHECK (format IN ('gongfu','mugs','unspecified')),
    infusion_seconds integer[] NOT NULL CHECK (cardinality(infusion_seconds) BETWEEN 1 AND 20),
    author text NOT NULL DEFAULT '' CHECK (char_length(author) <= 120),
    source text NOT NULL DEFAULT '' CHECK (char_length(source) <= 500),
    notes text NOT NULL DEFAULT '' CHECK (char_length(notes) <= 2000),
    created_at timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (workspace_id,tea_item_id) REFERENCES tea_item(workspace_id,id),
    FOREIGN KEY (workspace_id,owner_id) REFERENCES membership(workspace_id,user_id),
    FOREIGN KEY (workspace_id,created_by) REFERENCES membership(workspace_id,user_id),
    CHECK ((scope='PERSONAL')=(owner_id IS NOT NULL))
);
CREATE INDEX tea_recipe_tea_scope_idx ON tea_recipe (workspace_id,tea_item_id,scope,owner_id,created_at DESC);

-- +goose Down
DROP TABLE tea_recipe;
