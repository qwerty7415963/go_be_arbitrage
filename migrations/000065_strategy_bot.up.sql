-- Strategy Bot (TS -> WASM) P1 schema — contract v1.1 §4.2.
-- Additive: strategy definitions/artifacts, backtest runs/trades/equity,
-- venue fee schedule, instrument liquidity, OHLCV klines.

CREATE TABLE IF NOT EXISTS strategy_bots (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id   UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    name        TEXT NOT NULL,
    symbol      TEXT NOT NULL,
    source      TEXT NOT NULL,
    params      JSONB NOT NULL DEFAULT '{}'::jsonb,
    status      TEXT NOT NULL DEFAULT 'DRAFT' CHECK (status IN ('DRAFT', 'COMPILED', 'DISABLED')),
    mode        TEXT NOT NULL DEFAULT 'PAPER' CHECK (mode IN ('PAPER', 'LIVE_MANUAL', 'LIVE_AUTO')),
    artifact_id UUID NULL,
    created_by  UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_strategy_bots_tenant_created
    ON strategy_bots (tenant_id, created_at DESC);

CREATE TABLE IF NOT EXISTS strategy_artifacts (
    id               UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    strategy_id      UUID NOT NULL REFERENCES strategy_bots(id) ON DELETE CASCADE,
    source           TEXT NOT NULL,
    wasm             BYTEA NOT NULL,
    sha256           TEXT NOT NULL UNIQUE,
    compiler_version TEXT NOT NULL,
    schema_version   INT NOT NULL,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_strategy_artifacts_strategy_created
    ON strategy_artifacts (strategy_id, created_at DESC);

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'strategy_bots_artifact_id_fkey') THEN
        ALTER TABLE strategy_bots
            ADD CONSTRAINT strategy_bots_artifact_id_fkey
            FOREIGN KEY (artifact_id) REFERENCES strategy_artifacts(id) ON DELETE SET NULL;
    END IF;
END $$;

CREATE TABLE IF NOT EXISTS backtest_runs (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    strategy_id UUID NOT NULL REFERENCES strategy_bots(id) ON DELETE CASCADE,
    tenant_id   UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    status      TEXT NOT NULL DEFAULT 'PENDING' CHECK (status IN ('PENDING', 'RUNNING', 'COMPLETED', 'FAILED')),
    params      JSONB NOT NULL DEFAULT '{}'::jsonb,
    started_at  TIMESTAMPTZ NULL,
    finished_at TIMESTAMPTZ NULL,
    metrics     JSONB NOT NULL DEFAULT '{}'::jsonb
);

CREATE INDEX IF NOT EXISTS idx_backtest_runs_strategy_started
    ON backtest_runs (strategy_id, started_at DESC);

CREATE INDEX IF NOT EXISTS idx_backtest_runs_tenant
    ON backtest_runs (tenant_id);

CREATE TABLE IF NOT EXISTS backtest_trades (
    id     UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    run_id UUID NOT NULL REFERENCES backtest_runs(id) ON DELETE CASCADE,
    seq    INT NOT NULL,
    ts     TIMESTAMPTZ NOT NULL,
    symbol TEXT NOT NULL,
    side   TEXT NOT NULL,
    qty    NUMERIC(30,12) NOT NULL,
    price  NUMERIC(30,12) NOT NULL,
    fee    NUMERIC(30,12) NOT NULL DEFAULT 0,
    pnl    NUMERIC(30,12) NOT NULL DEFAULT 0,
    UNIQUE (run_id, seq)
);

CREATE TABLE IF NOT EXISTS backtest_equity (
    run_id UUID NOT NULL REFERENCES backtest_runs(id) ON DELETE CASCADE,
    ts     TIMESTAMPTZ NOT NULL,
    equity NUMERIC(30,12) NOT NULL,
    PRIMARY KEY (run_id, ts)
);

CREATE TABLE IF NOT EXISTS venue_fee_schedule (
    venue_id   UUID PRIMARY KEY REFERENCES venues(id) ON DELETE CASCADE,
    taker_bps  INT NOT NULL,
    maker_bps  INT NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS instrument_liquidity (
    venue_id       UUID NOT NULL REFERENCES venues(id) ON DELETE CASCADE,
    instrument_id  UUID NOT NULL REFERENCES instruments(id) ON DELETE CASCADE,
    avg_spread_bps NUMERIC(12,4) NULL,
    avg_impact_bps NUMERIC(12,4) NULL,
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (venue_id, instrument_id)
);

CREATE TABLE IF NOT EXISTS ohlcv (
    venue_id  UUID NOT NULL REFERENCES venues(id) ON DELETE CASCADE,
    symbol    TEXT NOT NULL,
    timeframe TEXT NOT NULL,
    ts        TIMESTAMPTZ NOT NULL,
    o         NUMERIC(30,12) NOT NULL,
    h         NUMERIC(30,12) NOT NULL,
    l         NUMERIC(30,12) NOT NULL,
    c         NUMERIC(30,12) NOT NULL,
    v         NUMERIC(30,12) NOT NULL,
    PRIMARY KEY (venue_id, symbol, timeframe, ts)
);

CREATE INDEX IF NOT EXISTS idx_ohlcv_symbol_tf_ts
    ON ohlcv (symbol, timeframe, ts DESC);
