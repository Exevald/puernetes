-- +goose Up
CREATE TABLE fact (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    category text NOT NULL CHECK (category IN ('TEA','CULTURE')),
    text_ru text NOT NULL CHECK (char_length(text_ru) BETWEEN 10 AND 320),
    source_url text NOT NULL CHECK (char_length(source_url) BETWEEN 12 AND 1000),
    source_id text NOT NULL CHECK (char_length(source_id) BETWEEN 1 AND 200),
    content_hash text NOT NULL UNIQUE,
    collected_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX fact_source_idx ON fact (source_id, category);

-- +goose Down
DROP TABLE fact;
