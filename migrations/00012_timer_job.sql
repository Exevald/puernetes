-- +goose Up
CREATE TABLE timer_job (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id uuid NOT NULL REFERENCES workspace(id),
    kind text NOT NULL,
    resource_id uuid NOT NULL,
    due_at timestamptz NOT NULL,
    generation bigint NOT NULL DEFAULT 1,
    dedupe_key text NOT NULL UNIQUE,
    status text NOT NULL DEFAULT 'PENDING' CHECK (status IN ('PENDING','LEASED','DONE','FAILED')),
    attempts integer NOT NULL DEFAULT 0,
    lease_until timestamptz,
    next_attempt_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX timer_job_due_idx ON timer_job (next_attempt_at, due_at, id)
    WHERE status IN ('PENDING','LEASED');

-- +goose Down
DROP TABLE timer_job;
