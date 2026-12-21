import { req, ok, dataOf } from './http.js';
import { VENUE, EMAIL, PASSWORD, MARKET, PERIOD, envInt, envFloat } from './config.js';

function mustData(res, label, expected) {
  expected = expected || [200];
  if (expected.indexOf(res.status) === -1) {
    throw new Error(label + ' failed: HTTP ' + res.status + ' ' + String(res.body).slice(0, 300));
  }
  const data = dataOf(res);
  if (data === null || data === undefined) {
    throw new Error(label + ': missing data in response');
  }
  return data;
}

export function login() {
  if (__ENV.PERF_TOKEN) return __ENV.PERF_TOKEN;
  const res = req('POST', '/v1/auth/login', {
    area: 'setup',
    op: 'login',
    body: { email: EMAIL, password: PASSWORD },
  });
  if (res.status !== 200) {
    throw new Error('perf login failed (HTTP ' + res.status + '). Run perf-seed or set PERF_TOKEN. ' + String(res.body).slice(0, 200));
  }
  const data = res.json('data');
  if (!data || !data.access_token) throw new Error('perf login response missing access_token');
  return data.access_token;
}

// discover logs in once, loads fixture ids from the API, and optionally warms
// the overview/bucket/market caches. Returned data is shared read-only by VUs.
export function discover(opts) {
  opts = opts || {};
  const token = login();
  const venueQ = 'venue=' + encodeURIComponent(VENUE);

  const groupsRes = req('GET', '/v1/trader-groups?page=1&page_size=100&period=' + PERIOD + '&sort=name&dir=asc', {
    token: token, area: 'setup', op: 'discover_groups', timeout: '120s',
  });
  const groups = mustData(groupsRes, 'discover groups');
  if (!Array.isArray(groups) || groups.length === 0) {
    throw new Error('no perf groups found; run "go run ./perf/seed" against the perf database');
  }

  const followsRes = req('GET', '/v1/trader-follows?page=1&page_size=100&period=' + PERIOD + '&sort=followed_at&dir=desc&filter=all', {
    token: token, area: 'setup', op: 'discover_follows', timeout: '120s',
  });
  const follows = mustData(followsRes, 'discover follows');
  const wallets = [];
  const seen = {};
  (Array.isArray(follows) ? follows : []).forEach(function (f) {
    const a = f.wallet_address;
    if (a && !seen[a] && wallets.length < 40) { seen[a] = true; wallets.push(a); }
  });
  if (wallets.length === 0) {
    throw new Error('no perf follows found; run "go run ./perf/seed" against the perf database');
  }

  const ovRes = req('GET', '/v1/traders/overview?' + venueQ, {
    area: 'setup', op: 'discover_overview', timeout: '120s',
  });
  const overview = mustData(ovRes, 'discover overview');
  function pickBucket(list, kind) {
    const arr = Array.isArray(list) ? list : [];
    const nonEmpty = arr.filter(function (b) { return b && b.wallet_count > 0; });
    const chosen = nonEmpty.length > 0 ? nonEmpty[0] : arr[0];
    if (!chosen || !chosen.id) {
      throw new Error('overview returned no ' + kind + ' buckets; run perf-seed');
    }
    return { kind: kind, id: chosen.id };
  }
  const pnlBucket = pickBucket(overview.pnl_buckets, 'pnl');
  const accountBucket = pickBucket(overview.account_buckets, 'account');

  const state = {
    token: token,
    venue: VENUE,
    period: PERIOD,
    market: MARKET,
    groupIds: groups.map(function (g) { return g.id; }),
    groupId: groups[0].id,
    wallets: wallets,
    pnlBucket: pnlBucket,
    accountBucket: accountBucket,
    followsTotal: follows.length,
  };

  if (opts.warmup !== false) {
    const items = [
      { path: '/v1/traders/overview?' + venueQ, op: 'warm_overview' },
      { path: '/v1/traders/overview/series?' + venueQ, op: 'warm_overview_series' },
    ];
    [pnlBucket, accountBucket].forEach(function (b) {
      items.push({ path: '/v1/traders/overview/buckets/' + b.kind + '/' + b.id + '?' + venueQ + '&period=' + PERIOD + '&range=30D', op: 'warm_bucket_detail', timeout: '120s' });
      items.push({ path: '/v1/traders/overview/buckets/' + b.kind + '/' + b.id + '/wallets?' + venueQ + '&period=' + PERIOD + '&sort=equity&dir=desc&page=1&limit=20', op: 'warm_bucket_wallets', timeout: '120s' });
      items.push({ path: '/v1/traders/overview/buckets/' + b.kind + '/' + b.id + '/markets?' + venueQ + '&period=' + PERIOD + '&range=30D&sort=notional&dir=desc&page=1&limit=20', op: 'warm_bucket_markets', timeout: '120s' });
    });
    items.push({ path: '/v1/traders/markets/' + MARKET + '?' + venueQ, op: 'warm_market' });
    items.push({ path: '/v1/traders/markets/' + MARKET + '/wallets?' + venueQ + '&sort=volume&dir=desc&page=1&limit=20', op: 'warm_market_wallets' });
    items.push({ path: '/v1/traders/markets/' + MARKET + '/trades?' + venueQ + '&page=1&limit=20', op: 'warm_market_trades' });
    items.forEach(function (it) {
      req('GET', it.path, { token: token, area: 'setup', op: it.op, timeout: it.timeout || '60s' });
    });
  }
  return state;
}

export function rate(name, def) { return envFloat(name, def); }
export function perVUs(name, def) { return envInt(name, def); }
