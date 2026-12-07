-- +goose Up
ALTER TABLE membership DROP CONSTRAINT membership_role_check;
ALTER TABLE membership ADD CONSTRAINT membership_role_check
    CHECK (role IN ('MEMBER', 'ADMIN', 'CATALOG_EDITOR'));

-- +goose Down
UPDATE membership SET role='MEMBER' WHERE role='CATALOG_EDITOR';
ALTER TABLE membership DROP CONSTRAINT membership_role_check;
ALTER TABLE membership ADD CONSTRAINT membership_role_check
    CHECK (role IN ('MEMBER', 'ADMIN'));
