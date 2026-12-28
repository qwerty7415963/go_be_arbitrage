-- Strategy Bot P2 data groups — contract v1.2 §5.2.
-- Additive: order-flow snapshots and trade tape for P2 host functions/recorder.

CREATE TABLE IF NOT EXISTS ob_snapshots (
    venue_id UUID NOT NULL REFERENCES venues(id) ON DELETE CASCADE,
    symbol   TEXT NOT NULL,
    ts       TIMESTAMPTZ NOT NULL,
    levels   JSONB NOT NULL DEFAULT '{}'::jsonb,
    PRIMARY KEY (venue_id, symbol, ts)
);

CREATE INDEX IF NOT EXISTS idx_ob_snapshots_ts
    ON ob_snapshots (ts);

CREATE TABLE IF NOT EXISTS trade_tape (
    venue_id  UUID NOT NULL REFERENCES venues(id) ON DELETE CASCADE,
    symbol    TEXT NOT NULL,
    ts        TIMESTAMPTZ NOT NULL,
    price     NUMERIC(30,12) NOT NULL,
    qty       NUMERIC(30,12) NOT NULL,
    side      TEXT NOT NULL,
    aggressor BOOLEAN NOT NULL,
    PRIMARY KEY (venue_id, symbol, ts)
);

CREATE INDEX IF NOT EXISTS idx_trade_tape_ts
    ON trade_tape (ts);
