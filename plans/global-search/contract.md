# Global Search — API & Data Contract v1.0

> **Status:** Approved v1.0
> **Date:** 2026-12-02
> **Canonical:** `go_be_arbitrage/plans/global-search/contract.md`
> **Mirror:** `FE_arbitrage/plans/global-search/contract.md` (byte-identical)
> **Change control:** any change requires human approval + version bump + mirror sync. Workers are read-only on this file.

## 1. Scope & precedence

Adds a global search surface for wallets and markets:

- Inline search in the shared app header, plus a `Cmd/Ctrl+K` command palette.
- Recent searches stored locally.
- Clicking a wallet opens `/[locale]/traders/[address]?venue=<venue>`.
- Clicking a market opens `/[locale]/traders/markets/[market]?venue=<venue>`.

Precedence: hard rules > RAO v1 > this contract > repo `AGENTS.md` > task instructions.

Non-goals:

- Search over groups, follows, notes, or tags.
- Full-text/fuzzy search over wallet metrics.
- Server-side recent-search persistence.
- Search on the marketing landing page (only the shared `AppLayout` header).
- A venue picker inside wallet detail.

## 2. Decisions

| Area | Decision |
| --- | --- |
| Architecture | New full-stack endpoint; no client-side registry crawl. |
| Matching | Two tiers: exact/prefix/contains, then `pg_trgm` fuzzy fallback. |
| Venue scope | All active venues. |
| Wallet dedupe | One result per address; `venues[]` lists every matching venue. |
| Market dedupe | One result per `(venue, market)`; each is a distinct detail page. |
| Recent searches | `localStorage`, max 8, client-only. |
| Wallet detail | Extended to accept `?venue=` and pass it through every tab/query. |
| Market detail | Already accepts `?venue=`; no route change. |

## 3. Data sources

### 3.1 Wallets

Source: `trader_registry` joined to `venues`.

- Only `venues.status = 'ACTIVE'`.
- `trader_registry.wallet_address` is lowercase and `0x`-prefixed.
- `display_name` may be `NULL`.
- Address exact/prefix search is case-insensitive after normalization.
- Display-name search is case-insensitive.

### 3.2 Markets

Source is the union of:

1. `venue_instruments` where:
   - `venue_instruments.status = 'ACTIVE'`
   - joined `venues.status = 'ACTIVE'`
   - joined `instruments.instrument_type = 'PERP'`
2. `watched_markets` where:
   - joined `venues.status = 'ACTIVE'`
   - left-joined instrument metadata when available

Dedupe the union by `(venue_id, market)`. Set `watched = true` when any source row is from `watched_markets`.

`market` is the venue-specific symbol used by the trader market-detail route (for example `BTC` on Hyperliquid, `BTCUSDT` on Binance).

## 4. API contract

### 4.1 Endpoint

```http
GET /v1/search/suggest?q=<query>&limit=<1..10>
```

Public endpoint; a valid JWT is optional and must not change behavior.

### 4.2 Request rules

| Field | Type | Rules |
| --- | --- | --- |
| `q` | string | Trimmed. Minimum 2 characters, maximum 100 characters. Required for non-empty results. |
| `limit` | integer | Optional. Default `5`. Clamped to `1..10` per group. |

Behavior:

- `len(trim(q)) < 2` returns `200` with both arrays empty.
- `len(trim(q)) > 100` returns `400` `COMMON-902`.
- Invalid/non-integer `limit` falls back to the default `5`.
- The endpoint is read-only and must not call upstream venues.
- Server timeout: 5 seconds.
- Rate limit: 300 requests/minute/IP, `429` `RATE_LIMITED` with `Retry-After`.

### 4.3 Response envelope

```json
{
  "success": true,
  "data": {
    "query": "btc",
    "wallets": [],
    "markets": []
  }
}
```

Rules:

- `data.wallets` and `data.markets` are always arrays, never `null`.
- `data.query` is the normalized query echoed back.

### 4.4 Wallet item

```json
{
  "address": "0x1234567890abcdef1234567890abcdef12345678",
  "display_name": "Smart Money",
  "venue": "hyperliquid",
  "venues": [
    { "code": "hyperliquid", "name": "Hyperliquid" },
    { "code": "binance", "name": "Binance" }
  ],
  "match": "address_prefix"
}
```

| Field | Type | Notes |
| --- | --- | --- |
| `address` | string | Lowercase `0x` address. |
| `display_name` | string \| null | Registry display name. |
| `venue` | string | Best venue code, used for redirect. |
| `venues` | array | All matching active venues, best first. At least one. |
| `match` | string | See match enum. |

### 4.5 Market item

```json
{
  "venue": "hyperliquid",
  "venue_name": "Hyperliquid",
  "market": "BTC",
  "base_asset": "BTC",
  "canonical_symbol": "BTCUSD",
  "instrument_type": "PERP",
  "watched": true,
  "match": "exact_symbol"
}
```

| Field | Type | Notes |
| --- | --- | --- |
| `venue` | string | Venue code; used for `?venue=`. |
| `venue_name` | string | Human-readable venue name. |
| `market` | string | Venue symbol used in the detail route. |
| `base_asset` | string \| null | From `instruments` when available. |
| `canonical_symbol` | string \| null | From `instruments` when available. |
| `instrument_type` | string \| null | `PERP` for known instruments; may be null for watched-only markets. |
| `watched` | boolean | True when present in `watched_markets`. |
| `match` | string | See match enum. |

### 4.6 Match enum

Allowed values:

- Wallet: `exact_address`, `address_prefix`, `display_name`, `fuzzy`
- Market: `exact_symbol`, `symbol_prefix`, `base_asset`, `contains`, `fuzzy`

### 4.7 Error envelope

```json
{
  "success": false,
  "error": {
    "code": "COMMON-902",
    "message": "query too long"
  }
}
```

| Status | Code | Condition |
| --- | --- | --- |
| 400 | `COMMON-902` | Query exceeds 100 characters or malformed input. |
| 429 | `RATE_LIMITED` | Rate limit exceeded. |
| 500 | `COMMON-999` | Internal error. |

## 5. Search algorithm

### 5.1 Normalization

```text
raw      = trim(q)
lower    = lowercase(raw)
compact  = collapseWhitespace(lower)
isFull   = /^0x[0-9a-f]{40}$/.test(lower)
addrQ    = lower starts with "0x" ? lower : "0x" + lower   (when lower is all hex)
```

Rules:

- If `len(compact) < 2`, return empty.
- If `isFull`, the wallet query is treated as exact-address only; skip fuzzy and market search.
- Market matching uses `lower`.
- Display-name matching uses `lower`.

### 5.2 Wallet ranking

Tier 1:

| Condition | Score |
| --- | ---: |
| `wallet_address = addrQ` | 1000 |
| `wallet_address LIKE addrQ || '%'` | 900 |
| `lower(display_name) = lower` | 800 |
| `lower(display_name) LIKE lower || '%'` | 700 |
| `lower(display_name) LIKE '%' || lower || '%'` | 600 |

Tier 2 (fuzzy, display name only):

| Condition | Score |
| --- | ---: |
| `lower(display_name) % lower` | `similarity(...) * 500` |

### 5.3 Market ranking

Tier 1:

| Condition | Score |
| --- | ---: |
| `lower(venue_symbol) = lower` | 1000 |
| `lower(base_asset) = lower` | 950 |
| `lower(canonical_symbol) = lower` | 900 |
| `lower(venue_symbol) LIKE lower || '%'` | 850 |
| `lower(base_asset) LIKE lower || '%'` | 800 |
| `lower(canonical_symbol) LIKE lower || '%'` | 750 |
| Any field `LIKE '%' || lower || '%'` | 600 |

Tier 2 (fuzzy):

| Condition | Score |
| --- | ---: |
| `lower(venue_symbol) % lower` OR `lower(base_asset) % lower` OR `lower(canonical_symbol) % lower` | `greatest(similarity(...)) * 500` |

### 5.4 Fuzzy fallback

Run tier 2 only when all are true:

- Query length is at least 3 characters.
- The query is not a full address.
- Tier 1 returned fewer than 3 results **for that group**.

Tier 2:

- Uses the `pg_trgm` `%` operator (default similarity threshold `0.3`).
- Fetches at most `limit - tier1Count` items.
- Excludes items already returned by tier 1.
- Does not run for the market group when the query is a full address.

### 5.5 Ordering

Final ordering inside each group:

1. `score DESC`
2. Market only: `watched DESC`
3. Venue `hyperliquid` first
4. Shorter label first
5. Label ASC
6. Venue code ASC

### 5.6 Dedupe

Wallets:

- Group by lowercase `address`.
- Keep the highest score.
- Primary `venue` = highest-ranked venue, preferring `hyperliquid`, then alphabetical.
- `venues` = all matching venues, best-first, deduped by code.

Markets:

- Group by `(venue_id, market)`.
- Merge `watched` with logical OR.
- Keep the highest score.

### 5.7 Limits

- Final result: at most `limit` wallets and `limit` markets.
- Empty groups are serialized as `[]`.
- Repository candidate fetch may over-fetch (for example `limit * 3`) to allow dedupe.

## 6. Database requirements

Migration `000048_global_search_indexes`:

```sql
CREATE EXTENSION IF NOT EXISTS pg_trgm;

CREATE INDEX IF NOT EXISTS idx_trader_registry_wallet_prefix
  ON trader_registry (wallet_address text_pattern_ops);

CREATE INDEX IF NOT EXISTS idx_trader_registry_display_trgm
  ON trader_registry USING gin (lower(display_name) gin_trgm_ops);

CREATE INDEX IF NOT EXISTS idx_venue_instruments_symbol_prefix
  ON venue_instruments (lower(venue_symbol) text_pattern_ops);

CREATE INDEX IF NOT EXISTS idx_venue_instruments_symbol_trgm
  ON venue_instruments USING gin (lower(venue_symbol) gin_trgm_ops);

CREATE INDEX IF NOT EXISTS idx_instruments_base_prefix
  ON instruments (lower(base_asset) text_pattern_ops);

CREATE INDEX IF NOT EXISTS idx_instruments_base_trgm
  ON instruments USING gin (lower(base_asset) gin_trgm_ops);

CREATE INDEX IF NOT EXISTS idx_instruments_canonical_prefix
  ON instruments (lower(canonical_symbol) text_pattern_ops);
```

Down migration drops these indexes only. The `pg_trgm` extension stays installed (migration 017 already installs it).

No new tables. No writes to existing tables.

## 7. Frontend behavior

### 7.1 Placement

- Shared `AppLayout` header only.
- Desktop (`lg+`): inline search input.
- Mobile: search icon opens a dialog.
- `Cmd/Ctrl+K`: opens the same search dialog.
- Marketing landing page is out of scope.

### 7.2 Autocomplete

- Minimum query length: 2 characters.
- Debounce: 250 ms.
- Request limit: 5 per group.
- Cancel the previous request with `AbortController`.
- Keep the previous result while a new request is in flight.
- Client cache: 30 seconds.
- Show loading, empty, and error states with retry.

### 7.3 Keyboard and accessibility

- `ArrowDown` / `ArrowUp`: move the active item.
- `Enter`: open the active item, else the first item.
- `Escape`: close the dropdown/dialog.
- Input: `role="combobox"`, `aria-expanded`, `aria-controls`, `aria-activedescendant`.
- Options: `role="option"`.
- Status regions use `aria-live`.

### 7.4 Recent searches

- Storage key: `hyperscan.recent-searches.v1`.
- Max 8 entries.
- Shape:

```ts
interface RecentSearch {
  id: string;       // wallet:<address> | market:<venue>:<market>
  kind: 'wallet' | 'market';
  label: string;
  subtitle?: string;
  path: string;     // no locale prefix
  venue: string;
  ts: number;
}
```

- Write only when the user clicks a result.
- Dedupe by `id`, newest first.
- Clear-all action.
- Corrupt/unknown JSON is ignored safely.
- Selecting a recent entry navigates with the current locale.

### 7.5 Redirects

Wallet:

```text
/traders/{address}?venue={venueCode}
```

Market:

```text
/traders/markets/{encodeURIComponent(market)}?venue={venueCode}
```

Use the locale-aware router from `@/i18n/navigation`.

### 7.6 Wallet detail venue support

`/[locale]/traders/[address]` must honor `?venue=`:

- Server fetch of `detail` and `performance` includes `venue`.
- Client detail page and every tab/hook include `venue`.
- Query keys include `venue`.
- Tabs: positions, balances, orders, fills, trades, transfers, performance.
- WebSocket subscriptions run only for `hyperliquid`; other venues use REST only.
- Missing `venue` keeps the current default (`hyperliquid`) to preserve existing behavior.

Market detail already honors `?venue=`; no route change.

## 8. Testing requirements

### Backend

- Unit: normalization, ranking, fuzzy trigger, wallet dedupe, empty-array serialization.
- Handler: default/clamped limit, short query, oversized query, service error, rate limit.
- Integration (DB): exact/prefix/display/fuzzy wallet search; exact/prefix/fuzzy market search; watched-market union; disabled venue exclusion; wallet venue dedupe.
- Update `docs/TESTPLAN.md`.
- Run `swag init -g cmd/server/main.go -o docs`.

### Frontend

- Unit: recent-search storage, search service params/abort, global search rendering, keyboard navigation, debounce, redirects.
- Unit: wallet detail passes `venue` through hooks and query keys.
- E2E: inline search, `Cmd/Ctrl+K`, wallet redirect with venue, market redirect with venue, recent persistence, empty/error states.
- Update `docs/test-cases.md`.
- Run `pnpm lint`, `pnpm type-check`, targeted `pnpm test`, targeted `pnpm test:e2e`.

## 9. Acceptance criteria

1. Typing a wallet prefix/name shows matching wallet suggestions with venue badges.
2. Typing a market symbol/base asset shows matching market suggestions with venue badges.
3. `bitcon` finds `BTC` via fuzzy fallback.
4. Clicking a wallet navigates to wallet detail with the correct `?venue=`.
5. Clicking a market navigates to market detail with the correct `?venue=`.
6. Wallet detail shows data for the requested venue, not always Hyperliquid.
7. Recent searches survive reload and are capped at 8.
8. `Cmd/Ctrl+K` opens the search dialog.
9. Search results and wallet detail remain usable with the keyboard alone.
10. No search endpoint call is made for fewer than 2 characters.

## 10. Change control

- Any change to the endpoint, response shape, ranking, venue scope, or redirect contract requires:
  1. Human approval.
  2. Version bump in this file.
  3. Byte-identical mirror update in `FE_arbitrage/plans/global-search/contract.md`.
- FE and BE workers must not edit this file independently.
