import { sleep } from 'k6';
import { discover } from '../lib/setup.js';
import { runGroupLifecycle, runFollowLifecycle } from '../lib/watchlist-writes.js';
import { thresholds } from '../lib/thresholds.js';
import { envInt, envStr } from '../lib/config.js';

const RATE = envInt('PERF_WRITES_RATE', 1);
const TIME_UNIT = envStr('PERF_WRITES_TIME_UNIT', '2s');
const DURATION = envStr('PERF_DURATION', '60s');

export const options = {
  scenarios: {
    watchlist_writes: {
      executor: 'constant-arrival-rate',
      rate: RATE,
      timeUnit: TIME_UNIT,
      duration: DURATION,
      preAllocatedVUs: envInt('PERF_WRITES_PRE_VUS', 5),
      maxVUs: envInt('PERF_WRITES_MAX_VUS', 20),
    },
  },
  thresholds: thresholds(['writes']),
};

export function setup() {
  return discover({ warmup: false });
}

export default function (state) {
  const suffix = __VU + '-' + __ITER + '-' + Math.floor(Math.random() * 1000000);
  // Each VU owns a disjoint spare slot block; iterations within a VU are
  // sequential and clean up before the next one starts.
  const baseSlot = ((__VU - 1) * 6) % 400;
  runGroupLifecycle(state, suffix, baseSlot);
  runFollowLifecycle(state, baseSlot + 2);
  sleep(0.1 + Math.random() * 0.3);
}
