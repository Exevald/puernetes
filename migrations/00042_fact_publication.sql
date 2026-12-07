-- +goose Up
ALTER TABLE fact
    ADD COLUMN publishable boolean NOT NULL DEFAULT false,
    ADD COLUMN provider text,
    ADD COLUMN evidence jsonb,
    ADD COLUMN generation_version text;
CREATE INDEX fact_publishable_category_idx ON fact (category, id) WHERE publishable=true;

-- +goose Down
DROP INDEX fact_publishable_category_idx;
ALTER TABLE fact DROP COLUMN generation_version, DROP COLUMN evidence, DROP COLUMN provider, DROP COLUMN publishable;
