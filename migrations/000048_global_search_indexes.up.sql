CREATE EXTENSION IF NOT EXISTS pg_trgm;

CREATE INDEX IF NOT EXISTS idx_trader_registry_wallet_prefix
  ON trader_registry (wallet_address text_pattern_ops);

CREATE INDEX IF NOT EXISTS idx_trader_registry_display_trgm
  ON trader_registry USING gin (lower(display_name) gin_trgm_ops);

CREATE INDEX IF NOT EXISTS idx_venue_instruments_symbol_prefix
  ON venue_instruments (lower(venue_symbol) text_pattern_ops);

CREATE INDEX IF NOT EXISTS idx_venue_instruments_symbol_trgm
  ON venue_instruments USING gin (lower(venue_symbol) gin_trgm_ops);

CREATE INDEX IF NOT EXISTS idx_instruments_base_prefix
  ON instruments (lower(base_asset) text_pattern_ops);

CREATE INDEX IF NOT EXISTS idx_instruments_base_trgm
  ON instruments USING gin (lower(base_asset) gin_trgm_ops);

CREATE INDEX IF NOT EXISTS idx_instruments_canonical_prefix
  ON instruments (lower(canonical_symbol) text_pattern_ops);
