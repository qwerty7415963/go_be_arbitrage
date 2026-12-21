import { batch, get, post, req, ok, dataOf } from './http.js';
import { spareWallet, PERIOD } from './config.js';

function idOf(res) {
  const d = dataOf(res);
  return d && d.id ? d.id : null;
}

// runGroupLifecycle creates a disposable group, exercises every group/alerts
// mutation and alias, removes its members, and deletes the group. Returns the
// created ids so smoke/write flows can assert cleanup.
export function runGroupLifecycle(state, suffix, slotBase) {
  const venue = state.venue;
  const token = state.token;
  const name = 'perf-w-' + suffix;
  const created = post('/v1/trader-groups', { name: name, description: 'perf write lifecycle' }, token, 'writes', 'group_create');
  ok(created, 'group_create', [201]);
  const groupId = idOf(created);
  const out = { groupId: groupId, duplicateId: null };
  if (!groupId) return out;

  ok(req('PATCH', '/v1/trader-groups/' + groupId, { token: token, area: 'writes', op: 'group_update', body: { description: 'updated ' + suffix } }), 'group_update');
  ok(req('PATCH', '/v1/trader-groups/' + groupId + '/favorite', { token: token, area: 'writes', op: 'group_favorite', body: { is_favorite: true } }), 'group_favorite');
  const dup = post('/v1/trader-groups/' + groupId + '/duplicate', { name: name + '-dup' }, token, 'writes', 'group_duplicate');
  ok(dup, 'group_duplicate', [201]);
  out.duplicateId = idOf(dup);

  const w1 = spareWallet(slotBase);
  const w2 = spareWallet(slotBase + 1);
  const members = [
    { venue: venue, wallet_address: w1, note: 'perf one' },
    { venue: venue, wallet_address: w2, note: 'perf two' },
  ];
  ok(post('/v1/trader-groups/' + groupId + '/members', { members: members }, token, 'writes', 'group_members_add'), 'group_members_add');
  batch([
    { path: '/v1/trader-groups/' + groupId + '/members?period=' + PERIOD + '&page=1&page_size=100', token: token, area: 'writes', op: 'group_members_list' },
    { path: '/v1/trader-groups/' + groupId, token: token, area: 'writes', op: 'group_get_after_add' },
  ]);
  ok(req('PATCH', '/v1/trader-groups/' + groupId + '/members', {
    token: token, area: 'writes', op: 'group_members_patch',
    body: { members: [{ venue: venue, wallet_address: w1, note: 'perf note updated' }] },
  }), 'group_members_patch');

  const alertA = post('/v1/trader-groups/' + groupId + '/alerts', {
    name: 'perf alert A ' + suffix, type: 'realized_pnl_reaches', params: { threshold: 1000 },
    cooldown_seconds: 300, enabled: true, notify_in_app: true,
  }, token, 'writes', 'alert_create');
  ok(alertA, 'alert_create', [201]);
  const alertAId = idOf(alertA);
  const alertB = post('/v1/trader-groups/' + groupId + '/alerts', {
    name: 'perf alert B ' + suffix, type: 'roi_reaches', params: { threshold: 10 },
  }, token, 'writes', 'alert_create');
  ok(alertB, 'alert_create_alias', [201]);
  const alertBId = idOf(alertB);
  out.alertAId = alertAId;
  out.alertBId = alertBId;

  batch([
    { path: '/v1/trader-groups/' + groupId + '/alerts', token: token, area: 'writes', op: 'alerts_list' },
    { path: '/v1/trader-groups/' + groupId + '/alert-events?limit=20', token: token, area: 'writes', op: 'alert_events_list' },
    { path: '/v1/trader-alerts/unread-count', token: token, area: 'writes', op: 'alerts_unread_count' },
    { path: '/v1/trader-groups/alerts/unread-count', token: token, area: 'writes', op: 'alerts_unread_count_alias' },
  ]);
  if (alertAId) {
    ok(req('PATCH', '/v1/trader-alerts/' + alertAId, { token: token, area: 'writes', op: 'alert_update', body: { enabled: false } }), 'alert_update');
  }
  if (alertBId) {
    ok(req('PATCH', '/v1/trader-groups/alerts/' + alertBId, { token: token, area: 'writes', op: 'alert_update_alias', body: { params: { threshold: 20 } } }), 'alert_update_alias');
  }
  ok(post('/v1/trader-groups/' + groupId + '/alert-events/read-all', {}, token, 'writes', 'alert_events_read_all'), 'alert_events_read_all');
  if (alertAId) {
    ok(req('DELETE', '/v1/trader-alerts/' + alertAId, { token: token, area: 'writes', op: 'alert_delete' }), 'alert_delete', [204]);
  }
  if (alertBId) {
    ok(req('DELETE', '/v1/trader-groups/alerts/' + alertBId, { token: token, area: 'writes', op: 'alert_delete_alias' }), 'alert_delete_alias', [204]);
  }

  ok(req('DELETE', '/v1/trader-groups/' + groupId + '/members', {
    token: token, area: 'writes', op: 'group_members_remove',
    body: { members: members },
  }), 'group_members_remove');
  // AddMembers auto-ensures follows; remove them so spare wallets stay clean.
  ok(req('DELETE', '/v1/trader-follows', {
    token: token, area: 'writes', op: 'follows_bulk_unfollow_cleanup',
    body: { wallets: members },
  }), 'follows_bulk_unfollow_cleanup');

  if (out.duplicateId) {
    ok(req('DELETE', '/v1/trader-groups/' + out.duplicateId, { token: token, area: 'writes', op: 'group_delete_duplicate' }), 'group_delete_duplicate', [204]);
  }
  ok(req('DELETE', '/v1/trader-groups/' + groupId, { token: token, area: 'writes', op: 'group_delete' }), 'group_delete', [204]);
  return out;
}

// runFollowLifecycle exercises follow-one, follow preferences/status, and bulk
// follow/unfollow on two spare wallets that were never in the seeded watchlist.
export function runFollowLifecycle(state, slotBase) {
  const venue = state.venue;
  const token = state.token;
  const one = spareWallet(slotBase);
  const bulk = spareWallet(slotBase + 1);
  const onePath = '/v1/trader-follows/' + venue + '/' + one;

  ok(req('PUT', onePath, { token: token, area: 'writes', op: 'follow_one', body: { notify_enabled: true } }), 'follow_one');
  batch([
    { path: onePath, token: token, area: 'writes', op: 'follow_status' },
    { path: onePath + '/preferences', method: 'PATCH', token: token, area: 'writes', op: 'follow_preferences', body: { notify_enabled: false, alias: 'perf-temp-' + slotBase } },
  ]);
  ok(req('DELETE', onePath, { token: token, area: 'writes', op: 'unfollow_one' }), 'unfollow_one');

  ok(post('/v1/trader-follows', {
    wallets: [{ venue: venue, wallet_address: bulk, notify_enabled: true, alias: 'perf-bulk' }],
  }, token, 'writes', 'follows_bulk_follow'), 'follows_bulk_follow');
  ok(req('DELETE', '/v1/trader-follows', {
    token: token, area: 'writes', op: 'follows_bulk_unfollow',
    body: { wallets: [{ venue: venue, wallet_address: bulk }] },
  }), 'follows_bulk_unfollow');
  return { one: one, bulk: bulk };
}
