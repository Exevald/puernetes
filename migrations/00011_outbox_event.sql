-- +goose Up
CREATE TABLE outbox_event (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    type text NOT NULL,
    schema_version integer NOT NULL CHECK (schema_version > 0),
    workspace_id uuid NOT NULL REFERENCES workspace(id),
    aggregate_id uuid NOT NULL,
    aggregate_version bigint NOT NULL,
    occurred_at timestamptz NOT NULL DEFAULT now(),
    correlation_id text NOT NULL,
    payload jsonb NOT NULL,
    status text NOT NULL DEFAULT 'PENDING' CHECK (status IN ('PENDING','LEASED','SENT','FAILED')),
    attempts integer NOT NULL DEFAULT 0,
    next_attempt_at timestamptz NOT NULL DEFAULT now(),
    lease_until timestamptz,
    UNIQUE (type, aggregate_id, aggregate_version)
);
CREATE INDEX outbox_event_due_idx ON outbox_event (next_attempt_at, id)
    WHERE status IN ('PENDING','LEASED');

-- +goose Down
DROP TABLE outbox_event;
