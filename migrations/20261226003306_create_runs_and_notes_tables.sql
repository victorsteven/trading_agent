-- +goose Up
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS runs (
    id            BIGSERIAL PRIMARY KEY,
    agent         TEXT NOT NULL,
    time          TIMESTAMPTZ NOT NULL,
    model         TEXT NOT NULL,
    dry_run       BOOLEAN NOT NULL,
    nav           DOUBLE PRECISION NOT NULL,
    summary       TEXT NOT NULL,
    stop_reason   TEXT NOT NULL,
    actions       JSONB NOT NULL,
    input_tokens  BIGINT NOT NULL,
    output_tokens BIGINT NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS notes (
    id         BIGSERIAL PRIMARY KEY,
    agent      TEXT NOT NULL,
    time       TIMESTAMPTZ NOT NULL,
    topic      TEXT NOT NULL,
    text       TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
-- This deletes the agents' whole memory: every run and every note.
DROP TABLE IF EXISTS notes;
DROP TABLE IF EXISTS runs;
-- +goose StatementEnd
