// Baseline guardrails from the plan. Each area's p95/p99 can be overridden with
// PERF_P95_<AREA> / PERF_P99_<AREA> (milliseconds) without editing the suite.
const LIMITS = {
  watchlist_list: [300, 600],  // groups list: group summary read model fast path (15m freshness)
  cold_overview: [1500, 3000], // cold overview summary/series with no memory/snapshot warm state
  cold_bucket: [2000, 4000],   // cold bucket detail/wallets/markets before projector warm-up
  watchlist_misc: [800, 1500],  // groups overview, follows keys/overview/status
  follows_list: [300, 600],     // follows list: batched group names + O(follows) in-memory assembly
  group_detail: [1500, 2500],   // group get/members/stats/performance/activity/positions/exposure/alerts
  group_compare: [1000, 2000],  // compare = bounded parallel stats over 2..10 groups
  scanner: [500, 1000],
  wallet_sync: [1000, 2000],    // wallet detail + performance with sync=1 (DB read model)
  market: [1000, 2000],         // market detail/wallets/trades
  overview: [500, 1000],        // trader overview summary (15m in-memory cache, warm)
  overview_series: [500, 1000], // /overview/series warm memory cache + DB snapshot + SWR
  bucket: [2500, 4000],         // bucket detail/wallets/markets (read model or 5m warm cache)
  live: [1500, 3000],           // wallet live tabs against mock HL with -hl-live-pacer 1ms
  live_warm: [300, 600],        // repeated same-wallet call inside OnDemandCache TTL
  writes: [800, 1500],          // watchlist mutations
};

export function thresholds(areas) {
  const out = {
    checks: ['rate>0.99'],
    http_req_failed: ['rate<0.01'],
  };
  areas.forEach(function (area) {
    const def = LIMITS[area];
    if (!def) return;
    const key = area.toUpperCase();
    const p95 = __ENV['PERF_P95_' + key] || def[0];
    const p99 = __ENV['PERF_P99_' + key] || def[1];
    out['http_req_duration{area:' + area + '}'] = ['p(95)<' + p95, 'p(99)<' + p99];
  });
  return out;
}
