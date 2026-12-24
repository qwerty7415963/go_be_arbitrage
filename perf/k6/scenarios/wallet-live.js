import { sleep } from 'k6';
import { discover } from '../lib/setup.js';
import { batch, get, ok } from '../lib/http.js';
import { thresholds } from '../lib/thresholds.js';
import { envInt, envStr } from '../lib/config.js';

const VUS = envInt('PERF_LIVE_VUS', 2);
const DURATION = envStr('PERF_LIVE_DURATION', envStr('PERF_DURATION', '60s'));

export const options = {
  scenarios: {
    wallet_live: {
      executor: 'constant-vus',
      vus: VUS,
      duration: DURATION,
    },
  },
  thresholds: thresholds(['live', 'live_warm']),
};

export function setup() {
  // No warmup: live tabs must exercise the OnDemandCache + mock HL path.
  return discover({ warmup: false });
}

function pick(arr) { return arr[Math.floor(Math.random() * arr.length)]; }

function perfPath(wallet, venue) {
  const period = pick(['1D', '7D', '30D', 'ALL']);
  const mode = pick(['perps', 'combined']);
  const seriesOnly = Math.random() < 0.3 ? '&series_only=true' : '';
  return '/v1/traders/' + wallet + '/performance?venue=' + venue + '&period=' + period + '&mode=' + mode + seriesOnly;
}

export default function (state) {
  const wallet = pick(state.wallets);
  const v = state.venue;
  // First pass: distinct on-demand cache keys (cold for the mock upstream).
  batch([
    { path: '/v1/traders/' + wallet + '/positions?venue=' + v, area: 'live', op: 'live_positions' },
    { path: '/v1/traders/' + wallet + '/activity?venue=' + v + '&limit=20', area: 'live', op: 'live_activity' },
    { path: '/v1/traders/' + wallet + '/balances?venue=' + v, area: 'live', op: 'live_balances' },
    { path: '/v1/traders/' + wallet + '/fills?venue=' + v + '&limit=50', area: 'live', op: 'live_fills' },
    { path: '/v1/traders/' + wallet + '/orders?venue=' + v + '&status=open&limit=50', area: 'live', op: 'live_orders_open' },
    { path: '/v1/traders/' + wallet + '/orders?venue=' + v + '&status=historical&limit=50', area: 'live', op: 'live_orders_historical' },
    { path: '/v1/traders/' + wallet + '/transfers?venue=' + v + '&days=30&limit=50', area: 'live', op: 'live_transfers' },
    { path: perfPath(wallet, v), area: 'live', op: 'live_performance' },
    { path: '/v1/traders/' + wallet + '?venue=' + v + '&period=30D&live=1', area: 'live', op: 'live_detail' },
  ]);

  // Second pass: immediate repeats hit OnDemandCache (12s TTL for most tabs).
  batch([
    { path: '/v1/traders/' + wallet + '/positions?venue=' + v, area: 'live_warm', op: 'live_positions_warm' },
    { path: '/v1/traders/' + wallet + '/balances?venue=' + v, area: 'live_warm', op: 'live_balances_warm' },
  ]);

  sleep(0.3 + Math.random() * 0.5);
}
