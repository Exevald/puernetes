-- +goose Up
ALTER TABLE workspace
    ADD COLUMN facts_enabled boolean NOT NULL DEFAULT true,
    ADD COLUMN facts_local_time_minute integer NOT NULL DEFAULT 600
        CHECK (facts_local_time_minute BETWEEN 0 AND 1439);

-- +goose Down
ALTER TABLE workspace DROP COLUMN facts_local_time_minute, DROP COLUMN facts_enabled;
