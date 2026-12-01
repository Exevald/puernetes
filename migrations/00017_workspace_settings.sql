-- +goose Up
ALTER TABLE workspace
    ADD COLUMN default_place text NOT NULL DEFAULT '',
    ADD COLUMN dm_notifications_enabled boolean NOT NULL DEFAULT true,
    ADD COLUMN retention_days integer NOT NULL DEFAULT 365 CHECK (retention_days BETWEEN 30 AND 365),
    ADD COLUMN settings_version bigint NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE workspace DROP COLUMN settings_version, DROP COLUMN retention_days,
    DROP COLUMN dm_notifications_enabled, DROP COLUMN default_place;
