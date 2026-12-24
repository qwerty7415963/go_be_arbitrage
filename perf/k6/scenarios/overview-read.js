import { sleep } from 'k6';
import { discover } from '../lib/setup.js';
import { batch } from '../lib/http.js';
import { thresholds } from '../lib/thresholds.js';
import { envInt, envFloat, envStr, PERIOD } from '../lib/config.js';

const RATE = envFloat('PERF_OVERVIEW_RATE', 2);
const DURATION = envStr('PERF_DURATION', '60s');

export const options = {
  scenarios: {
    overview_read: {
      executor: 'constant-arrival-rate',
      rate: RATE,
      timeUnit: '1s',
      duration: DURATION,
      preAllocatedVUs: envInt('PERF_OVERVIEW_PRE_VUS', 20),
      maxVUs: envInt('PERF_OVERVIEW_MAX_VUS', 80),
    },
  },
  thresholds: thresholds(['overview', 'overview_series', 'bucket']),
};

export function setup() {
  return discover({ warmup: true });
}

function overviewBundle(state) {
  batch([
    { path: '/v1/traders/overview?venue=' + state.venue, area: 'overview', op: 'overview' },
    { path: '/v1/traders/overview/series?venue=' + state.venue, area: 'overview_series', op: 'overview_series' },
  ]);
}

function bucketBundle(state, bucket, variant) {
  const period = variant === 0 ? PERIOD : pickPeriod();
  const range = variant === 0 ? '30D' : pickRange();
  const walletSort = pick(['equity', 'win_rate', 'volume', 'pnl', 'bias']);
  const marketSort = pick(['notional', 'upnl', 'traders']);
  batch([
    { path: '/v1/traders/overview/buckets/' + bucket.kind + '/' + bucket.id + '?venue=' + state.venue + '&period=' + period + '&range=' + range, area: 'bucket', op: 'bucket_detail' },
    { path: '/v1/traders/overview/buckets/' + bucket.kind + '/' + bucket.id + '/wallets?venue=' + state.venue + '&period=' + period + '&sort=' + walletSort + '&dir=desc&page=' + (Math.random() < 0.8 ? 1 : 2) + '&limit=20', area: 'bucket', op: 'bucket_wallets' },
    { path: '/v1/traders/overview/buckets/' + bucket.kind + '/' + bucket.id + '/markets?venue=' + state.venue + '&period=' + period + '&range=' + range + '&sort=' + marketSort + '&dir=desc&page=1&limit=20', area: 'bucket', op: 'bucket_markets' },
  ]);
}

function pick(arr) { return arr[Math.floor(Math.random() * arr.length)]; }
function pickPeriod() { return ['1D', '7D', '30D', 'ALL'][Math.floor(Math.random() * 4)]; }
function pickRange() { return ['24H', '7D', '30D'][Math.floor(Math.random() * 3)]; }

export default function (state) {
  const r = Math.random();
  if (r < 0.35) overviewBundle(state);
  else if (r < 0.68) bucketBundle(state, state.pnlBucket, 0);
  else if (r < 0.9) bucketBundle(state, state.accountBucket, 0);
  else bucketBundle(state, Math.random() < 0.5 ? state.pnlBucket : state.accountBucket, 1);
  sleep(0.2 + Math.random() * 0.6);
}
