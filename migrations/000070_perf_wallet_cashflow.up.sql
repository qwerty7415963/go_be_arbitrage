CREATE TABLE IF NOT EXISTS trader_wallet_daily_cashflow (
    venue_id       UUID NOT NULL REFERENCES venues(id) ON DELETE CASCADE,
    wallet_address TEXT NOT NULL CHECK (wallet_address = lower(wallet_address)),
    stat_date      DATE NOT NULL,
    cashflow       NUMERIC(30,12) NOT NULL DEFAULT 0,
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (venue_id, wallet_address, stat_date),
    FOREIGN KEY (venue_id, wallet_address)
        REFERENCES trader_registry (venue_id, wallet_address) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_wallet_cashflow_lookup
    ON trader_wallet_daily_cashflow (venue_id, wallet_address, stat_date DESC);

CREATE TABLE IF NOT EXISTS trader_wallet_cashflow_state (
    venue_id        UUID NOT NULL REFERENCES venues(id) ON DELETE CASCADE,
    wallet_address  TEXT NOT NULL CHECK (wallet_address = lower(wallet_address)),
    status          TEXT NOT NULL CHECK (status IN ('ready', 'error')),
    lookback_days   INT NOT NULL DEFAULT 0 CHECK (lookback_days BETWEEN 0 AND 180),
    last_success_at TIMESTAMPTZ NULL,
    last_attempt_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    attempts        INT NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    next_retry_at   TIMESTAMPTZ NULL,
    last_error      TEXT NULL,
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (venue_id, wallet_address),
    FOREIGN KEY (venue_id, wallet_address)
        REFERENCES trader_registry (venue_id, wallet_address) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_wallet_cashflow_state_repair
    ON trader_wallet_cashflow_state (status, last_success_at, next_retry_at);
