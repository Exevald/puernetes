-- +goose Up
ALTER TABLE workspace
    ADD COLUMN ready_group_notification boolean NOT NULL DEFAULT false,
    ADD COLUMN quiet_start_minute smallint NOT NULL DEFAULT 1320 CHECK (quiet_start_minute BETWEEN 0 AND 1439),
    ADD COLUMN quiet_end_minute smallint NOT NULL DEFAULT 480 CHECK (quiet_end_minute BETWEEN 0 AND 1439),
    ADD COLUMN quiet_enabled boolean NOT NULL DEFAULT true,
    ADD COLUMN notification_version bigint NOT NULL DEFAULT 0,
    ADD COLUMN water_preset_seconds integer NOT NULL DEFAULT 300 CHECK (water_preset_seconds BETWEEN 1 AND 86400);

-- +goose Down
ALTER TABLE workspace DROP COLUMN water_preset_seconds, DROP COLUMN quiet_enabled,
    DROP COLUMN notification_version, DROP COLUMN quiet_end_minute, DROP COLUMN quiet_start_minute, DROP COLUMN ready_group_notification;
