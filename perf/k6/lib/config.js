export const BASE_URL = (__ENV.BASE_URL || 'http://host.docker.internal:8080').replace(/\/+$/, '');
export const VENUE = __ENV.PERF_VENUE || 'perf-hyperliquid';
export const EMAIL = __ENV.PERF_EMAIL || 'perf-load@arbitrage.local';
export const PASSWORD = __ENV.PERF_PASSWORD || 'PerfLoadPass123!';
export const MARKET = __ENV.PERF_MARKET || 'BTC';
export const PERF_WALLETS = envInt('PERF_WALLETS', 100000);
export const PERIOD = '30D';

export function envInt(name, def) {
  const raw = __ENV[name];
  if (raw === undefined || raw === '') return def;
  const n = parseInt(raw, 10);
  return Number.isFinite(n) && n > 0 ? n : def;
}

export function envFloat(name, def) {
  const raw = __ENV[name];
  if (raw === undefined || raw === '') return def;
  const n = parseFloat(raw);
  return Number.isFinite(n) && n > 0 ? n : def;
}

export function envStr(name, def) {
  const raw = __ENV[name];
  return raw === undefined || raw === '' ? def : raw;
}

// perfWallet reproduces perf/seed's deterministic address formula:
// 0xbeef + 36 zero-padded hex digits of (index+1), 0-based index.
export function perfWallet(index) {
  return '0xbeef' + (index + 1).toString(16).padStart(36, '0');
}

// spareWallet returns a seeded registry wallet outside the follow/group set
// grown by the seeder (which only touches the first few thousand cohort rows).
export function spareWallet(slot) {
  const idx = Math.max(0, PERF_WALLETS - 1 - (slot % 500));
  return perfWallet(idx);
}
