import { sleep } from 'k6';
import { discover } from '../lib/setup.js';
import { batch, post, ok, dataOf } from '../lib/http.js';
import { thresholds } from '../lib/thresholds.js';
import { envInt, envFloat, envStr, PERIOD, MARKET } from '../lib/config.js';

const RATE = envFloat('PERF_SCANNER_RATE', 4);
const DURATION = envStr('PERF_DURATION', '60s');

export const options = {
  scenarios: {
    scanner_read: {
      executor: 'constant-arrival-rate',
      rate: RATE,
      timeUnit: '1s',
      duration: DURATION,
      preAllocatedVUs: envInt('PERF_SCANNER_PRE_VUS', 20),
      maxVUs: envInt('PERF_SCANNER_MAX_VUS', 80),
    },
  },
  thresholds: thresholds(['scanner', 'wallet_sync', 'market']),
};

export function setup() {
  return discover({ warmup: true });
}

function pick(arr) { return arr[Math.floor(Math.random() * arr.length)]; }

function searchBody(state, extra) {
  const sorts = ['pnl', 'win_rate', 'volume', 'roi', 'trade_count', 'last_trade'];
  const body = {
    venue: state.venue,
    period: PERIOD,
    sort_by: pick(sorts),
    sort_direction: Math.random() < 0.8 ? 'desc' : 'asc',
    limit: 20,
    page: Math.random() < 0.8 ? 1 : 2,
  };
  if (Math.random() < 0.35) body.pnl_min = 0;
  if (Math.random() < 0.3) body.win_rate_min = 50;
  if (Math.random() < 0.25) body.volume_min = 100000;
  if (extra) Object.keys(extra).forEach(function (k) { body[k] = extra[k]; });
  return body;
}

function search(state) {
  ok(post('/v1/traders/search', searchBody(state), null, 'scanner', 'search'), 'search');
}

function searchCursorWalk(state) {
  // The cursor is sealed over the query fingerprint: the second page must use
  // exactly the same filters/sort as the first one.
  const base = searchBody(state, { page: undefined, cursor: '' });
  const first = post('/v1/traders/search', base, null, 'scanner', 'search_cursor_first');
  ok(first, 'search_cursor_first');
  const meta = (function () { try { return first.json('meta'); } catch (e) { return null; } })();
  if (!meta || !meta.cursor) return;
  const next = Object.assign({}, base, { cursor: meta.cursor });
  ok(post('/v1/traders/search', next, null, 'scanner', 'search_cursor'), 'search_cursor_next');
}

function marketBundle(state) {
  batch([
    { path: '/v1/traders/markets/' + MARKET + '?venue=' + state.venue, area: 'market', op: 'market_detail' },
    { path: '/v1/traders/markets/' + MARKET + '/wallets?venue=' + state.venue + '&sort=' + pick(['volume', 'pnl', 'trades', 'win_rate', 'last_trade', 'open_notional', 'open_upnl', 'leverage']) + '&dir=desc&page=1&limit=20', area: 'market', op: 'market_wallets' },
    { path: '/v1/traders/markets/' + MARKET + '/trades?venue=' + state.venue + '&side=' + pick(['all', 'long', 'short']) + '&page=1&limit=20', area: 'market', op: 'market_trades' },
  ]);
}

function walletSyncedBundle(state) {
  const wallet = pick(state.wallets);
  const period = pick(['1D', '7D', '30D', 'ALL']);
  batch([
    { path: '/v1/traders/' + wallet + '?venue=' + state.venue + '&period=' + period + '&sync=1', area: 'wallet_sync', op: 'wallet_detail_sync' },
    { path: '/v1/traders/' + wallet + '/performance?venue=' + state.venue + '&period=' + period + '&mode=' + pick(['perps', 'combined']) + '&sync=1', area: 'wallet_sync', op: 'wallet_performance_sync' },
  ]);
}

export default function (state) {
  const r = Math.random();
  if (r < 0.45) search(state);
  else if (r < 0.60) searchCursorWalk(state);
  else if (r < 0.82) marketBundle(state);
  else walletSyncedBundle(state);
  sleep(0.15 + Math.random() * 0.45);
}
