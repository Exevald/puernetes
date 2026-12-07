-- +goose Up
CREATE TABLE fact_source_record (
    provider text NOT NULL,
    external_id text NOT NULL,
    revision text NOT NULL,
    generation_version text NOT NULL,
    status text NOT NULL CHECK (status IN ('PROCESSING','ACCEPTED','REJECTED','RETRY')),
    fact_id uuid REFERENCES fact(id),
    lease_until timestamptz,
    retry_at timestamptz,
    last_error_code text,
    checked_at timestamptz NOT NULL,
    PRIMARY KEY (provider, external_id)
);
CREATE INDEX fact_source_record_retry_idx ON fact_source_record (retry_at) WHERE status='RETRY';

-- +goose Down
DROP TABLE fact_source_record;
