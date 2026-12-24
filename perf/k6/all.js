import watchlistScenario from './scenarios/watchlist-read.js';
import followsScenario from './scenarios/follows-read.js';
import scannerScenario from './scenarios/scanner-read.js';
import overviewScenario from './scenarios/overview-read.js';
import { discover } from './lib/setup.js';
import { thresholds } from './lib/thresholds.js';
import { envInt, envFloat, envStr } from './lib/config.js';

const DURATION = envStr('PERF_DURATION', '60s');

export function watchlistRead(state) { watchlistScenario(state); }
export function followsRead(state) { followsScenario(state); }
export function scannerRead(state) { scannerScenario(state); }
export function overviewRead(state) { overviewScenario(state); }

export const options = {
  scenarios: {
    watchlist_read: {
      executor: 'constant-arrival-rate',
      exec: 'watchlistRead',
      rate: envFloat('PERF_WATCHLIST_RATE', 2),
      timeUnit: '1s',
      duration: DURATION,
      preAllocatedVUs: envInt('PERF_WATCHLIST_PRE_VUS', 20),
      maxVUs: envInt('PERF_WATCHLIST_MAX_VUS', 100),
    },
    follows_read: {
      executor: 'constant-arrival-rate',
      exec: 'followsRead',
      rate: envFloat('PERF_FOLLOWS_RATE', 2),
      timeUnit: '1s',
      duration: DURATION,
      preAllocatedVUs: envInt('PERF_FOLLOWS_PRE_VUS', 20),
      maxVUs: envInt('PERF_FOLLOWS_MAX_VUS', 80),
    },
    scanner_read: {
      executor: 'constant-arrival-rate',
      exec: 'scannerRead',
      rate: envFloat('PERF_SCANNER_RATE', 4),
      timeUnit: '1s',
      duration: DURATION,
      preAllocatedVUs: envInt('PERF_SCANNER_PRE_VUS', 20),
      maxVUs: envInt('PERF_SCANNER_MAX_VUS', 80),
    },
    overview_read: {
      executor: 'constant-arrival-rate',
      exec: 'overviewRead',
      rate: envFloat('PERF_OVERVIEW_RATE', 2),
      timeUnit: '1s',
      duration: DURATION,
      preAllocatedVUs: envInt('PERF_OVERVIEW_PRE_VUS', 20),
      maxVUs: envInt('PERF_OVERVIEW_MAX_VUS', 80),
    },
  },
  thresholds: thresholds([
    'watchlist_list', 'watchlist_misc', 'follows_list', 'group_detail', 'group_compare',
    'scanner', 'wallet_sync', 'market', 'overview', 'overview_series', 'bucket',
  ]),
};

export function setup() {
  return discover({ warmup: true });
}
