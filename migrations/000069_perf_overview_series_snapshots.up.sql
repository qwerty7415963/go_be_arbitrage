CREATE TABLE IF NOT EXISTS trader_overview_series_snapshots (
    venue_id    UUID PRIMARY KEY REFERENCES venues(id) ON DELETE CASCADE,
    computed_at TIMESTAMPTZ NOT NULL,
    payload     JSONB NOT NULL
);
