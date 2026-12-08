-- Scheduler batch selection scans trader_sync_state by venue + data vintage and
-- retries errored wallets by due time. Indexes only; no data changes.
CREATE INDEX IF NOT EXISTS idx_trader_sync_state_scan
    ON trader_sync_state (venue_id, last_fills_sync_at, updated_at);

CREATE INDEX IF NOT EXISTS idx_trader_sync_state_error_due
    ON trader_sync_state (venue_id, updated_at)
    WHERE sync_status = 'error';
