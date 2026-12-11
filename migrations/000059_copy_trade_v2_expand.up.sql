-- Copy Trade v2 expand (additive). Safe to run with legacy code.
-- No data cutover here. See contract v2 §4/§9 and cmd/server copy-cutover.

ALTER TABLE paper_accounts
    ADD COLUMN IF NOT EXISTS current_epoch INT NOT NULL DEFAULT 1;

ALTER TABLE copy_configs
    ADD COLUMN IF NOT EXISTS entry_guard TEXT NOT NULL DEFAULT 'off',
    ADD COLUMN IF NOT EXISTS existing_positions_mode TEXT NOT NULL DEFAULT 'new_only',
    ADD COLUMN IF NOT EXISTS group_window_ms INT NOT NULL DEFAULT 250,
    ADD COLUMN IF NOT EXISTS max_notional_per_signal NUMERIC(30,12) NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS max_notional_per_position NUMERIC(30,12) NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS over_capacity BOOL NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS winding_down BOOL NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS source_state TEXT NULL;

-- Backfill the new per-signal cap from the legacy single cap (preserve intent).
UPDATE copy_configs
SET max_notional_per_signal = max_notional_usd
WHERE max_notional_per_signal = 0 AND max_notional_usd > 0;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'copy_configs_entry_guard_check') THEN
        ALTER TABLE copy_configs ADD CONSTRAINT copy_configs_entry_guard_check
            CHECK (entry_guard IN ('strict','off'));
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'copy_configs_group_window_check') THEN
        ALTER TABLE copy_configs ADD CONSTRAINT copy_configs_group_window_check
            CHECK (group_window_ms IN (0,250,500,1000));
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'copy_configs_source_state_check') THEN
        ALTER TABLE copy_configs ADD CONSTRAINT copy_configs_source_state_check
            CHECK (source_state IS NULL OR source_state IN ('live','source_unavailable','over_capacity'));
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'copy_configs_max_notional_check') THEN
        ALTER TABLE copy_configs ADD CONSTRAINT copy_configs_max_notional_check
            CHECK (max_notional_per_signal >= 0 AND max_notional_per_position >= 0);
    END IF;
END $$;

ALTER TABLE copy_signals
    ADD COLUMN IF NOT EXISTS epoch INT NOT NULL DEFAULT 1,
    ADD COLUMN IF NOT EXISTS source_oid BIGINT NULL,
    ADD COLUMN IF NOT EXISTS group_seq INT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS trader_vwap NUMERIC(30,12) NULL,
    ADD COLUMN IF NOT EXISTS reason_code TEXT NULL;

-- Add CANCELLED_BY_RESET while keeping legacy statuses.
ALTER TABLE copy_signals DROP CONSTRAINT IF EXISTS copy_signals_status_check;
ALTER TABLE copy_signals ADD CONSTRAINT copy_signals_status_check
    CHECK (status IN ('PENDING','EXECUTED','SKIPPED','FAILED','EXPIRED','CANCELLED_BY_RESET'));

CREATE UNIQUE INDEX IF NOT EXISTS uq_copy_signals_oid_group
    ON copy_signals (config_id, source_oid, group_seq)
    WHERE source_oid IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_copy_signals_account_epoch_created
    ON copy_signals (account_id, epoch, created_at DESC);

ALTER TABLE paper_positions
    ADD COLUMN IF NOT EXISTS epoch INT NOT NULL DEFAULT 1,
    ADD COLUMN IF NOT EXISTS source_config_id UUID NULL REFERENCES copy_configs(id) ON DELETE SET NULL;

CREATE INDEX IF NOT EXISTS idx_paper_positions_account_epoch_status
    ON paper_positions (account_id, epoch, status);

ALTER TABLE paper_fills
    ADD COLUMN IF NOT EXISTS epoch INT NOT NULL DEFAULT 1,
    ADD COLUMN IF NOT EXISTS kind TEXT NOT NULL DEFAULT 'trade',
    ADD COLUMN IF NOT EXISTS trader_price NUMERIC(30,12) NULL,
    ADD COLUMN IF NOT EXISTS mark NUMERIC(30,12) NULL,
    ADD COLUMN IF NOT EXISTS price_vs_trader_bps NUMERIC(12,4) NULL,
    ADD COLUMN IF NOT EXISTS mark_stale BOOL NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS price_source TEXT NULL;

-- reset_close fills have no source config/tid/wallet.
ALTER TABLE paper_fills ALTER COLUMN config_id DROP NOT NULL;
ALTER TABLE paper_fills ALTER COLUMN source_tid DROP NOT NULL;
ALTER TABLE paper_fills ALTER COLUMN source_wallet DROP NOT NULL;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'paper_fills_kind_check') THEN
        ALTER TABLE paper_fills ADD CONSTRAINT paper_fills_kind_check
            CHECK (kind IN ('trade','reset_close'));
    END IF;
END $$;

CREATE INDEX IF NOT EXISTS idx_paper_fills_account_epoch_created
    ON paper_fills (account_id, epoch, created_at DESC);

CREATE TABLE IF NOT EXISTS paper_account_resets (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id      UUID NOT NULL REFERENCES paper_accounts(id) ON DELETE CASCADE,
    epoch_from      INT NOT NULL,
    epoch_to        INT NOT NULL,
    at              TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    actor           UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    params          JSONB NOT NULL DEFAULT '{}'::jsonb,
    snapshot        JSONB NOT NULL DEFAULT '{}'::jsonb,
    idempotency_key TEXT NOT NULL,
    UNIQUE (account_id, idempotency_key)
);

CREATE TABLE IF NOT EXISTS position_contributions (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id   UUID NOT NULL REFERENCES paper_accounts(id) ON DELETE CASCADE,
    epoch        INT NOT NULL,
    config_id    UUID NOT NULL REFERENCES copy_configs(id) ON DELETE CASCADE,
    coin         TEXT NOT NULL,
    side         TEXT NOT NULL CHECK (side IN ('LONG','SHORT')),
    size         NUMERIC(30,12) NOT NULL DEFAULT 0,
    entry_price  NUMERIC(30,12) NOT NULL DEFAULT 0,
    realized_pnl NUMERIC(30,12) NOT NULL DEFAULT 0,
    opened_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    closed_at    TIMESTAMPTZ NULL
);

CREATE INDEX IF NOT EXISTS idx_position_contributions_lookup
    ON position_contributions (account_id, epoch, coin, side, config_id);

CREATE TABLE IF NOT EXISTS copy_signal_fills (
    id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    signal_id  UUID NOT NULL REFERENCES copy_signals(id) ON DELETE CASCADE,
    config_id  UUID NOT NULL REFERENCES copy_configs(id) ON DELETE CASCADE,
    tid        BIGINT NOT NULL,
    coin       TEXT NOT NULL,
    side       TEXT NOT NULL,
    size       NUMERIC(30,12) NOT NULL,
    price      NUMERIC(30,12) NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (config_id, tid)
);

CREATE INDEX IF NOT EXISTS idx_copy_signal_fills_signal
    ON copy_signal_fills (signal_id);

CREATE TABLE IF NOT EXISTS fee_schedule (
    account_id UUID PRIMARY KEY REFERENCES paper_accounts(id) ON DELETE CASCADE,
    taker_bps  INT NOT NULL DEFAULT 5 CHECK (taker_bps BETWEEN 0 AND 1000),
    maker_bps  INT NOT NULL DEFAULT 2 CHECK (maker_bps BETWEEN 0 AND 1000),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS mark_snapshot (
    venue_id UUID NOT NULL REFERENCES venues(id) ON DELETE CASCADE,
    coin     TEXT NOT NULL,
    mark     NUMERIC(30,12) NOT NULL,
    at       TIMESTAMPTZ NOT NULL,
    source   TEXT NOT NULL DEFAULT 'hyperliquid_allmids',
    PRIMARY KEY (venue_id, coin)
);

CREATE TABLE IF NOT EXISTS copy_watch_slots (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    scope_type  TEXT NOT NULL DEFAULT 'global',
    scope_key   TEXT NOT NULL DEFAULT 'global',
    wallet      TEXT NOT NULL,
    slot_group  TEXT NOT NULL CHECK (slot_group IN ('persistent','viewer','reserve')),
    state       TEXT NOT NULL DEFAULT 'active' CHECK (state IN ('active','released')),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    released_at TIMESTAMPTZ NULL,
    UNIQUE (scope_type, scope_key, wallet)
);

CREATE INDEX IF NOT EXISTS idx_copy_watch_slots_group_state
    ON copy_watch_slots (slot_group, state);

CREATE TABLE IF NOT EXISTS migration_state (
    id         TEXT PRIMARY KEY,
    account_id UUID NULL REFERENCES paper_accounts(id) ON DELETE CASCADE,
    step       TEXT NOT NULL,
    status     TEXT NOT NULL,
    detail     JSONB NOT NULL DEFAULT '{}'::jsonb,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
