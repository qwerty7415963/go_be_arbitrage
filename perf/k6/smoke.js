import { discover } from './lib/setup.js';
import { batch, get, post, req, ok, dataOf } from './lib/http.js';
import { runGroupLifecycle, runFollowLifecycle } from './lib/watchlist-writes.js';
import { thresholds } from './lib/thresholds.js';
import { PERIOD, MARKET } from './lib/config.js';

// One pass over every endpoint in the Watchlist, Trader Scanner, and Overview
// areas (including wallet/group/bucket/market detail and mutations). Latency
// thresholds are intentionally omitted here; smoke only enforces correctness.
export const options = {
  vus: 1,
  iterations: 1,
  thresholds: thresholds([]),
};

export function setup() {
  return discover({ warmup: true });
}

function meta(res) {
  try { return res.json('meta'); } catch (e) { return null; }
}

function firstEventIds(res) {
  const d = dataOf(res);
  const items = d && Array.isArray(d.items) ? d.items : [];
  return items.map(function (it) { return it.id; }).filter(function (id) { return !!id; });
}

export default function (state) {
  const token = state.token;
  const v = state.venue;
  const gid = state.groupId;
  const wallet = state.wallets[0];
  const q = 'venue=' + v;

  // ---- Watchlist reads -----------------------------------------------------
  batch([
    { path: '/v1/trader-groups?page=1&page_size=20&period=' + PERIOD + '&sort=name&dir=asc', token: token, area: 'watchlist_list', op: 'groups_list' },
    { path: '/v1/trader-groups?page=1&page_size=20&period=' + PERIOD + '&sort=account_value&dir=desc&favorite=false', token: token, area: 'watchlist_list', op: 'groups_list_filtered' },
    { path: '/v1/trader-groups/overview?period=' + PERIOD, token: token, area: 'watchlist_misc', op: 'groups_overview' },
    { path: '/v1/trader-groups/' + gid, token: token, area: 'group_detail', op: 'group_get' },
    { path: '/v1/trader-groups/' + gid + '/members?period=' + PERIOD + '&page=1&page_size=100&sort=wallet_address&dir=asc&filter=all', token: token, area: 'group_detail', op: 'group_members' },
    { path: '/v1/trader-groups/' + gid + '/stats?period=' + PERIOD, token: token, area: 'group_detail', op: 'group_stats' },
    { path: '/v1/trader-groups/' + gid + '/performance?period=' + PERIOD, token: token, area: 'group_detail', op: 'group_performance' },
    { path: '/v1/trader-groups/' + gid + '/activity?limit=20', token: token, area: 'group_detail', op: 'group_activity' },
    { path: '/v1/trader-groups/' + gid + '/positions', token: token, area: 'group_detail', op: 'group_positions' },
    { path: '/v1/trader-groups/' + gid + '/exposure?period=' + PERIOD, token: token, area: 'group_detail', op: 'group_exposure' },
    { path: '/v1/trader-groups/' + gid + '/alerts', token: token, area: 'group_detail', op: 'group_alerts' },
    { path: '/v1/trader-groups/alerts/unread-count', token: token, area: 'group_detail', op: 'group_alerts_unread_count' },
    { path: '/v1/trader-alerts/unread-count', token: token, area: 'group_detail', op: 'trader_alerts_unread_count' },
  ]);
  const eventsRes = get('/v1/trader-groups/' + gid + '/alert-events?limit=20', token, 'group_detail', 'group_alert_events');
  ok(eventsRes, 'group_alert_events');
  const eventIds = firstEventIds(eventsRes);
  if (eventIds.length > 0) {
    ok(req('POST', '/v1/trader-groups/alert-events/' + eventIds[0] + '/read', { token: token, area: 'group_detail', op: 'alert_event_read' }), 'alert_event_read', [204]);
  }
  if (eventIds.length > 1) {
    ok(post('/v1/trader-alert-events/' + eventIds[1] + '/read', {}, token, 'group_detail', 'alert_event_read_alias'), 'alert_event_read_alias', [204]);
  }
  if (state.groupIds.length >= 2) {
    ok(post('/v1/trader-groups/compare', { group_ids: state.groupIds.slice(0, Math.min(3, state.groupIds.length)), period: PERIOD }, token, 'group_detail', 'groups_compare'), 'groups_compare');
  }

  // ---- Follows reads -------------------------------------------------------
  batch([
    { path: '/v1/trader-follows?page=1&page_size=20&period=' + PERIOD + '&sort=followed_at&dir=desc&filter=all', token: token, area: 'follows_list', op: 'follows_list' },
    { path: '/v1/trader-follows/keys', token: token, area: 'watchlist_misc', op: 'follows_keys' },
    { path: '/v1/trader-follows/overview?period=' + PERIOD, token: token, area: 'watchlist_misc', op: 'follows_overview' },
    { path: '/v1/trader-follows/' + v + '/' + wallet, token: token, area: 'watchlist_misc', op: 'follows_status' },
  ]);

  // ---- Scanner: search + synced detail + market detail ---------------------
  const search1 = post('/v1/traders/search', { venue: v, period: PERIOD, sort_by: 'pnl', sort_direction: 'desc', limit: 20, page: 1 }, null, 'scanner', 'search');
  ok(search1, 'search');
  batch([
    { method: 'POST', path: '/v1/traders/search', area: 'scanner', op: 'search_filtered', body: { venue: v, period: PERIOD, pnl_min: 0, win_rate_min: 50, volume_min: 100000, sort_by: 'win_rate', sort_direction: 'desc', limit: 20, page: 2 } },
    { method: 'POST', path: '/v1/traders/search', area: 'scanner', op: 'search_roi_asc', body: { venue: v, period: PERIOD, sort_by: 'roi', sort_direction: 'asc', limit: 20, page: 1 } },
    { path: '/v1/traders/' + wallet + '?venue=' + v + '&period=' + PERIOD + '&sync=1', area: 'wallet_sync', op: 'wallet_detail_sync' },
    { path: '/v1/traders/' + wallet + '/performance?venue=' + v + '&period=' + PERIOD + '&mode=perps&sync=1', area: 'wallet_sync', op: 'wallet_performance_sync' },
    { path: '/v1/traders/markets/' + MARKET + '?venue=' + v, area: 'market', op: 'market_detail' },
    { path: '/v1/traders/markets/' + MARKET + '/wallets?venue=' + v + '&sort=volume&dir=desc&page=1&limit=20', area: 'market', op: 'market_wallets' },
    { path: '/v1/traders/markets/' + MARKET + '/trades?venue=' + v + '&side=all&page=1&limit=20', area: 'market', op: 'market_trades' },
  ]);
  const cursorMeta = meta(search1);
  if (cursorMeta && cursorMeta.cursor) {
    ok(post('/v1/traders/search', { venue: v, period: PERIOD, sort_by: 'pnl', sort_direction: 'desc', limit: 20, cursor: cursorMeta.cursor }, null, 'scanner', 'search_cursor'), 'search_cursor');
  }

  // ---- Overview + bucket detail -------------------------------------------
  batch([
    { path: '/v1/traders/overview?' + q, area: 'overview', op: 'overview' },
    { path: '/v1/traders/overview/series?' + q, area: 'overview_series', op: 'overview_series' },
  ]);
  [state.pnlBucket, state.accountBucket].forEach(function (b) {
    batch([
      { path: '/v1/traders/overview/buckets/' + b.kind + '/' + b.id + '?' + q + '&period=' + PERIOD + '&range=30D', area: 'bucket', op: 'bucket_detail_' + b.kind },
      { path: '/v1/traders/overview/buckets/' + b.kind + '/' + b.id + '/wallets?' + q + '&period=' + PERIOD + '&sort=equity&dir=desc&page=1&limit=20', area: 'bucket', op: 'bucket_wallets_' + b.kind },
      { path: '/v1/traders/overview/buckets/' + b.kind + '/' + b.id + '/markets?' + q + '&period=' + PERIOD + '&range=30D&sort=notional&dir=desc&page=1&limit=20', area: 'bucket', op: 'bucket_markets_' + b.kind },
    ]);
  });

  // ---- Live wallet detail tabs through the mock Hyperliquid client ---------
  batch([
    { path: '/v1/traders/' + wallet + '/positions?venue=' + v, area: 'live', op: 'live_positions' },
    { path: '/v1/traders/' + wallet + '/activity?venue=' + v + '&limit=20', area: 'live', op: 'live_activity' },
    { path: '/v1/traders/' + wallet + '/activity?venue=' + v + '&limit=20&sort=pnl&dir=desc&result=win&side=long', area: 'live', op: 'live_activity_filtered' },
    { path: '/v1/traders/' + wallet + '/balances?venue=' + v, area: 'live', op: 'live_balances' },
    { path: '/v1/traders/' + wallet + '/fills?venue=' + v + '&limit=50', area: 'live', op: 'live_fills' },
    { path: '/v1/traders/' + wallet + '/orders?venue=' + v + '&status=open&limit=50', area: 'live', op: 'live_orders_open' },
    { path: '/v1/traders/' + wallet + '/orders?venue=' + v + '&status=historical&limit=50', area: 'live', op: 'live_orders_historical' },
    { path: '/v1/traders/' + wallet + '/transfers?venue=' + v + '&days=30&limit=50', area: 'live', op: 'live_transfers' },
    { path: '/v1/traders/' + wallet + '/performance?venue=' + v + '&period=30D&mode=perps', area: 'live', op: 'live_performance' },
    { path: '/v1/traders/' + wallet + '/performance?venue=' + v + '&period=7D&mode=perps', area: 'live', op: 'live_performance_7d' },
    { path: '/v1/traders/' + wallet + '/performance?venue=' + v + '&period=ALL&mode=perps', area: 'live', op: 'live_performance_all' },
    { path: '/v1/traders/' + wallet + '/performance?venue=' + v + '&period=1D&mode=combined', area: 'live', op: 'live_performance_combined' },
    { path: '/v1/traders/' + wallet + '/performance?venue=' + v + '&period=30D&mode=combined&series_only=true', area: 'live', op: 'live_performance_series_only' },
    { path: '/v1/traders/' + wallet + '?venue=' + v + '&period=30D&live=1', area: 'live', op: 'live_detail' },
  ]);
  batch([
    { path: '/v1/traders/' + wallet + '/positions?venue=' + v, area: 'live_warm', op: 'live_positions_warm' },
    { path: '/v1/traders/' + wallet + '/balances?venue=' + v, area: 'live_warm', op: 'live_balances_warm' },
  ]);

  // ---- Watchlist mutations (self-cleaning) --------------------------------
  const suffix = 'smoke-' + Date.now().toString(36) + '-' + Math.floor(Math.random() * 10000);
  runGroupLifecycle(state, suffix, 300);
  runFollowLifecycle(state, 310);
}
