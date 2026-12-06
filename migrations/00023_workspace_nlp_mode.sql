-- +goose Up
ALTER TABLE workspace ADD COLUMN nlp_mode text NOT NULL DEFAULT 'OFF'
    CHECK (nlp_mode IN ('OFF','SHADOW'));

-- +goose Down
ALTER TABLE workspace DROP COLUMN nlp_mode;
