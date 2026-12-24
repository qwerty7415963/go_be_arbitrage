import { sleep } from 'k6';
import { discover } from '../lib/setup.js';
import { batch, get, ok } from '../lib/http.js';
import { thresholds } from '../lib/thresholds.js';
import { envInt, envFloat, envStr, PERIOD } from '../lib/config.js';

const RATE = envFloat('PERF_FOLLOWS_RATE', 3);
const DURATION = envStr('PERF_DURATION', '60s');

export const options = {
  scenarios: {
    follows_read: {
      executor: 'constant-arrival-rate',
      rate: RATE,
      timeUnit: '1s',
      duration: DURATION,
      preAllocatedVUs: envInt('PERF_FOLLOWS_PRE_VUS', 20),
      maxVUs: envInt('PERF_FOLLOWS_MAX_VUS', 80),
    },
  },
  thresholds: thresholds(['follows_list', 'watchlist_misc']),
};

export function setup() {
  return discover({ warmup: false });
}

function pick(arr) { return arr[Math.floor(Math.random() * arr.length)]; }

export default function (state) {
  const r = Math.random();
  if (r < 0.5) {
    const sort = pick(['followed_at', 'account_value', 'realized_pnl', 'roi', 'volume', 'win_rate']);
    const path = '/v1/trader-follows?page=' + (Math.random() < 0.8 ? 1 : 2) + '&page_size=20&period=' + PERIOD + '&sort=' + sort + '&dir=desc&filter=all';
    ok(get(path, state.token, 'follows_list', 'follows_list'), 'follows_list');
  } else if (r < 0.8) {
    batch([
      { path: '/v1/trader-follows/keys', token: state.token, area: 'watchlist_misc', op: 'follows_keys' },
      { path: '/v1/trader-follows/overview?period=' + PERIOD, token: state.token, area: 'watchlist_misc', op: 'follows_overview' },
    ]);
  } else {
    const wallet = pick(state.wallets);
    ok(get('/v1/trader-follows/' + state.venue + '/' + wallet, state.token, 'watchlist_misc', 'follows_status'), 'follows_status');
  }
  sleep(0.2 + Math.random() * 0.6);
}
