-- Overview now serves one fixed view (30D, realized_pnl). Drop snapshot rows
-- for the period/metric combinations that are no longer used.
DELETE FROM trader_overview_snapshots
WHERE period <> '30D' OR pnl_metric <> 'realized_pnl';
