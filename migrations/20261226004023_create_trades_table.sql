-- +goose Up
-- +goose StatementBegin
-- A copy of the account's trades at the broker, one row per trade. The agent
-- refreshes it from the broker at the end of every run.
CREATE TABLE IF NOT EXISTS trades (
    id                BIGSERIAL PRIMARY KEY,
    account_id        TEXT NOT NULL,
    broker_trade_id   TEXT NOT NULL,
    agent             TEXT NOT NULL DEFAULT '',
    instrument        TEXT NOT NULL,
    side              TEXT NOT NULL,
    units             DOUBLE PRECISION NOT NULL,
    entry_price       DOUBLE PRECISION NOT NULL,
    stop_loss         DOUBLE PRECISION,
    initial_stop_loss DOUBLE PRECISION,
    take_profit       DOUBLE PRECISION,
    status            TEXT NOT NULL,
    opened_at         TIMESTAMPTZ NOT NULL,
    closed_at         TIMESTAMPTZ,
    exit_price        DOUBLE PRECISION,
    realized_pl       DOUBLE PRECISION,
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT trades_account_id_broker_trade_id_key UNIQUE (account_id, broker_trade_id),
    CONSTRAINT trades_side_check CHECK (side IN ('long', 'short')),
    CONSTRAINT trades_status_check CHECK (status IN ('open', 'closed'))
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
-- This deletes the copy only. The trades stay at the broker, and the next
-- run after a new Up fills the table again with the open trades and the
-- latest closed ones. The first stop-loss of older trades is not recovered.
DROP TABLE IF EXISTS trades;
-- +goose StatementEnd
