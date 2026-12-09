-- Copy Trade (paper) — contract v1.0 §3.
-- Additive migration: five tables backing virtual paper accounts, per-trader
-- copy configs, idempotent copy signals, paper positions and the paper ledger.
-- NOTE: the contract labels this migration 000057_copy_trade, but the repo
-- already ships 000057_sync_batch_indexes, so this lands as 000058.

CREATE TABLE IF NOT EXISTS paper_accounts (
    id               UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id          UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name             TEXT NOT NULL,
    starting_balance NUMERIC(30, 12) NOT NULL,
    cash_balance     NUMERIC(30, 12) NOT NULL,
    leverage         NUMERIC(8, 2) NOT NULL DEFAULT 3,
    hedge_mode       BOOLEAN NOT NULL DEFAULT FALSE,
    status           TEXT NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('ACTIVE', 'ARCHIVED')),
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    reset_at         TIMESTAMPTZ NULL
);

CREATE INDEX IF NOT EXISTS idx_paper_accounts_user_created
    ON paper_accounts (user_id, created_at DESC);

CREATE TABLE IF NOT EXISTS copy_configs (
    id                UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id           UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    paper_account_id  UUID NOT NULL REFERENCES paper_accounts(id) ON DELETE CASCADE,
    venue_id          UUID NOT NULL REFERENCES venues(id),
    wallet_address    TEXT NOT NULL CHECK (wallet_address = lower(wallet_address)),
    trigger_mode      TEXT NOT NULL CHECK (trigger_mode IN ('AUTO', 'MANUAL')),
    sizing_mode       TEXT NOT NULL CHECK (sizing_mode IN ('FIXED', 'PCT_EQUITY', 'RATIO')),
    sizing_value      NUMERIC(30, 12) NOT NULL,
    max_notional_usd  NUMERIC(30, 12) NOT NULL DEFAULT 0,
    leverage_override NUMERIC(8, 2) NULL,
    enabled           BOOLEAN NOT NULL DEFAULT TRUE,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (user_id, venue_id, wallet_address)
);

CREATE INDEX IF NOT EXISTS idx_copy_configs_venue_wallet
    ON copy_configs (venue_id, wallet_address);

CREATE TABLE IF NOT EXISTS copy_signals (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    config_id   UUID NOT NULL REFERENCES copy_configs(id) ON DELETE CASCADE,
    account_id  UUID NOT NULL REFERENCES paper_accounts(id) ON DELETE CASCADE,
    source_tid  BIGINT NOT NULL,
    coin        TEXT NOT NULL,
    side        TEXT NOT NULL,
    size        NUMERIC(30, 12) NOT NULL,
    price       NUMERIC(30, 12) NOT NULL,
    dir         TEXT NOT NULL CHECK (dir IN ('open', 'close')),
    status      TEXT NOT NULL CHECK (status IN ('PENDING', 'EXECUTED', 'SKIPPED', 'FAILED', 'EXPIRED')),
    reason      TEXT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    executed_at TIMESTAMPTZ NULL,
    UNIQUE (config_id, source_tid, coin)
);

CREATE INDEX IF NOT EXISTS idx_copy_signals_account_created
    ON copy_signals (account_id, created_at DESC);

CREATE TABLE IF NOT EXISTS paper_positions (
    id                UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id        UUID NOT NULL REFERENCES paper_accounts(id) ON DELETE CASCADE,
    coin              TEXT NOT NULL,
    side              TEXT NOT NULL CHECK (side IN ('LONG', 'SHORT')),
    size              NUMERIC(30, 12) NOT NULL,
    entry_price       NUMERIC(30, 12) NOT NULL,
    leverage          NUMERIC(8, 2) NOT NULL,
    margin            NUMERIC(30, 12) NOT NULL,
    notional          NUMERIC(30, 12) NOT NULL,
    liquidation_price NUMERIC(30, 12) NULL,
    status            TEXT NOT NULL DEFAULT 'OPEN' CHECK (status IN ('OPEN', 'CLOSED')),
    opened_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    closed_at         TIMESTAMPTZ NULL,
    realized_pnl      NUMERIC(30, 12) NOT NULL DEFAULT 0,
    UNIQUE (account_id, coin, side)
);

CREATE INDEX IF NOT EXISTS idx_paper_positions_account_status
    ON paper_positions (account_id, status);

CREATE TABLE IF NOT EXISTS paper_fills (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id    UUID NOT NULL REFERENCES paper_accounts(id) ON DELETE CASCADE,
    config_id     UUID NOT NULL REFERENCES copy_configs(id) ON DELETE CASCADE,
    signal_id     UUID NULL REFERENCES copy_signals(id) ON DELETE SET NULL,
    source_tid    BIGINT NOT NULL,
    source_wallet TEXT NOT NULL,
    coin          TEXT NOT NULL,
    side          TEXT NOT NULL,
    dir           TEXT NOT NULL,
    size          NUMERIC(30, 12) NOT NULL,
    price         NUMERIC(30, 12) NOT NULL,
    notional      NUMERIC(30, 12) NOT NULL,
    fee           NUMERIC(30, 12) NOT NULL DEFAULT 0,
    realized_pnl  NUMERIC(30, 12) NOT NULL DEFAULT 0,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_paper_fills_account_created
    ON paper_fills (account_id, created_at DESC);
