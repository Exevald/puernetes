-- +goose Up
ALTER TABLE app_user ALTER COLUMN tg_user_id DROP NOT NULL;

-- +goose Down
DO $$ BEGIN
    IF EXISTS (SELECT 1 FROM app_user WHERE tg_user_id IS NULL) THEN
        RAISE EXCEPTION 'cannot restore NOT NULL after anonymization';
    END IF;
END $$;
ALTER TABLE app_user ALTER COLUMN tg_user_id SET NOT NULL;
