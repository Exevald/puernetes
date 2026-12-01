-- +goose Up
ALTER TABLE membership
    ADD COLUMN subscription_events text[] NOT NULL DEFAULT '{}',
    ADD COLUMN subscription_categories text[] NOT NULL DEFAULT '{all}',
    ADD COLUMN subscription_paused boolean NOT NULL DEFAULT false,
    ADD COLUMN dm_quiet_enabled boolean NOT NULL DEFAULT true,
    ADD COLUMN dm_quiet_start_minute smallint NOT NULL DEFAULT 1320 CHECK (dm_quiet_start_minute BETWEEN 0 AND 1439),
    ADD COLUMN dm_quiet_end_minute smallint NOT NULL DEFAULT 480 CHECK (dm_quiet_end_minute BETWEEN 0 AND 1439);

-- +goose Down
ALTER TABLE membership DROP COLUMN dm_quiet_end_minute, DROP COLUMN dm_quiet_start_minute,
    DROP COLUMN dm_quiet_enabled, DROP COLUMN subscription_paused,
    DROP COLUMN subscription_categories, DROP COLUMN subscription_events;
