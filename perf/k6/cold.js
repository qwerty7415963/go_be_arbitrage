import { batch } from './lib/http.js';
import { login } from './lib/setup.js';
import { thresholds } from './lib/thresholds.js';
import { envInt, envStr, VENUE, PERIOD } from './lib/config.js';

// Cold first-call measurement. This script intentionally performs no warm-up:
// clear the perf venue's overview series snapshot + bucket read-model rows,
// restart the backend, then run this script so every request below is the
// first call for that resource.
const ITERATIONS = envInt('PERF_COLD_ITERATIONS', 1);
const VUS = envInt('PERF_COLD_VUS', 1);

export const options = {
  scenarios: {
    cold_read: {
      executor: 'shared-iterations',
      vus: VUS,
      iterations: ITERATIONS,
      maxDuration: envStr('PERF_COLD_MAX_DURATION', '120s'),
    },
  },
  thresholds: thresholds(['cold_overview', 'cold_bucket']),
};

export function setup() {
  const token = login();
  return {
    token: token,
    pnlBucket: envStr('PERF_PNL_BUCKET', 'profitable'),
    accountBucket: envStr('PERF_ACCOUNT_BUCKET', 'large'),
  };
}

export default function (state) {
  const venueQ = 'venue=' + encodeURIComponent(VENUE);
  const bucketQ = venueQ + '&period=' + PERIOD + '&range=30D';
  const items = [
    { path: '/v1/traders/overview?' + venueQ, token: state.token, area: 'cold_overview', op: 'cold_overview', timeout: '120s' },
    { path: '/v1/traders/overview/series?' + venueQ, token: state.token, area: 'cold_overview', op: 'cold_overview_series', timeout: '120s' },
  ];
  [
    { kind: 'pnl', id: state.pnlBucket },
    { kind: 'account', id: state.accountBucket },
  ].forEach(function (b) {
    const base = '/v1/traders/overview/buckets/' + b.kind + '/' + b.id;
    items.push({ path: base + '?' + bucketQ, token: state.token, area: 'cold_bucket', op: 'cold_bucket_detail', timeout: '120s' });
    items.push({ path: base + '/wallets?' + bucketQ + '&sort=equity&dir=desc&page=1&limit=20', token: state.token, area: 'cold_bucket', op: 'cold_bucket_wallets', timeout: '120s' });
    items.push({ path: base + '/markets?' + bucketQ + '&sort=notional&dir=desc&page=1&limit=20', token: state.token, area: 'cold_bucket', op: 'cold_bucket_markets', timeout: '120s' });
  });
  batch(items);
}
