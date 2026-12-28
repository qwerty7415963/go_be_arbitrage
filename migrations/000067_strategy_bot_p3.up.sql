-- Strategy Bot P3: live sessions + durable state + transactional outbox —
-- contract v1.3 §6.2.

CREATE TABLE IF NOT EXISTS strategy_sessions (
    id               UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    strategy_id      UUID NOT NULL REFERENCES strategy_bots(id) ON DELETE CASCADE,
    tenant_id        UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    mode             TEXT NOT NULL CHECK (mode IN ('PAPER', 'LIVE_MANUAL', 'LIVE_AUTO')),
    status           TEXT NOT NULL DEFAULT 'STARTING'
                     CHECK (status IN ('STARTING', 'RUNNING', 'STOPPED', 'FAILED')),
    venue_id         UUID NOT NULL REFERENCES venues(id),
    instrument_id    UUID NOT NULL REFERENCES instruments(id),
    venue_account_id UUID NULL REFERENCES venue_accounts(id),
    started_at       TIMESTAMPTZ NULL,
    ended_at         TIMESTAMPTZ NULL
);

CREATE INDEX IF NOT EXISTS idx_strategy_sessions_strategy_status
    ON strategy_sessions (strategy_id, status);

CREATE INDEX IF NOT EXISTS idx_strategy_sessions_tenant
    ON strategy_sessions (tenant_id);

CREATE TABLE IF NOT EXISTS strategy_checkpoints (
    session_id     UUID NOT NULL REFERENCES strategy_sessions(id) ON DELETE CASCADE,
    schema_version INT NOT NULL,
    state          BYTEA NOT NULL,
    event_cursor   BIGINT NOT NULL,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (session_id, schema_version, event_cursor)
);

CREATE TABLE IF NOT EXISTS strategy_events (
    session_id UUID NOT NULL REFERENCES strategy_sessions(id) ON DELETE CASCADE,
    seq        BIGINT NOT NULL,
    type       TEXT NOT NULL,
    payload    JSONB NOT NULL DEFAULT '{}'::jsonb,
    PRIMARY KEY (session_id, seq)
);

CREATE TABLE IF NOT EXISTS strategy_intent_outbox (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    session_id      UUID NOT NULL REFERENCES strategy_sessions(id) ON DELETE CASCADE,
    idempotency_key TEXT NOT NULL UNIQUE,
    client_order_id TEXT NOT NULL,
    payload         JSONB NOT NULL DEFAULT '{}'::jsonb,
    status          TEXT NOT NULL DEFAULT 'PENDING'
                    CHECK (status IN ('PENDING', 'SENT', 'FAILED')),
    attempts        INT NOT NULL DEFAULT 0,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    sent_at         TIMESTAMPTZ NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_strategy_intent_outbox_client_order
    ON strategy_intent_outbox (session_id, client_order_id);

CREATE INDEX IF NOT EXISTS idx_strategy_intent_outbox_status_created
    ON strategy_intent_outbox (status, created_at ASC);
