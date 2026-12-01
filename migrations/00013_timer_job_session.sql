-- +goose Up
ALTER TABLE timer_job
    ADD COLUMN session_id uuid,
    ADD COLUMN initiator_id uuid,
    ADD COLUMN expires_at timestamptz,
    ADD CONSTRAINT timer_job_session_fk FOREIGN KEY (workspace_id, session_id) REFERENCES tea_session(workspace_id, id),
    ADD CONSTRAINT timer_job_initiator_fk FOREIGN KEY (workspace_id, initiator_id) REFERENCES membership(workspace_id, user_id);
CREATE INDEX timer_job_session_idx ON timer_job (workspace_id, session_id, kind);

-- +goose Down
DROP INDEX timer_job_session_idx;
ALTER TABLE timer_job DROP CONSTRAINT timer_job_initiator_fk, DROP CONSTRAINT timer_job_session_fk,
    DROP COLUMN expires_at, DROP COLUMN initiator_id, DROP COLUMN session_id;
