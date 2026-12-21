import { sleep } from 'k6';
import { discover } from '../lib/setup.js';
import { batch, get, post, ok, dataOf } from '../lib/http.js';
import { thresholds } from '../lib/thresholds.js';
import { envInt, envFloat, envStr, PERIOD } from '../lib/config.js';

const RATE = envFloat('PERF_WATCHLIST_RATE', 2);
const DURATION = envStr('PERF_DURATION', '60s');

export const options = {
  scenarios: {
    watchlist_read: {
      executor: 'constant-arrival-rate',
      rate: RATE,
      timeUnit: '1s',
      duration: DURATION,
      preAllocatedVUs: envInt('PERF_WATCHLIST_PRE_VUS', 20),
      maxVUs: envInt('PERF_WATCHLIST_MAX_VUS', 100),
    },
  },
  thresholds: thresholds(['watchlist_list', 'watchlist_misc', 'follows_list', 'group_detail', 'group_compare']),
};

export function setup() {
  return discover({ warmup: false });
}

function pick(arr) { return arr[Math.floor(Math.random() * arr.length)]; }

function groupsList(state) {
  const sort = pick(['name', 'account_value', 'unrealized_pnl', 'roi', 'volume', 'win_rate', 'updated_at']);
  const dir = sort === 'name' ? 'asc' : 'desc';
  const path = '/v1/trader-groups?page=1&page_size=20&period=' + PERIOD + '&sort=' + sort + '&dir=' + dir;
  ok(get(path, state.token, 'watchlist_list', 'groups_list'), 'groups_list');
}

function groupsOverview(state) {
  batch([
    { path: '/v1/trader-groups/overview?period=' + PERIOD, token: state.token, area: 'watchlist_misc', op: 'groups_overview' },
    { path: '/v1/trader-groups?page=1&page_size=100&period=' + PERIOD, token: state.token, area: 'watchlist_list', op: 'compact_groups' },
  ]);
}

function groupsCompare(state) {
  const ids = state.groupIds.slice(0, Math.min(5, state.groupIds.length));
  if (ids.length < 2) return;
  ok(post('/v1/trader-groups/compare', { group_ids: ids, period: PERIOD }, state.token, 'group_compare', 'groups_compare'), 'groups_compare');
}

function groupDetailBundle(state) {
  const id = pick(state.groupIds);
  batch([
    { path: '/v1/trader-groups/' + id, token: state.token, area: 'group_detail', op: 'group_get' },
    { path: '/v1/trader-groups/' + id + '/members?period=' + PERIOD + '&page=1&page_size=100', token: state.token, area: 'group_detail', op: 'group_members' },
    { path: '/v1/trader-groups/' + id + '/stats?period=' + PERIOD, token: state.token, area: 'group_detail', op: 'group_stats' },
    { path: '/v1/trader-groups/' + id + '/performance?period=' + PERIOD, token: state.token, area: 'group_detail', op: 'group_performance' },
  ]);
}

function groupSecondaryBundle(state) {
  const id = pick(state.groupIds);
  batch([
    { path: '/v1/trader-groups/' + id + '/activity?limit=20', token: state.token, area: 'group_detail', op: 'group_activity' },
    { path: '/v1/trader-groups/' + id + '/positions', token: state.token, area: 'group_detail', op: 'group_positions' },
    { path: '/v1/trader-groups/' + id + '/exposure?period=' + PERIOD, token: state.token, area: 'group_detail', op: 'group_exposure' },
    { path: '/v1/trader-groups/' + id + '/alerts', token: state.token, area: 'group_detail', op: 'group_alerts' },
    { path: '/v1/trader-groups/' + id + '/alert-events?limit=20', token: state.token, area: 'group_detail', op: 'group_alert_events' },
    { path: '/v1/trader-groups/alerts/unread-count', token: state.token, area: 'group_detail', op: 'group_alerts_unread' },
  ]);
}

function followsList(state) {
  const sort = pick(['followed_at', 'account_value', 'roi', 'volume', 'win_rate']);
  const path = '/v1/trader-follows?page=1&page_size=20&period=' + PERIOD + '&sort=' + sort + '&dir=desc&filter=all';
  ok(get(path, state.token, 'follows_list', 'follows_list'), 'follows_list');
}

function followsMisc(state) {
  const wallet = pick(state.wallets);
  batch([
    { path: '/v1/trader-follows/keys', token: state.token, area: 'watchlist_misc', op: 'follows_keys' },
    { path: '/v1/trader-follows/overview?period=' + PERIOD, token: state.token, area: 'watchlist_misc', op: 'follows_overview' },
    { path: '/v1/trader-follows/' + state.venue + '/' + wallet, token: state.token, area: 'watchlist_misc', op: 'follows_status' },
  ]);
}

export default function (state) {
  const r = Math.random();
  if (r < 0.17) groupsList(state);
  else if (r < 0.30) groupsOverview(state);
  else if (r < 0.37) groupsCompare(state);
  else if (r < 0.62) groupDetailBundle(state);
  else if (r < 0.78) groupSecondaryBundle(state);
  else if (r < 0.93) followsList(state);
  else followsMisc(state);
  sleep(0.2 + Math.random() * 0.6);
}
