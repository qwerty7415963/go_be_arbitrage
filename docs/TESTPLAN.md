# TESTPLAN.md — Comprehensive Test Plan

> Every feature MUST have test cases documented here BEFORE writing code.
> See AGENTS.md for mandatory workflow.

---

## 1. Auth Module (`internal/auth/`)

### 1.1 Email/Password — Unit Tests

| Case | Function | Scenario | Input | Expected |
|------|----------|----------|-------|----------|
| AUTH-U-01 | Register | Success | Valid email + password | User created, JWT + refresh returned |
| AUTH-U-02 | Register | Duplicate email | Existing email | COMMON-904 Conflict |
| AUTH-U-03 | Register | Invalid email format | "not-email" | COMMON-902 Validation |
| AUTH-U-04 | Register | Short password | "ab" | COMMON-902 Validation |
| AUTH-U-05 | Login | Success | Correct credentials | JWT + refresh returned |
| AUTH-U-06 | Login | Non-existent email | Unknown email | AUTH-001 Invalid credentials |
| AUTH-U-07 | Login | Wrong password | Wrong password | AUTH-001 Invalid credentials |
| AUTH-U-08 | Login | Disabled user | User status=DISABLED | AUTH-006 Disabled |
| AUTH-U-09 | Refresh | Success | Valid refresh token | New JWT, old token revoked |
| AUTH-U-10 | Refresh | Token not found | Random token | AUTH-003 Invalid token |
| AUTH-U-11 | Refresh | Token revoked | Already revoked token | AUTH-004 Revoked |
| AUTH-U-12 | Refresh | Token expired | Expired token | AUTH-002 Expired |
| AUTH-U-13 | Logout | Success | Valid user ID | All refresh tokens revoked |
| AUTH-U-14 | ChangePassword | Success | Correct old + valid new | Hash updated, all tokens revoked |
| AUTH-U-15 | ChangePassword | Wrong old password | Wrong old password | AUTH-001 Invalid credentials |
| AUTH-U-16 | ChangePassword | Short new password | "ab" | COMMON-902 Validation |
| AUTH-U-17 | GetUser | Success | Existing user ID | User profile returned |
| AUTH-U-18 | GetUser | Not found | Random UUID | COMMON-903 Not found |
| AUTH-U-19 | EnsureAdmin | Empty email | email="" | nil (skip) |
| AUTH-U-20 | EnsureAdmin | Empty password | password="" | nil (skip) |

### 1.2 Token Operations — Unit Tests

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| AUTH-T-01 | GenerateTokenPair | Admin role | Claims.Role == "admin" |
| AUTH-T-02 | GenerateTokenPair | Empty role defaults to "user" | Claims.Role == "user" |
| AUTH-T-03 | GenerateTokenPair | ExpiresAt in future | ExpiresAt > now |
| AUTH-T-04 | GenerateTokenPair | Different users produce different tokens | token1 != token2 |
| AUTH-T-05 | ValidateToken | Correct claims | All fields match |
| AUTH-T-06 | ValidateToken | Wrong secret | Error |
| AUTH-T-07 | ValidateToken | Expired token | Error |
| AUTH-T-08 | ValidateToken | Invalid format | Error |
| AUTH-T-09 | ValidateToken | Empty string | Error |
| AUTH-T-10 | ValidateToken | Tampered payload | Error |
| AUTH-T-11 | ValidateToken | Concurrent access (100 goroutines) | No errors |
| AUTH-T-12 | hashToken | Deterministic | Same input = same hash |
| AUTH-T-13 | hashToken | Different inputs | Different hashes |
| AUTH-T-14 | hashToken | Length | 64 char hex |
| AUTH-T-15 | generateRefreshToken | Uniqueness | Two calls = different tokens |
| AUTH-T-16 | generateRefreshToken | Length | 64 char hex |

### 1.3 Handler Tests (existing — DB-backed)

| Case | Endpoint | Scenario | Expected |
|------|----------|----------|----------|
| AUTH-H-01 | POST /register | Success | 201 + JWT |
| AUTH-H-02 | POST /register | Duplicate email | 409 |
| AUTH-H-03 | POST /register | Invalid body | 400 |
| AUTH-H-04 | POST /register | Short password | 400 |
| AUTH-H-05 | POST /register | Invalid email | 400 |
| AUTH-H-06 | POST /login | Success | 200 + JWT |
| AUTH-H-07 | POST /login | Wrong password | 400 |
| AUTH-H-08 | POST /login | Non-existent email | 400 |
| AUTH-H-09 | POST /refresh | Success | 200 + new JWT |
| AUTH-H-10 | POST /refresh | Reuse old token | 401 |
| AUTH-H-11 | POST /refresh | Expired token | 401 |
| AUTH-H-12 | POST /logout | No token | 403 |
| AUTH-H-13 | POST /logout | Refresh dies after logout | 401 |
| AUTH-H-14 | POST /change-password | Success | 204 |
| AUTH-H-15 | POST /change-password | Wrong old password | 400 |
| AUTH-H-16 | GET /me | Success | 200 + user data |
| AUTH-H-17 | GET /me | No auth | 403 |

### 1.4 Web3 Wallet — Unit Tests

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| W3-U-01 | isValidEthAddress | Valid 0x + 40 hex | true |
| W3-U-02 | isValidEthAddress | Too short | false |
| W3-U-03 | isValidEthAddress | No 0x prefix | false |
| W3-U-04 | isValidEthAddress | Invalid hex chars | false |
| W3-U-05 | isValidEthAddress | Empty string | false |
| W3-U-06 | normalizeAddress | Mixed case → lowercase | "0xABC" → "0xabc" |
| W3-U-07 | isChainSupported | Supported chain (1) | true |
| W3-U-08 | isChainSupported | Unsupported chain (42) | false |
| W3-U-09 | GenerateNonce | Valid address + chain | Nonce 32 chars, expires > now |
| W3-U-10 | GenerateNonce | Unsupported chain | AUTH-016 |
| W3-U-11 | GenerateNonce | Invalid address | COMMON-902 |
| W3-U-12 | VerifySignature | Invalid SIWE format | AUTH-011 |
| W3-U-13 | VerifySignature | Domain mismatch | AUTH-011 |
| W3-U-14 | VerifySignature | Unsupported chain | AUTH-016 |
| W3-U-15 | VerifySignature | Message expired | AUTH-002 |
| W3-U-16 | VerifySignature | Nonce not found | AUTH-012 |
| W3-U-17 | VerifySignature | Nonce already used | AUTH-013 |
| W3-U-18 | VerifySignature | Invalid signature | AUTH-011 |
| W3-U-19 | VerifySignature | Address mismatch | AUTH-011 |
| W3-U-20 | LinkWallet | Invalid SIWE format | AUTH-011 |
| W3-U-21 | LinkWallet | Domain mismatch | AUTH-011 |
| W3-U-22 | LinkWallet | Chain_id mismatch | AUTH-011 |
| W3-U-23 | LinkWallet | Address mismatch | AUTH-011 |
| W3-U-24 | LinkWallet | Message expired | AUTH-002 |
| W3-U-25 | LinkWallet | Wallet owned by another user | AUTH-014 |
| W3-U-26 | LinkWallet | Already linked (idempotent) | nil |
| W3-U-27 | LinkWallet | Valid link | Wallet created |
| W3-U-28 | UnlinkWallet | Not owned | AUTH-015 |
| W3-U-29 | UnlinkWallet | Last wallet | COMMON-902 |
| W3-U-30 | UnlinkWallet | Valid | nil |
| W3-U-31 | ListWallets | No wallets | Empty array |
| W3-U-32 | ListWallets | Multiple wallets | Return all, primary first |

### 1.5 Web3 Handler Tests

| Case | Endpoint | Scenario | Expected |
|------|----------|----------|----------|
| W3-H-01 | POST /wallet/nonce | Valid address + chain | 200 + nonce |
| W3-H-02 | POST /wallet/nonce | Invalid address | 400 |
| W3-H-03 | POST /wallet/nonce | Unsupported chain | 400 |
| W3-H-04 | POST /wallet/verify | Valid signature | 200 + JWT |
| W3-H-05 | POST /wallet/verify | Invalid SIWE message | 400 |
| W3-H-06 | POST /wallet/verify | Invalid signature | 401 |
| W3-H-07 | POST /wallet/link | Valid (JWT required) | 200 |
| W3-H-08 | POST /wallet/link | No JWT | 401 |
| W3-H-09 | DELETE /wallet/:id | Valid (JWT required) | 204 |
| W3-H-10 | DELETE /wallet/:id | No JWT | 401 |
| W3-H-11 | DELETE /wallet/:id | Not owned | 400 |
| W3-H-12 | GET /wallet/list | Valid (JWT required) | 200 + wallets |
| W3-H-13 | GET /wallet/list | No JWT | 401 |

### 1.6 Integration Tests — Auth Repository

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| AUTH-I-01 | CreateUser | New user | User stored |
| AUTH-I-02 | CreateUser | Duplicate email | Error |
| AUTH-I-03 | GetUserByEmail | Found | User returned |
| AUTH-I-04 | GetUserByEmail | Not found | pgx.ErrNoRows |
| AUTH-I-05 | ExistsByEmail | True | true |
| AUTH-I-06 | ExistsByEmail | False | false |
| AUTH-I-07 | RefreshToken | Lifecycle create→get→revoke→delete | All states correct |
| AUTH-I-08 | DeleteExpired | Removes expired tokens | Count > 0 |
| AUTH-I-09 | UpdateLastLogin | Sets timestamp | Updated |
| AUTH-I-10 | UpdatePasswordHash | Updates hash | New hash stored |

### 1.7 Integration Tests — Web3 Repository

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| W3-I-01 | CreateWallet | New wallet | Stored with verified_at |
| W3-I-02 | GetWalletByAddress | Found | Wallet returned |
| W3-I-03 | GetWalletByAddress | Not found | Error |
| W3-I-04 | GetWalletsByUserID | 3 wallets | Return 3, primary first |
| W3-I-05 | DeleteWallet | Existing | Removed |
| W3-I-06 | SetPrimaryWallet | Update | is_primary updated |
| W3-I-07 | IsWalletOwnedByUser | True/False | Correct result |
| W3-I-08 | CreateNonce | New nonce | Stored |
| W3-I-09 | GetValidNonce | Valid | Returned |
| W3-I-10 | GetValidNonce | Expired | Error |
| W3-I-11 | GetValidNonce | Used | Error |
| W3-I-12 | MarkNonceUsed | Set used | used=TRUE |
| W3-I-13 | CreateUserWithWallet | Transaction | Both user + wallet created |
| W3-I-14 | GetUserByAddress | Found | User returned |
| W3-I-15 | GetUserByAddress | Not found | Error |

### 1.8 E2E Tests — Auth

| Case | Flow | Steps | Expected |
|------|------|-------|----------|
| AUTH-E-01 | Register → Login → Me | register → login → GET /me | User data matches |
| AUTH-E-02 | Login → Refresh → Logout | login → refresh → logout → refresh(fail) | Old token dead |
| AUTH-E-03 | Change Password | register → change-password → login old(fail) → login new(ok) | Password updated |
| AUTH-E-04 | Disabled User | register → disable → refresh(fail) | 403 |
| AUTH-E-05 | Admin Seed | EnsureAdmin → login admin | Admin role |
| W3-E-01 | Wallet-first new user | nonce → sign → verify → GET /me | New user created |
| W3-E-02 | Wallet-first returning user | nonce → sign → verify → verify | Same user_id |
| W3-E-03 | Link wallet to email user | register → link → list | Wallet linked |
| W3-E-04 | Multi-wallet + unlink | link A → link B → list(2) → unlink A → list(1) | Wallet removed |
| W3-E-05 | Nonce replay | nonce → verify(ok) → verify(fail) | AUTH-013 |
| W3-E-06 | Nonce expiry | nonce → wait → verify | AUTH-012 |
| W3-E-07 | Cross-chain replay | sign chain 1 → verify chain 42161 | AUTH-011 |
| W3-E-08 | Rate limit | 6x POST /login → 429 | Rate limited |

---

## 2. Venue Module (`internal/venue/`)

### 2.1 Unit Tests (existing — mock repo)

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| V-U-01 | Create | Valid | Venue created |
| V-U-02 | Create | Duplicate code | COMMON-904 |
| V-U-03 | GetByID | Found | Venue returned |
| V-U-04 | GetByID | Not found | COMMON-903 |
| V-U-05 | GetByCode | Found | Venue returned |
| V-U-06 | GetByCode | Not found | COMMON-903 |
| V-U-07 | List | Multiple | All returned |
| V-U-08 | Update | Valid | Updated |
| V-U-09 | Delete | Valid | Deleted |
| V-U-10 | Delete | Not found | COMMON-903 |

### 2.2 Handler Tests (existing)

| Case | Endpoint | Scenario | Expected |
|------|----------|----------|----------|
| V-H-01 | POST /venues | Valid | 201 |
| V-H-02 | POST /venues | Invalid body | 400 |
| V-H-03 | POST /venues | Duplicate code | 409 |
| V-H-04 | GET /venues/:id | Found | 200 |
| V-H-05 | GET /venues/:id | Invalid ID | 400 |
| V-H-06 | GET /venues/:id | Not found | 404 |
| V-H-07 | GET /venues | Empty list | 200 + [] |
| V-H-08 | PUT /venues/:id | Valid | 200 |

### 2.3 Integration Tests (existing)

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| V-I-01 | Create | Valid | Stored |
| V-I-02 | Create | Duplicate code | Error |
| V-I-03 | List | After create | Returns venue |
| V-I-04 | Update | Change name | Updated |
| V-I-05 | Delete | Remove | Gone |

---

## 3. Instrument Module (`internal/instrument/`)

### 3.1 Unit Tests

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| I-U-01 | Create | Valid instrument | Created |
| I-U-02 | Create | Duplicate symbol | COMMON-904 |
| I-U-03 | GetByID | Found | Returned |
| I-U-04 | GetByID | Not found | COMMON-903 |
| I-U-05 | ListTradable | With reviewed+enabled | Filtered list |
| I-U-06 | EnableTrading | DISCOVERED status | Blocked |
| I-U-07 | EnableTrading | REVIEWED status | Allowed |
| I-U-08 | CreateVenueInstrument | Valid mapping | Created |
| I-U-09 | ListVenueInstruments | By venue_id | Filtered list |

### 3.2 Handler Tests

| Case | Endpoint | Scenario | Expected |
|------|----------|----------|----------|
| I-H-01 | POST /instruments | Valid | 201 |
| I-H-02 | POST /instruments | Invalid body | 400 |
| I-H-03 | GET /instruments/tradable | Filtered | 200 |
| I-H-04 | PUT /instruments/:id/trading | DISCOVERED | 400 |
| I-H-05 | PUT /instruments/:id/trading | REVIEWED | 200 |
| I-H-06 | POST /venue-instruments | Valid | 201 |
| I-H-07 | GET /venue-instruments | By venue_id | 200 |
| I-H-08 | DELETE /instruments/:id | Valid | 204 |

### 3.3 Integration Tests (existing)

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| I-I-01 | Create | Valid | Stored |
| I-I-02 | Create | Duplicate | Error |
| I-I-03 | List | Multiple | Returned |
| I-I-04 | Update | Valid | Updated |
| I-I-05 | Delete | Valid | Removed |

---

## 4. Market Module (`internal/market/`)

### 4.1 Unit Tests (existing)

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| M-U-01 | ConnectionManager | Create connection | Stored |
| M-U-02 | ConnectionManager | Update state | Updated |
| M-U-03 | ConnectionManager | IsConnected | Correct |
| M-U-04 | ConnectionManager | GetVenueConnections | Filtered |
| M-U-05 | ConnectionManager | Remove | Deleted |
| M-U-06 | SubscriptionManager | Subscribe | Added |
| M-U-07 | SubscriptionManager | UpdateStatus | Updated |
| M-U-08 | SubscriptionManager | Unsubscribe | Removed |
| M-U-09 | ParseTradeEvent | Valid JSON | Parsed |
| M-U-10 | ParseTickerEvent | Valid JSON | Parsed |
| M-U-11 | ParseFundingEvent | Valid JSON | Parsed |

### 4.2 Missing Unit Tests (new)

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| M-U-12 | ProcessRawEvent | Trade event | Trade stored |
| M-U-13 | ProcessRawEvent | Ticker event | Ticker stored |
| M-U-14 | ProcessRawEvent | Funding event | Funding stored |
| M-U-15 | ProcessRawEvent | Duplicate event | Deduplicated |
| M-U-16 | ProcessRawEvent | Invalid event | Error |

### 4.3 Handler Tests (new)

| Case | Endpoint | Scenario | Expected |
|------|----------|----------|----------|
| M-H-01 | GET /market/trades | With data | 200 + trades |
| M-H-02 | GET /market/ticker | With data | 200 + tickers |
| M-H-03 | GET /market/funding | With data | 200 + funding |
| M-H-04 | GET /market/subscriptions | Any | 200 + subscriptions |
| M-H-05 | GET /market/subscribe | WebSocket | Upgrade to WS |

### 4.4 Integration Tests (new)

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| M-I-01 | RawRepo.Create | Valid event | Stored |
| M-I-02 | NormalizedRepo | CreateTrade | Stored |
| M-I-03 | NormalizedRepo | CreateTicker | Stored |
| M-I-04 | NormalizedRepo | CreateFunding | Stored |
| M-I-05 | Dedup | SHA-256 hash | Same payload = same hash |

---

## 5. OrderBook Module (`internal/orderbook/`)

### 5.1 Unit Tests (existing — excellent coverage)

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| OB-U-01..22 | Engine | Snapshot, delta, health, depth, freshness | All pass |

### 5.2 Missing Tests (new)

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| OB-U-23 | handler.GetDepth | HTTP endpoint | 200 + depth |
| OB-U-24 | handler.GetHealth | HTTP endpoint | 200 + health |
| OB-U-25 | handler.GetTradable | HTTP endpoint | 200 + tradable |
| OB-U-26 | handler.Resync | HTTP endpoint | 200 |

---

## 6. UnifiedState Module (`internal/unifiedstate/`)

### 6.1 Unit Tests (existing)

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| US-U-01..18 | Engine | Merge, health, depth, snapshot | All pass |

### 6.2 Missing Tests (new)

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| US-U-19 | service.UpdateVenueTicker | New ticker | Merged |
| US-U-20 | service.UpdateVenueOrderBook | New depth | Merged |
| US-U-21 | service.UpdateVenueFunding | New funding | Stored |
| US-U-22 | handler.GetInstruments | List | 200 |
| US-U-23 | handler.GetInstrument | By ID | 200 |
| US-U-24 | handler.GetHealth | Health | 200 |

---

## 7. Opportunity Module (`internal/opportunity/`)

### 7.1 Unit Tests (existing)

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| OPP-U-01..21 | Calculator/Engine | Price arb, funding arb, basis arb | All pass |

### 7.2 Missing Tests (new)

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| OPP-U-22 | service.ScanNow | Trigger scan | Opportunities found |
| OPP-U-23 | service.GetConfig | Return config | Config returned |
| OPP-U-24 | handler.List | List all | 200 |
| OPP-U-25 | handler.Get | By ID | 200 |
| OPP-U-26 | handler.TriggerScan | POST | 200 |
| OPP-U-27 | handler.Delete | By ID | 204 |

---

## 8. Strategy Module (`internal/strategy/`)

### 8.1 Unit Tests

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| ST-U-01 | service.Create | Valid | Created |
| ST-U-02 | service.Create | Invalid config | COMMON-902 |
| ST-U-03 | service.GetByID | Found | Returned |
| ST-U-04 | service.GetByID | Not found | COMMON-903 |
| ST-U-05 | service.List | Multiple | All returned |
| ST-U-06 | service.Update | Valid | Updated |
| ST-U-07 | service.Delete | Valid | Deleted |
| ST-U-08 | service.Start | Valid instance | Running |
| ST-U-09 | service.Stop | Running instance | Stopped |
| ST-U-10 | engine.matchesStrategy | Instrument filter | Match/no match |
| ST-U-11 | engine.matchesStrategy | Type filter | Match/no match |
| ST-U-12 | engine.matchesStrategy | Venue filter | Match/no match |
| ST-U-13 | engine.matchesStrategy | Min edge | Above/below threshold |

### 8.2 Handler Tests

| Case | Endpoint | Scenario | Expected |
|------|----------|----------|----------|
| ST-H-01 | GET /strategies | List | 200 |
| ST-H-02 | POST /strategies | Valid | 201 |
| ST-H-03 | GET /strategies/:id | Found | 200 |
| ST-H-04 | PUT /strategies/:id | Valid | 200 |
| ST-H-05 | DELETE /strategies/:id | Valid | 204 |
| ST-H-06 | POST /strategies/:id/start | Valid | 200 |
| ST-H-07 | POST /strategies/:id/stop | Running | 200 |
| ST-H-08 | GET /strategies/:id/decisions | List | 200 |
| ST-H-09 | POST /strategies | No admin | 403 |

---

## 9. Risk Module (`internal/risk/`)

### 9.1 Unit Tests (existing)

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| RK-U-01..20 | Calculator/Engine | All risk checks, kill switch | All pass |

### 9.2 Missing Tests (new)

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| RK-U-21 | service.CreatePolicy | Valid | Created |
| RK-U-22 | service.ListPolicies | Multiple | Returned |
| RK-U-23 | service.UpdatePolicy | Valid | Updated |
| RK-U-24 | service.DeletePolicy | Valid | Deleted |
| RK-U-25 | service.EnableKillSwitch | Activate | Active |
| RK-U-26 | service.DisableKillSwitch | Deactivate | Inactive |
| RK-U-27 | service.PreTradeCheck | Pass | No blocks |
| RK-U-28 | service.PreTradeCheck | Block by kill switch | Blocked |
| RK-U-29 | handler.ListPolicies | Admin | 200 |
| RK-U-30 | handler.EnableKillSwitch | Admin | 200 |

---

## 10. Execution Module (`internal/execution/`)

### 10.1 Unit Tests (existing)

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| EX-U-01..12 | StateMachine | All transitions | All pass |

### 10.2 Missing Tests (new)

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| EX-U-13 | policy.Select | Single leg | PARALLEL |
| EX-U-14 | policy.Select | Multi leg | SEQUENTIAL |
| EX-U-15 | service.CreateExecution | Valid | Created |
| EX-U-16 | service.SubmitExecution | Valid | Submitted |
| EX-U-17 | service.CancelExecution | Open order | Canceled |
| EX-U-18 | handler.List | Admin | 200 |
| EX-U-19 | handler.Create | Admin | 201 |
| EX-U-20 | handler.Submit | Admin | 200 |
| EX-U-21 | handler.Cancel | Admin | 200 |

---

## 11. Reconciliation Module (`internal/reconciliation/`)

### 11.1 Unit Tests (existing)

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| RC-U-01..5 | Comparator | Balance, position, order, fill, margin | All pass |
| RC-U-06..10 | Engine | Run checks with mock adapter | All pass |

### 11.2 Missing Tests (new)

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| RC-U-11 | service.StartReconciliation | Valid | Run created |
| RC-U-12 | service.GetRun | Found | Run returned |
| RC-U-13 | service.ListRuns | Multiple | All returned |
| RC-U-14 | service.ListItems | By run_id | Items returned |
| RC-U-15 | handler.CreateRun | Admin | 201 |
| RC-U-16 | handler.ListRuns | Admin | 200 |
| RC-U-17 | handler.GetRun | Admin | 200 |

---

## 12. Storage Module (`internal/storage/`)

### 12.1 Unit Tests (existing)

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| S-U-01..10 | Models | All model structures | Valid |

### 12.2 Missing Tests (new)

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| S-U-11 | oppRepo.Create | Store opportunity | Stored |
| S-U-12 | oppRepo.GetByID | Found | Returned |
| S-U-13 | decisionRepo.Create | Store decision | Stored |
| S-U-14 | auditRepo.Create | Store event | Stored |
| S-U-15 | retention.Cleanup | Delete old data | Cleaned |
| S-U-16 | handler.ListOpportunities | Query | 200 |
| S-U-17 | handler.ListDecisions | Query | 200 |

---

## 13. Funding Arbitrage Module (`internal/fundingarbitrage/`)

### 13.1 Unit Tests (new — ZERO existing)

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| FA-U-01 | cache.Get | Hit | Value returned |
| FA-U-02 | cache.Get | Miss | nil |
| FA-U-03 | cache.Set | Store value | Cached |
| FA-U-04 | cache.Invalidate | Clear key | Removed |
| FA-U-05 | cache.GetStats | Any | Stats returned |
| FA-U-06 | model.APR | Calculation | Correct APR |
| FA-U-07 | model.APY | Calculation | Correct APY |
| FA-U-08 | HyperliquidAdapter.FetchAllFunding | Valid metaAndAssetCtxs fixture (object envelope `{universe:[...]}` + ctx array) | Perps parsed with funding/mark/index/OI |
| FA-U-09 | HyperliquidAdapter.FetchAllFunding | Delisted market in universe | Skipped |
| FA-U-10 | HyperliquidAdapter.FetchAllFunding | Universe/ctx length mismatch | Skipped extras, no crash |
| FA-U-11 | HyperliquidAdapter.FetchAllFunding | HTTP error / bad JSON | Error returned |
| FA-U-12 | HyperliquidAdapter.FetchAllFunding | Live-shape excerpt (marginTables/collateralToken siblings); missing `universe` key | Parses OK; missing universe → error |

### 13.2 Handler Tests (new)

| Case | Endpoint | Scenario | Expected |
|------|----------|----------|----------|
| FA-H-01 | GET /public/venues | Any | 200 + venues |
| FA-H-02 | GET /funding/arbitrage | Any | 200 + arbitrage data |

---

## 14. Collector Module (`internal/collector/`)

### 14.1 Unit Tests (new — ZERO existing)

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| C-U-01 | NormalizeSymbol | "BTCUSDT" | base=BTC, quote=USDT |
| C-U-02 | NormalizeSymbol | "BTC-USD" | base=BTC, quote=USD |
| C-U-03 | CalculateAnnualizedRate | 0.01 daily | ~365% APR |
| C-U-04 | NormalizeBaseAsset | "BTC" (hyperliquid coin, no suffix) | base=BTC |
| C-U-05 | NormalizeQuoteAsset | "BTC" (hyperliquid, no suffix) | quote=USD default |

---

## 15. Cross-Module E2E Tests

| Case | Flow | Steps | Expected |
|------|------|-------|----------|
| E2E-01 | Full lifecycle | venue → instrument → market data → opportunity → strategy | Opportunity detected |
| E2E-02 | Risk blocks execution | enable kill switch → try execute → blocked | Execution blocked |
| E2E-03 | Reconciliation | create positions → reconcile → detect mismatch | Mismatch found |
| E2E-04 | Data retention | store old data → cleanup → verify removed | Cleaned |
| E2E-05 | Multi-tenant isolation | tenant A data → tenant B query → empty | Isolated |

---

## 16. Security & RBAC

| Case | Scenario | Expected |
|------|----------|----------|
| SEC-01 | Non-admin access admin endpoint | 403 |
| SEC-02 | Unauthenticated access to protected endpoint | 401/403 |
| SEC-03 | JWT tamper | Reject |
| SEC-04 | Rate limit trigger | 429 |
| SEC-05 | SQL injection in query params | No effect |
| SEC-06 | XSS in venue/instrument name | Sanitized |

---

## 17. Wallet Dashboard Feature -- RETIRED at cutover

The legacy scanner (`internal/wallet/`, `internal/walletgroup/`, routes `/wallets` + `/groups`, tables `tracked_wallets`, `wallet_fills`, `wallet_metric_snapshots`, `user_wallet_groups`, `group_wallet_members`, `user_wallet_tags`, `user_wallet_watchlist`) was removed after FE migrated to the v1.1 API (migration 000025 drops the tables). See section 19 for the replacement suite. The section 17 cases are preserved in git history and no longer run.

---

## 18. Swagger Sync (`docs/swagger.json`, `internal/httpserver/swagger_sync_test.go`)

Swagger must mirror the live system: every `@Router` annotation has a path,
every path has an annotation, and exactly the JWT-protected endpoints carry
`@Security BearerAuth`. The secured list in `expectedSecured` mirrors
`routes.go` — adding/removing a JWT route requires updating it (the test
fails on drift in either direction).

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| DOCS-S-01 | TestDocs_AnnotationsMatchSwaggerPaths | Set-diff `@Router` ↔ `swagger.json` paths (all `internal/` + `cmd/`) | Both directions empty; counts equal (currently 97) |
| DOCS-S-02 | TestDocs_SecurityMatchesRoutes | Set-diff secured-in-swagger ↔ `expectedSecured` (48 entries: auth×6, venues×5, strategies×8, risk×9, executions×7, reconciliation×4, trader-groups×9) | Protected without `@Security` → fail; public marked secured → fail; `securityDefinitions.BearerAuth` present |

Swagger-only endpoint groups (documented, no code change): venues/groups
gained `@Security` + 401/403 rows; opportunity (6, public), strategies (8),
risk (9), executions (7), reconciliation (4) gained full annotations with
tags `opportunities/strategies/risk/executions/reconciliation`.

---

## 19. Trader Scanner v1.1 (`internal/trader/`, `internal/tradergroup/`)

Rewrite of the wallet scanner per `Hyperliquid_Trader_Scanner_BE_Spec_v1.1.docx`
(spec v1.0 + approved deltas D1–D9). Contract: `POST /v1/traders/search`,
`GET /v1/traders/{wallet}?venue=`, `/v1/trader-groups/...` (generic
routes + `venue` param; multi-venue ready, V1 ships `venue=hyperliquid` only).
Dual-run with §17 (`/wallets`, `/groups`) until the cutover release drops them.

Scope decisions: V1 = leaderboard discovery + incremental sync + metrics +
scanner/detail/groups (WS discovery, portfolio/equity/drawdown → V1.1).
Schema: new tables keyed by `(venue, address)` in parallel; old tables dropped
at cutover. ROI = leaderboard window passthrough where the window matches,
else the documented computed formula (never silent substitution). Display PnL
follows the same passthrough; `realized_pnl` column (migration 000024) always
stores the computed fills-based sum for reconciliation.

Contract spike (verified live 2026-10-01): `GET
https://stats-data.hyperliquid.xyz/Mainnet/leaderboard` → 200,
`{"leaderboardRows": [...]}` (46,991 rows, no auth, single dump, ~39MB).
Row: `ethAddress`, `accountValue` (string), `displayName` (nullable), `prize`,
`windowPerformances: [[window, {pnl, roi, vlm}], ...]` with windows
`day/week/month/allTime`; ROI is a fraction (×100 for pct). Pinned fixture:
`internal/hyperliquid/testdata/leaderboard_sample.json` (5 rows, BE-031).

Spec fixtures A–L (trade reconstruction + scale): A simple long win; B short
loss; C partial entries+exits; D long→short flip; E breakeven; F multi-coin
interleave; G duplicate events/fills; H same-timestamp different tid; I
fees+funding; J deposits/withdrawals; K leaderboard+WS merge source=both;
L 100k+ synthetic scanner dataset (perf, V1.1).

Test hermeticity: integration/e2e suites use dedicated venues
(`trader-test-venue`, `trader-e2e-venue`) so counts stay deterministic while
the live server's workers write `venue=hyperliquid` rows into the shared DB.

### 19.1 Unit

| Case | Function | Input | Expected |
|------|----------|-------|----------|
| DISC-U-01 | Leaderboard parse | Pinned 5-row sample | N rows, lowercase addresses, roi×100, month window mapped |
| DISC-U-02 | Missing window entry | Row without month performance | Row kept, month stats null, no crash |
| DISC-U-03 | Malformed address (BE-006) | `ethAddress: "0xZZZ"` | Row skipped + counted, no DB write |
| DISC-U-04 | Payload guard | 39MB+ / truncated JSON | Size-capped reader, no OOM, clean error |
| SYNC-U-01 | Cursor advance (BE-011) | Same fills window processed twice | Second run no-op; cursor monotonic |
| TRD-U-01 | Reconstruction (BE-012/013) | Fixture C: 3 partial entries, 2 partial exits | One completed trade; size/PnL aggregate |
| TRD-U-02 | Flip (BE-014) | Fixture D: long→flat→short | Two cycles, no mixed-direction trade |
| TRD-U-03 | Breakeven (BE-015) | Fixture E: net PnL = 0 | Breakeven +1; win/loss unchanged |
| TRD-U-04 | Interleave (BE-040) | Fixture F + midnight-crossing close | Per-coin cycles; UTC date attribution |
| TRD-U-05 | Duplicates (BE-011) | Fixture G/H: dup fills, same-ts tids | Each fill contributes exactly once |
| TRD-U-06 | Fees/funding (BE-009-spec) | Fixture I: fees + funding activity | Net = closedPnl − fees; funding tracked separately, never decides win/loss |
| MET-U-01 | Win rate (BE-016) | 2 wins, 1 loss, 1 breakeven | 66.67%; breakeven excluded |
| MET-U-02 | Profit factor (BE-017/018) | Gross 300/−100; then loss 0 | 3.0; null (never Infinity/NaN) |
| MET-U-03 | Long/short WR (BE-019) | Long 3/4, short 1/2 | 75% / 50% |
| MET-U-04 | Drawdown formula (BE-022) | Equity 100→120→90 | 25% from peak (V1.1 job; formula tested V1) |
| MET-U-05 | Daily idempotency (BE-020) | Recompute same day twice | Identical row after second run |
| MET-U-06 | ROI/PnL rule | LB window match vs no match | Passthrough (ROI×100, PnL) + realized_pnl always computed + version bump |
| CUR-U-01 | Cursor codec (BE-026) | Encode → decode roundtrip; tampered cursor | Roundtrip stable; tampered → INVALID_FILTER |
| VAL-U-01 | Filter validation (BE-027/039) | roi_min>roi_max; pnl=0; volume=−1 | 4xx INVALID_FILTER for range/negative; 0 valid where allowed |
| OBS-U-01 | Health counters | Fake discover/sync runs (success, error, 429) | done/failed/fetch/rate-limit/latency tracked; streak resets on success |

### 19.2 Handler

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| SRCH-H-01 | POST /traders/search (BE-024) | period 30D + pnl_min + roi_min | 200; only AND-matching rows |
| SRCH-H-02 | Sorting (BE-025) | sort_by=pnl desc then asc | Server order flips; stable tiebreak |
| SRCH-H-03 | Pagination (BE-026) | 3 pages over fixture L-small | No duplicates/skips within stable query |
| SRCH-H-04 | Invalid filter (BE-027) | roi_min>roi_max | 4xx INVALID_FILTER, no query executed |
| SRCH-H-05 | Venue (D7) | Missing venue → default; unknown venue | Default hyperliquid; unknown → 4xx |
| SRCH-H-06 | Freshness (BE-037) | Wallet older than stale threshold | 200 with data_status=stale per row |
| TRD-H-01 | GET /traders/{wallet} | Known + unknown address | 200 header+metrics+as_of; unknown → 404 |
| TRD-H-02 | No inline sync (BE-038) | Detail for inactive wallet, HL mocked | Zero upstream calls; sync priority queued |
| GRP-H-01 | trader-groups CRUD | Create/rename/delete | 201/200/204; delete keeps registry rows (BE-030) |
| GRP-H-02 | Members (BE-029) | POST same wallet twice | Second idempotent, no duplicate row |
| GRP-H-03 | Isolation (BE-028) | User A touches B's group/member paths | 404/403, no leak |
| AUTH-H-01 | Auth (BE-034) | Scanner without token; groups without token | Scanner 200; groups 401/403 |

### 19.3 Integration (`//go:build integration`)

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| DISC-I-01 | Leaderboard sync ×2 (BE-001/002) | Same payload twice | One row per wallet; display_name updated; first_seen_at unchanged |
| DISC-I-02 | Source merge (BE-005) | Leaderboard row + WS-sourced row (simulated insert) | discovery_source=both |
| SYNC-I-01 | Full pipeline | Seed registry → sync fills → daily → period → search | Search returns the row with computed metrics |
| SYNC-I-02 | Crash recovery (BE-033) | Commit data, die before cursor update | Reprocess, no double-count |
| SYNC-I-03 | Backoff (BE-010) | Upstream 429s | Retries respect backoff; queue drains, no hot-loop |
| SYNC-I-04 | Timeout (BE-032) | Info API timeout | Recoverable sync state, retry scheduled |
| SYNC-I-05 | Schema drift (BE-031) | Leaderboard missing expected field | Job fails safe + alert; old data intact |
| OBS-I-01 | Stale count | Fresh + old + error period rows | Counts old-vintage + error rows, excludes fresh |

### 19.4 E2E (`//go:build e2e`)

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| E2E-T-01 | Discover→groups flow | Fake leaderboard (20 wallets) → discover → sync (mock fills) → search → detail → group add/remove | Counts consistent end-to-end; member aliases persist |
| E2E-T-02 | Isolation | Two users, trader-groups | Cross-user access rejected (BE-028) |

### 19.8 Group members v2 (BE-1 metrics, BE-2 PATCH)

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| GRP-M-01 | UpdateMemberInput.Validate | Absent/present/empty/caps/bad venue/bad address | Tri-state correct; caps 100/500 enforced; 400s |
| GRP-M-02 | PATCH handler | Shape {updated}, anonymous 403, over-cap 400, foreign 403 | Mappings correct; store untouched on validation fail |
| GRP-M-03 | UpdateMembers repo | Set + clear-to-NULL + idempotent rerun + absent no-op + unknown venue/wallet + isolation | updated counts exact; 400/404/403 per rule |
| GRP-M-04 | ListMembers metrics | Member with/without 30D row; bad/empty period | Metrics present/null respectively; 90D → INVALID_FILTER; empty → 30D |

### 19.9 Numbered pagination (CONTRACT.md 2026-10-06, BE worker)

`POST /v1/traders/search` gains an additive numbered-pagination path:
`page` (`*int`, `>= 1`; absent = legacy keyset path) switches to
`LIMIT/OFFSET` (`offset = (page-1)*limit`) plus a `COUNT(*)` with identical
filters for `total` / `total_pages = ceil(total / limit)`. When `page` is
present the `cursor` in the same body is ignored (precedence: page wins).
`limit` stays `1..100`. `page > total_pages` (and `total > 0`) returns empty
data with `has_more=false`. Cursor path is behavior-identical (same rows,
same `cursor`/`has_more`) and additionally returns `total`/`total_pages`.
`page` is intentionally NOT part of the cursor `Fingerprint`: the offset path
is stateless (no sealed cursor to validate), so there is nothing to
invalidate; the cursor codec/fingerprint for the keyset path is untouched.

| Case | Function | Input | Expected |
|------|----------|-------|----------|
| PG-U-01 | SearchRequest.Normalize/EffectivePage | `{}` (page absent) | `Page` stays nil (cursor path); `EffectivePage()` = 1 |
| PG-U-02 | SearchRequest.Validate | `page: 0` | INVALID_FILTER 400 |
| PG-U-03 | SearchRequest.Validate | `page: -1` | INVALID_FILTER 400 |
| PG-U-04 | SearchRequest.Validate | `page: 1`, `limit: 20` | valid |
| PG-U-05 | TotalPages | total/limit = 0/20, 41/20, 40/20, 5/10 | 0, 3, 2, 1 |
| PG-U-06 | buildSearchOffsetQuery | filters + sort pnl desc + limit 2 + offset 2 | Same WHERE fragments as keyset query; `ORDER BY p.pnl DESC NULLS LAST, p.wallet_address ASC`; `LIMIT $n OFFSET $m` |
| PG-U-07 | buildSearchCountQuery | same filters | `SELECT COUNT(*)` with identical WHERE (no ORDER/LIMIT/cursor predicates) |
| PG-U-08 | Fingerprint | same filters, page 1 vs page 2 | Equal (page excluded by design; offset path stateless) |

| Case | Endpoint | Scenario | Expected |
|------|----------|----------|----------|
| PG-H-01 | POST /traders/search | `{"page":2,"limit":2}` (mock rows + total) | 200; `meta.page=2`, `meta.total`, `meta.total_pages`; data = that page only |
| PG-H-02 | POST /traders/search | `{"page":0}` via service INVALID_FILTER | 400 INVALID_FILTER |
| PG-H-03 | POST /traders/search | `{"page":"abc"}` (non-int JSON) | 400 INVALID_FILTER (bind-failure shape) |
| PG-H-04 | POST /traders/search | `{"page":1,"cursor":"forged.cursor"}` (mock ok) | 200 (cursor ignored, offset wins) |

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| PG-I-01 | Service.Search offset walk | 5-row fixture, limit 2, pages 1→2→3 | Exact coverage, no dup/missing; total=5, totalPages=3; has_more true/true/false |
| PG-I-02 | Service.Search beyond total | page 4, total 5, limit 2 | Empty data, has_more=false, total_pages=3 |
| PG-I-03 | Service.Search empty set | filter matching 0 rows, page 1 | Empty data, total=0, totalPages=0, has_more=false |
| PG-I-04 | Service.Search partial tail | page 2, limit 10, total 5 | 5 rows on page 1; page 2 empty (limit > remaining) |
| PG-I-05 | Service.Search page+cursor | page 1 + forged cursor | 200 offset results (no INVALID_FILTER) |
| PG-I-06 | Service.Search invalid pages | page 0 / -1 | INVALID_FILTER, no query executed |
| PG-I-07 | Service.Search stable sort | static fixture, sort pnl desc, limit 2 | Pages 1-2 disjoint and union = top-4; wallet tiebreak stable |
| PG-I-08 | Service.Search repeatability | same page twice on static data | Identical rows (stateless determinism for FE retry) |
| PG-I-09 | EXPLAIN COUNT | realistic filters (venue+period+pnl_min) | Index (no seq scan on period metrics); plan + timings in BE report |

| Case | Flow | Steps | Expected |
|------|------|-------|----------|
| PG-E-01 | Numbered walk over HTTP | seed 3 rows → page 1 (limit 2) → page 2 → page 3 | 2 rows + total_pages=2 → 1 row → empty + has_more=false; `meta.page` echoes |
| PG-E-02 | Stateless deep link | page 2 as first request (no prior cursor) | Correct rows without any cursor state |

Out of BE scope (FE owns per CONTRACT §3): rapid page-click latest-wins,
`?page=` URL state, `page > totalPages` auto-fall to last page, 500-on-page-2
retry UX. BE contribution: every page request is independent/stateless, so a
retry of the same page is deterministic (PG-I-08) and total-shrink clamps via
PG-I-02.

### 19.7 Retention (DB size control)

Retention tests run against the shared test DB alongside live workers:
assert only rows the test seeded (address-scoped), never global counts —
live backfills legitimately write historical days. Each suite uses its own
test venue (`trader-test-venue`, `tradergroup-test-venue`, `trader-e2e-venue`)
since packages run in parallel. Register `t.Cleanup(pool.Close)` BEFORE any
data cleanup: `defer pool.Close()` runs first and deletes silently fail on the
closed pool, leaking rows.

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| RET-I-01 | Buffer purge | Staged fills older than retention + recent | Old gone after sync, recent kept |
| RET-I-02 | Daily/equity retention | Rows older than window + recent | Old deleted, recent kept (400d default) |
| RET-I-03 | Dead-wallet prune | Dead pruned; traded/grouped/never-synced kept; re-entry | Seeded dead gone; others stay; address re-enters |
| RET-I-04 | Full cleanup partial | Missing orderbook_* tables in this DB | Continues past them; trader counts present; error joined |
| RET-U-05 | DefaultRetentionConfig windows (D2) | `DefaultRetentionConfig()` | FillBuffer=14d, Trades=30d, WalletEvent=30d |
| RET-U-06 | Fill-buffer cleanup SQL | `cleanupTraderFillBufferSQL` | Deletes from `trader_fill_buffer` on `filled_at < NOW() - $1::interval` |
| RET-I-06 | Global fill-buffer purge | Staged fills 30d old + 1h old, window 14d | Old row deleted; recent row kept (scoped counts) |
| CFG-U-01 | Retention env defaults | New retention env vars unset | fill=14d, trades=30d, wallet=30d, purge=14d |
| CFG-U-02 | Retention env overrides | New retention env vars set | Parsed durations override defaults |
| RET-U-07 | PurgeRetention default | `DefaultSyncOptions()` | 14d (was 60d) |
| PART-I-01 | Migration 000054 up | goto 53, seed 3 months, migrate up | `trader_fill_buffer`/`trader_wallet_event`/`trader_trades` relkind=`p`; children from oldest month through current+2; rows preserved |
| PART-I-02 | Migration 000054 down | migrate down 1 after up | Tables relkind=`r`, zero partitions, all rows preserved; original PK/UNIQUE/index names restored |
| PART-I-03 | Migration 000054 re-up | migrate up again | Tables partitioned again; rows preserved |
| PART-I-04 | EnsureTraderPartitions | `now` three months ahead in a dedicated DB | Current + next partitions created for all three tables |
| PART-I-05 | DropTraderPartitionsOlderThan | Old months + recent row; cutoff = first of current month | Whole old partitions detached/dropped; pre-cutoff rows gone; in-window row kept; unsupported table rejected |
| PART-I-06 | Partition query parity | Same rows in plain vs partitioned temp table | Identical ordered query results (wallet/time window) |
| PART-I-07 | Partitioned write paths | `UpsertBufferFills`, `UpsertWalletEvent`, `ReplaceTradesForDay` on 000054 schema | Fill/event upserts idempotent on widened keys; day-replace idempotent; reads return expected rows |
| PART-I-08 | Historical write recreates partition | Write a date whose month was pruned by retention | Write path recreates that monthly partition and the row lands successfully |

### 19.5 Deferred (still)

90D period (not in spec enum).

### 19.6 V1.1 WS trade discovery

Spike-verified contract: `wss://api.hyperliquid.xyz/ws`, subscribe
`{"method":"subscribe","subscription":{"type":"trades","coin":"BTC"}}`;
frames `{"channel":"trades","data":[{..., "time":ms, "users":[buyer, seller]}]}`.
Coin universe from `POST /info {"type":"meta"}` (234 perps observed).

| Case | Function | Input | Expected |
|------|----------|-------|----------|
| WS-U-01 | Trade frame parse | trades frame + subscriptionResponse + malformed JSON + unknown channel | Buyer/seller extracted; rest ignored/skipped, no crash |
| WS-U-02 | Address validation | users[] with malformed entry | Malformed skipped, valid kept |
| WS-U-03 | Subscription cap (BE-009) | 300 coins, cap 250 | Refused over cap, counted, alert field set |
| WS-U-04 | Resubscribe set | Reconnect with 3 coins | All 3 resubscribed, no duplicates |
| WS-U-05 | Batch dedupe | Same address ×50 events, mixed times | One upsert with max trade time |
| WS-U-06 | Harvest validation | Empty/malformed batch entries | Skipped safely, reported in counts |
| EQ-U-01 | Portfolio parse | Pinned upstream shape + bad entries | Per-window points; broken entries skipped loudly |
| EQ-U-02 | Equity aggregation (BE-021) | Intraday points across 2 days | start/end/peak/return per UTC day |
| EQ-U-03 | Drawdown formula (BE-022) | 100→120→90; monotonic; empty | 25%; 0; nil |

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| WS-I-01 | Local WS server → harvest (BE-003) | Server emits trades with unseen buyer/seller | Both registry rows, source=ws_trade, last_trade_at set |
| WS-I-02 | Duplicate delivery (BE-004) | Same frame twice | One row per wallet; idempotent |
| WS-I-03 | Source merge (BE-005) | Leaderboard-seeded wallet seen on WS | source=both, first_seen_at unchanged |
| WS-I-04 | Reconnect (BE-007) | Kill server mid-stream, restart | Manager reconnects + resubscribes, harvesting resumes |
| WS-I-05 | Dynamic coin (BE-008) | Meta gains a coin, refresh | New coin subscribed without restart |
| WS-I-06 | Burst (BE-036) | 20k events in seconds | Bounded queue, drops counted, all unique wallets land |
| EQ-I-01 | Equity sync (BE-021) | Fake portfolio over 3 days | Equity rows stored exactly; last_portfolio_sync_at set |
| EQ-I-02 | Drawdown wiring (BE-022) | Same run, 30D recalc | max_drawdown_pct = 25% from the curve |
| EQ-I-03 | Wide numerics (live 22003) | Dust-to-millions return + huge PF | Upsert + roundtrip, no overflow |

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| E2E-T-03 | WS → detail | Fake WS emits trade for unknown wallet | GET /traders/{wallet} 200, source=ws_trade, metrics null |
| E2E-T-04 | Member patch+metrics | Add w/ alias → GET (metrics present/null) → PATCH set+clear → rerun no-op → period=7D null | {updated} exact; alias set; note NULL; 7D null |

### 19.10 Trader detail: positions + activity (DETAIL-PLAN.md A1–A9)

Scope (M2): positions sync covers watched wallets (`ActivityHub.WatchSet()`,
i.e. wallets with a live WS subscriber = currently-viewed detail pages) plus
recently-traded wallets on their normal sync pass; all other wallets use a
long interval + jitter (see POS-S-01). Worst-case HL `clearinghouseState`
rate = watched + due-hot wallets per 30s tick (bounded by the sync worker
pool, sharing the venue pacer with fills/portfolio — no per-wallet timer).
Worst-case formula: `|WatchSet| x 1 clearinghouseState per 30s + cold-pass due`
(e.g. 50 watched wallets → 50 calls/30s ≈ 1.7 rps, plus at most the cold wallets due that tick).

Status (M5): `last_positions_sync_at IS NULL` (never synced) reports
`data_status=syncing`, never `stale`.

Upstream auth (M8, verified 2026-10-07, report only): `POST https://api.hyperliquid.xyz/info {"type":"webData2","user":"0x0000...0000"}` returns 200 with `clearinghouseState` unauthenticated —
conclusion: `webData2` is PUBLIC; polling architecture unchanged.

Schema doc: `DATABASE_DESIGN.md` §10.3a updated on disk at `arbitrage-platform-docs/DATABASE_DESIGN.md` lines 722-790 (that dir is gitignored per `.gitignore:20`, so it cannot be committed).

| Case | Function | Input | Expected |
|------|----------|-------|----------|
| POS-U-01 | HLPositionAdapter mapping | `szi` +/−, decimal strings, zero/unparseable `szi` | + → LONG, − → SHORT, size=\|szi\|; bad rows skipped; mark=‖value‖/size; summary parsed |
| POS-U-02 | parseOpt/DecimalString | `"12.5"`, `20` (number), `""`, `null` | floats / nil, no crash |
| ACT-U-01 | WSActivityService.Submit | fills with buyer/seller watched/unwatched, self-trade | watched buyer → BUY, watched seller → SELL, self-trade once as BUY; unwatched skipped |
| ACT-U-02 | ActivityHub publish | full subscriber buffer (bufSize 1) | non-blocking drop, no goroutine block |
| ACT-U-03 | CompletedTradeRow.NetPnl | pnl=1500, fees=30 | 1470 |
| POS-S-01 | Position scope (M2) | watched vs unwatched wallets, cold interval + jitter | watched → every 30s; unwatched → every 24h + deterministic hash jitter; first sync always; nil fetcher never |

| Case | Endpoint | Scenario | Expected |
|------|----------|----------|----------|
| POS-H-01 | GET /traders/{wallet}/positions | synced wallet (mock service) | 200; summary + per-coin rows; `data_status=ready`; `positions` never null |
| POS-H-02 | GET /traders/{wallet}/positions | unknown wallet | 404 (Detail error path) |
| POS-H-03 | GET /traders/{wallet}/positions | invalid address | 400 INVALID_FILTER/COMMON-902 |
| POS-H-04 | GET /traders/{wallet}/positions | never synced (`last_positions_sync_at` NULL) | 200 with `data_status=syncing` (M5), summary null, positions `[]` |
| ACT-H-01 | GET /traders/{wallet}/activity | default (no limit/cursor) | 200; limit=20; rows newest-first with `net_pnl=pnl-fees`; `has_more` + `next_cursor` |
| ACT-H-02 | GET /traders/{wallet}/activity | `limit=0` / `limit=101` | 400 INVALID_FILTER |
| ACT-H-03 | GET /traders/{wallet}/activity | tampered cursor | 400 INVALID_FILTER |
| ACT-H-04 | GET /traders/{wallet}/activity | unknown wallet | 404 |
| WS-H-01 | GET /traders/ws (M3) | httptest + real WS dial: connect → `subscribed` → Publish → receive | client gets `{type:subscribed}` then `{type:activity}` with fill fields |
| WS-H-02 | GET /traders/ws | `{"type":"ping"}` | `{type:pong}` reply |
| WS-H-03 | GET /traders/ws | close conn | unsubscribed (WatchSet shrinks); invalid wallet → 400, no upgrade |

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| POS-I-01 | ReplacePositions idempotent | same snapshot twice | identical rows (summary + positions) after second run |
| POS-I-02 | Coin removal | snap A {BTC,ETH} → snap B {BTC} | ETH row deleted, BTC updated |
| POS-I-03 | FK cascade | DELETE trader_registry row | positions + summary + trades rows gone |
| POS-I-04 | ReplaceTradesForDay deterministic | same day recomputed twice; then empty list | identical rows; empty recompute deletes stale day rows |
| ACT-I-01 | ListTrades keyset | 3 closed trades, limit 2 → page 2 via cursor | page 1 = newest 2 + has_more; page 2 = last 1, no dup/skip; order (closed_at DESC, market ASC, opened_at ASC) |
| ACT-I-02 | PruneTrades | rows older/newer than 15d cutoff | only old rows deleted; count exact |
| SYNC-I-07 | syncPositions failure | fetcher errors | wallet pass still succeeds; last snapshot kept; `last_positions_sync_at` untouched |
| SYNC-I-08 | SyncWallet persists trades | fake fills closing a cycle | `trader_trades` rows written; `last_positions_sync_at` set on success |

| Case | Flow | Steps | Expected |
|------|------|-------|----------|
| E2E-T-05 | Positions flow (M7) | seed registry + sync-state + positions/summary → GET positions | 200 summary + rows + `data_status`; unknown wallet 404 |
| E2E-T-06 | Activity flow (M7) | seed 3 closed trades → GET activity limit=2 → follow `next_cursor` | page 1 (2 rows, has_more=true) → page 2 (1 row); `net_pnl` correct; bad cursor 400 |

### 19.11 Wallet tabs (WALLET-TABS-CONTRACT.md v1 frozen 2026-10-08)

Scope: WS1 TRADES (migration 000030 + `ReconstructTrades` entry/exit/size +
activity sort/filter/counts + keyset cursor by sort), WS2 BALANCES
(`FetchSpotState` + `withdrawable`/`crossMarginSummary`), WS3 ORDERS,
WS4 FILLS (`FetchUserFills` + tid paging), WS5 TRANSFERS
(`FetchLedgerUpdates` + type enum), WS6 PERFORMANCE (Detail metrics +
equity). Shared: 15s TTL cache keyed by (type,wallet,params), graceful
degradation on HL error. Endpoints: `GET /traders/{wallet}/{balances,
fills,orders,transfers,performance}` (new) + `GET .../activity` extended
(sort/filter/counts/entry-exit) + `GET .../positions` sortable.

#### Unit

| Case | Function | Input | Expected |
|------|----------|-------|----------|
| WT-U-01 | Reconstruct entry/exit | Fixture C partials: 3 opens @100/102/104, 2 closes @110/112 | `entry_price`=wavg opens, `exit_price`=wavg closes, `size`=Σ open qty |
| WT-U-02 | Flip split | Fixture D long→short flip @px | Closing leg `|before|` exits old cycle, `|after|` opens new cycle at same px |
| WT-U-03 | Truncated NULL | Cycle with no opening leg in window (fills aged out) | `entry_price`=NULL; `exit_price` computed; pre-000030 rows keep NULL |
| WT-U-04 | Breakeven entry/exit | Fixture E net 0 with entry 100 exit 100 | Breakeven counted; entry/exit present, `net_pnl`=0 |
| WT-U-05 | sortActivityRows volume | 3 rows vol 1k/5k/30k, dir asc+desc | asc 1k→30k, desc 30k→1k; tiebreak (closed_at, market, opened_at) stable |
| WT-U-06 | sort nulls last | entry_price {10, NULL, 5}, dir asc and desc | NULL last in both dirs; non-null ordered |
| WT-U-07 | filterActivityRows | 2 LONG win, 1 SHORT loss, 1 breakeven | `result=win`→2, `side=long`→2, `win+long`→2; breakeven in neither win nor loss |
| WT-U-08 | activityCounts stable | Same 4 rows | `{win:2, loss:1, long:2, short:1, total:4}` independent of pagination/filters |
| WT-U-09 | Activity cursor V2 | Encode→decode roundtrip; tampered sig; wrong fingerprint | Roundtrip stable over (sortKey, closed_at, market, opened_at); tampered/wrong-fp → INVALID_FILTER |
| WT-U-10 | Balances parse | `clearinghouseState` + `spotClearinghouseState` fixture (withdrawable, crossMarginSummary, balances) | Perp fields mapped; `asset_positions_value`=Σ|value|; spot rows upper-cased coin; bad rows skipped |
| WT-U-11 | Balances partial | Perp OK + spot error (and vice versa) | Failing side null; `data_status=error`; both fail → stale cache or empty + error |
| WT-U-12 | mapUserFills | Mixed sides/sz/px/time + bad rows (sz≤0, px<0, time≤0, side unknown) | Bad skipped; valid newest-first (time DESC, tid DESC) |
| WT-U-13 | mapOpenOrders/mapHistorical | Open + historical fixtures (triggerPx, tpsl, bad side/coin/sz/time) | Bad skipped; open lacks `order_status`; historical has `order_status`+`status_timestamp` |
| WT-U-14 | mapLedgerUpdates | Deltas: deposit/withdraw/send/subAccountTransfer/unknown-type + bad time/hash | Unknown→`other`; `is_deposit` true/false/nil per rule; newest-first (time DESC, hash ASC) |
| WT-U-15 | Performance period | `1D/7D/30D/ALL` vs `90D`/empty | Valid pass; empty→30D; `90D` → INVALID_FILTER; lookback 1/7/30/365d |
| WT-U-16 | OnDemandCache TTL | Set → get fresh → expire → stale retained | Fresh hit returns value; expired returns stale+`fresh=false` for degradation |

#### Handler

| Case | Endpoint | Scenario | Expected |
|------|----------|----------|----------|
| WT-H-01 | GET /balances | Known wallet, mock service OK | 200; `perp`+`spot` present or null-safe; `data_status` string |
| WT-H-02 | GET /balances | Unknown wallet | 404 COMMON-903 (Detail error path) |
| WT-H-03 | GET /balances | Invalid address | 400 INVALID_FILTER/COMMON-902 |
| WT-H-04 | GET /fills | Default (no limit/cursor) | 200; limit=100; rows newest-first; `has_more`+`next_cursor` |
| WT-H-05 | GET /fills | `limit=0/201/abc`, tampered cursor | 400 INVALID_FILTER |
| WT-H-06 | GET /orders | `status=open` vs `historical` | 200; open rows lack status fields, historical has them; `limit` 1..2000 else 400 |
| WT-H-07 | GET /orders | `status=bad` | 400 INVALID_FILTER |
| WT-H-08 | GET /transfers | Default days=30 limit=200 | 200; rows newest-first; `has_more`+`next_cursor` |
| WT-H-09 | GET /transfers | `days=0/181`, `limit=0/501`, tampered cursor | 400 INVALID_FILTER |
| WT-H-10 | GET /performance | `period=30D` (and 1D/7D/ALL) | 200; `period` echoes; `metrics`+`equity[]` |
| WT-H-11 | GET /performance | `period=90D` / unknown wallet / invalid address | 400 / 404 / 400 respectively |
| WT-H-12 | GET /activity sort/filter | `sort=volume&dir=asc`, `result=win&side=long` | 200; server order monotonic; only LONG winners; `counts` unchanged |

#### Integration (`//go:build integration`)

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| WT-I-01 | Migration 000030 up | Apply on clean DB | `entry_price/exit_price/size` NULLABLE numeric(30,12) on `trader_trades` |
| WT-I-02 | Migration 000030 down | Rollback | Three columns dropped; 000029 shape intact |
| WT-I-03 | ReplaceTradesForDay entry/exit | Seed fills closing a cycle with partials | `trader_trades` row carries entry/exit/size; recompute deterministic |
| WT-I-04 | ListTrades sort/filter/counts | 4-row fixture (LONG win ×2, SHORT loss ×1, breakeven ×1) | `sort=volume asc` ordered; `result=win&side=long` filters rows but `counts` stable |
| WT-I-05 | Performance wiring | Seed 30D metrics + 3 equity_daily rows | `Performance` returns metrics non-null + 3-point equity curve; unknown period → INVALID_FILTER |
| WT-I-06 | On-demand nil-client | Service without `WithOnDemand` | Balances `data_status=error`; fills/orders/transfers empty rows (never null, never 500) |

#### E2E (`//go:build e2e`)

| Case | Flow | Steps | Expected |
|------|------|-------|----------|
| E2E-T-07 | Wallet-tabs on-demand flow | `traderRandAddr` registry → GET balances/fills/orders(open+historical)/transfers/performance → unknown wallet → invalid params | 200 degraded/empty (nil on-demand) + `data_status`/`rows` shapes; unknown → 404; `limit=0`/`days=0`/`status=bad`/`period=90D` → 400 |
| E2E-T-08 | Activity sort/filter/counts | Seed 4 trades (LONG win ×2, SHORT loss ×1, breakeven ×1) → `sort=volume&dir=asc` → `result=win&side=long` → cursor walk by sort | Volume monotonic; filter only LONG winners; `counts={win:2,loss:1,long:2,short:1,total:4}` stable across filters/pages; no dup/skip |

Env deviations (M6): no cgo/gcc → gates run WITHOUT `-race` (`go test
-short -count=1`); no `golangci-lint` → `go vet` + `gofmt -l` substitute;
`swag init` broken on unrelated files → swagger equivalents hand-edited
(`docs/swagger.json`, `docs/swagger.yaml`, `docs/docs.go` via
`C:\Python314\python.exe` JSON-safe: 5 new paths + activity/positions
descriptions + 5 stub definitions mirrored from `swagger.json`).

### 19.12 SYNC-FIX v1.1 (contract `SYNC-FIX-CONTRACT.md` frozen 2026-10-08)

Additive over v1 (backfill 365d unchanged, no migration). B1 `POST
/v1/traders/{wallet}/sync` (202 `queued`/`in_flight`/`recent`, 404 unknown
wallet/venue, 400 bad address; singleflight + 10-min debounce const
`SyncPriorityDebounceWindow`; dedicated drain sharing venue pacer + worker
limit, 6h SyncAll unchanged). B2 `ActivityPage.data_status`
(`ready`/`syncing`/`stale`/`error`: never-completed → `syncing` never `stale`;
error beats stale; fills >24h → `stale`; else `ready`). B3
`SyncPositionsWatched` nil-state ⇒ `EnsureSyncState` + sync (never skip).
`counts` still 15d retention window (unchanged).

#### Unit

| Case | Function | Input | Expected |
|------|----------|-------|----------|
| SYNC11-U-01 | `SyncPriorityDebounceWindow` | Const check | `10m` (`TestSyncPriorityDebounceWindow_Value`) |
| SYNC11-U-02 | `priorityCheckAndMark` queued→in_flight | First trigger then concurrent second | First `queued`+enq, second `in_flight` no enq (`TestPriorityCheckAndMark_QueuedThenInFlight`) |
| SYNC11-U-03 | `priorityCheckAndMark` recent | Complete then retrigger +1m / +11m | +1m `recent` no enq; +11m `queued` (`TestPriorityCheckAndMark_RecentWithinDebounce`) |
| SYNC11-U-04 | `priorityCheckAndMark` concurrent | 2 goroutines same wallet | Exactly 1×`queued` + 1×`in_flight` (`TestPriorityCheckAndMark_ConcurrentDoubleTrigger_OnePass`) |
| SYNC11-U-05 | `deriveActivityStatus` matrix | nil state / incomplete / error / old fills>24h / fresh / nil fills | `syncing` (nil, incomplete, incomplete+old, nil-fills) / `error` (error beats all) / `stale` (>24h) / `ready` (fresh) (`TestDeriveActivityStatus_Matrix`) |
| SYNC11-U-06 | `evictPriorityDone` bounds memory | 2051 entries (2050 old + 1 fresh) vs 1 entry | past-cap drops old, keeps fresh; under cap no-op (`TestEvictPriorityDone_BoundsMemory`) |

#### Handler

| Case | Endpoint | Scenario | Expected |
|------|----------|----------|----------|
| SYNC11-H-01 | POST /traders/{wallet}/sync | Known wallet, fresh (mock service) | 202 `queued` (`TestHandler_Sync_Queued`) |
| SYNC11-H-02 | POST /traders/{wallet}/sync | Second fast trigger (inflight) | 202 `in_flight` (`TestHandler_Sync_InFlight`) |
| SYNC11-H-03 | POST /traders/{wallet}/sync | Fresh sync completed (debounce) | 202 `recent` (`TestHandler_Sync_Recent`) |
| SYNC11-H-04 | POST /traders/{wallet}/sync | Unknown wallet | 404 (`TestHandler_Sync_UnknownWallet`) |
| SYNC11-H-05 | POST /traders/{wallet}/sync | Bad address | 400 INVALID_FILTER (`TestHandler_Sync_BadAddress`) |
| SYNC11-H-06 | GET /traders/{wallet}/activity | Unsynced vs synced (mock service) | Unsynced 200 `data_status=syncing` rows `[]`; synced `ready` (`TestHandler_Activity_DataStatus`) |
| SYNC11-H-07 | POST /traders/{wallet}/sync | Full backlog (mock 429) | 429 COMMON-905 (`TestHandler_Sync_Busy`) |

#### Integration (`//go:build integration`)

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| SYNC11-I-01 | `RequestSync` validation | Unknown wallet / bad address / unknown venue | 404 / 400 / 404, no enqueue (`TestRequestSync_Validation`) |
| SYNC11-I-02 | `RequestSync` queued→recent | Queue then drain then retrigger | First `queued`, after pass `recent` durable via `LastFillsSyncAt` (`TestRequestSync_QueuedThenRecent`) |
| SYNC11-I-03 | `RequestSync` concurrent | 2 goroutines same wallet (DB) | One `queued` + one `in_flight`, queue len 1 (`TestRequestSync_ConcurrentDoubleTrigger`) |
| SYNC11-I-04 | Priority drain | Seed unsynced registry → `RequestSync` → `StartPriority` | `backfill_completed_at` set, one pass, no manual refresh (`TestPriorityDrain_UnsyncedToReady`) |
| SYNC11-I-05 | Activity `data_status` | Never-synced / error / stale>24h / fresh states | `syncing` / `error` / `stale` / `ready` from DB (`TestActivity_DataStatus_FromSyncState`) |
| SYNC11-I-06 | `SyncPositionsWatched` nil-state | Watched wallet with no sync row | `EnsureSyncState` + snapshot written on tick, never skipped (`TestSyncPositionsWatched_NilState`) |
| SYNC11-I-07 | `RequestSync` full backlog | Fill prioCh to 1024 then trigger | 429 COMMON-905, mark released; freed slot re-queues (`TestRequestSync_QueueFullBusy`) |
| SYNC11-I-08 | `RequestSync` failed pass | Erroring fetcher, drain, retrigger | Re-queues (`queued`), never `recent` (`TestRequestSync_FailedPassNoDebounce`) |

#### E2E (`//go:build e2e`)

| Case | Flow | Steps | Expected |
|------|------|-------|----------|
| SYNC11-E-01 | Unsynced→ready via priority lane | Seed registry → GET activity (`syncing`, rows `[]`) → POST /sync twice fast (`queued`+`in_flight`) → unknown 404 + bad 400 → drain → GET activity (`ready` + rows) → POST again `recent` | No manual refresh; one pass runs; debounce holds (`TestE2E_Trader_SyncFlow` in `e2e_trader_sync_test.go`) |

### 19.13 LIVE-CONTRACT v1.2 — Wallet Detail Live (contract `LIVE-CONTRACT.md` frozen v1.2)

Scope: every number on Wallet Detail is LIVE for the one viewed wallet. No sync
state, no polling-for-sync, no `syncing` states in detail. Positions stay REST
(`clearinghouseState`, TTL 12s); fills/orders/fundings/ledger go WS
(`userFills`, `orderUpdates`, `userFundings`, `userNonFundingLedgerUpdates`;
`webData2` rejected → positions REST-only). Activity = live `userFillsByTime`
trailing 30d → `ReconstructTrades` → funding attribution (`userFunding`,
informational only, `net_pnl = pnl − fees` unchanged). Performance = same fills
universe (1D/7D/30D) + portfolio/LB for ALL. One refcounted `WalletWatcher`
per watched address over `GET /traders/ws?wallet=`. Interactive HL client
(`hlLive`) has its OWN pacer (floor ~200ms), own 429 backoff, concurrency ~4,
per-request ctx timeouts; sync's 2s pacer untouched. TTL 12s cache +
single-flight per (endpoint,wallet,params). Teardown WS-E: POST /sync +
priority lane + `deriveActivityStatus` + syncing machinery + durable trades
writes in sync path + migration 000030 withdrawn (local-dev only, never
released); scanner keeps daily/period/equity (6h cadence) untouched. No new
migration.

Supersedes for detail: §19.12 SYNC-FIX v1.1 detail cases (SYNC11-H-06,
SYNC11-I-05, SYNC11-E-01, `deriveActivityStatus` matrix SYNC11-U-05,
`RequestSync`/`StartPriority`/`SyncPositionsWatched` cases) are RETIRED for
detail — replaced by LIVE-* below. Scanner-only sync engine cases (§20.1,
SYNC-U-01..03, SYNC-I-04..06, `SyncWallet`/`SyncAll`/tiers/backoff) stay green
and untouched. `DataSyncing`/`DataStale` constants stay for scanner
`trader_period_metrics` rows only; detail asserts ready/error exclusively.

#### Unit

| Case | Function | Input | Expected |
|------|----------|-------|----------|
| LIVE-U-01 | `mapHLFillsToTrader` skip rules | Mixed side B/A/unknown, qty≤0, px<0, time≤0, bad closedPnl, bad fee, empty coin | Bad rows skipped; fee-invalid keeps row with fee 0; valid mapped (`TestMapHLFillsToTrader_SkipRules`) |
| LIVE-U-02 | `parseFundingPayments` normalize | Valid + time≤0 + empty coin + bad usdc + negative paid usdc | Bad skipped; signed usdc kept as-is; coin upper-cased (`TestParseFundingPayments_Normalize`) |
| LIVE-U-03 | `attributeFunding` window | 2 trades (BTC Jan 1-10, ETH Jan 5-15) + payments inside/outside/boundary per coin | Only `openTime ≤ time ≤ closeTime` same-coin summed; cross-coin ignored; empty → zeros (`TestAttributeFunding_Window`) |
| LIVE-U-04 | `completedTradesToRows` net/funding | Long win + short loss with funding array (incl. short array) | Side LONG/SHORT; `funding` attached by index (missing→0); `NetPnl()=pnl-fees` (`TestCompletedTradesToRows_NetFunding`) |
| LIVE-U-05 | `computeLiveMetrics` fold | 2 wins + 1 loss + 1 breakeven, volumes, equity curve | `pnl`=Σnet; `roi`=pnl/volume fallback; win_rate excludes breakeven; profit_factor finite; maxDD from curve else nil (`TestComputeLiveMetrics_Fold`) |
| LIVE-U-06 | `periodFillsLookback` map | 1D/7D/30D/ALL/empty | 1/7/30d true; ALL false (no fills window); default 30d (`TestPeriodFillsLookback_Map`) |
| LIVE-U-07 | `aggregateLiveEquity` fold | day/week/month/allTime points + out-of-range + bad value/time | Only [from,now] valid folded via `AggregateEquityDaily`; DTOs oldest-first; curve for drawdown (`TestAggregateLiveEquity_Fold`) |
| LIVE-U-08 | `NewLiveClient` defaults | Zero floor/concurrency/timeout | Floor 200ms, concurrency 4, single 12s, window 25s; `Interval()`/`Concurrency()` report (`TestNewLiveClient_Defaults`) |
| LIVE-U-09 | `OnDemandCache` TTL/expiry | Set → fresh get → expire → stale retained | Fresh hit returns value; expired keeps stale for degradation; errors not cached (`TestOnDemandCache_TTLExpiry`) |
| LIVE-U-10 | `OnDemandCache` single-flight | N concurrent `GetOrFetch` same key, counting fetch | Fetch runs once per burst; all callers share value (`TestOnDemandCache_SingleFlight`) |
| LIVE-U-11 | Live pacer floor | `LiveClient` floor 200ms vs sync 2s | Live interval ~200ms; sync pacer untouched (`TestLivePacer_Floor`) |
| LIVE-U-12 | `SubscriptionMessage` shape | `userFills`/`orderUpdates`/`userFundings`/`userNonFundingLedgerUpdates` + addr | `{method:subscribe, subscription:{type,user}}`; fills adds `aggregateByTime:false` (`TestSubscriptionMessage_Shape`) |
| LIVE-U-13 | Watcher refcount/lifecycle | 1 sub → 10 subs same wallet → unsub to 0 | Exactly 1 upstream watcher; `WatcherCount()=1`; last unsub tears down + memory released (`TestWatcher_RefcountLifecycle`) |
| LIVE-U-14 | Watcher reconnect states | `Subscribe` → `Reconnect` (fake dialer kill) | `DISCONNECTED→RECONNECT→RESYNC→RECONCILE→LIVE`; events carry state; never stale-as-LIVE (`TestWatcher_ReconnectStates`) |
| LIVE-U-15 | Watcher concurrency gate | Gate 4, N concurrent bootstraps | At most 4 concurrent RESYNCs; overflow retries without hang (`TestWatcher_ConcurrencyGate`) |
| LIVE-U-16 | Watcher `OnFill`/`OnFunding`/`OnOrder` | Fill + funding + order ingests in LIVE vs non-LIVE | LIVE emits `wallet.fill.created`+`state.updated`; non-LIVE buffers with current state; funding/order envelopes emitted (`TestWatcher_OnFillFundingOrder`) |
| LIVE-U-20 | `getFillsUniverse` sharing | 3 concurrent consumers, counting fake + 120ms delay, same (venue,addr,now) | Exactly 1 `FetchFillsWindow`; all share `FetchedAt=now` (`TestUniverse_Sharing_SingleFetch`) |
| LIVE-U-21 | `sliceUniverse` windows | 5 fills (12h/3d/10d/20d/29d) + boundary/future/nil/zero-window | 1D→1, 7D→2, 30D→5; boundary inclusive; future excluded; nil/zero→empty (`TestSliceUniverse_Windows`) |
| LIVE-U-22 | Truncated propagate | Universe `truncated=true` → `fetchLiveActivity` + `fetchLivePerformance` 7D | Both `partial:true`, `as_of=FetchedAt`, no refill (still 1 fetch) (`TestUniverse_TruncatedPropagates`) |
| LIVE-U-23 | Universe evict 128+2xTTL | 130 universes (65 stale >2xTTL) + pinned non-universe keys | All stale dropped, universes ≤128, non-universe kept (`TestUniverse_EvictKeepsFreshDropOld`) |
| LIVE-U-24 | Universe TTL expiry | Short TTL 60ms: hit→hit→sleep 90ms→miss | 2 hits cost 1 fetch; expiry refetches (count 2) (`TestUniverse_TTLExpiryRefetch`) |
| LIVE-U-25 | Shared Detail+Activity+Performance | Integration counting-fake, 3 endpoints concurrent (150ms delay) | 1 window-fetch; 1 BTC cycle in all payloads; `as_of` equal; ready+not partial (`TestRepo_LiveUniverse_SharedFetch`) |

#### Handler

| Case | Endpoint | Scenario | Expected |
|------|----------|----------|----------|
| LIVE-H-01 | GET /positions | Known wallet, mock live OK | 200 `ready`, `as_of` set, `positions[]` never null, server sort (`TestHandler_Positions_LiveReady`) |
| LIVE-H-02 | GET /positions | HL error with stale cache / without cache | Stale+`error` / empty+`error` (never null, never 500) (`TestHandler_Positions_LiveError`) |
| LIVE-H-03 | GET /positions | Unknown wallet / bad address / bad sort/dir / unknown venue | 404 / 400 INVALID_FILTER / 400 / 404 (`TestHandler_Positions_LiveValidation`) |
| LIVE-H-04 | GET /activity | Default (no params), mock 30d universe | 200 `ready`, limit 20, `as_of`+`partial:false`, `counts` over universe, rows never null (`TestHandler_Activity_LiveReady`) |
| LIVE-H-05 | GET /activity | HL error with/without stale | Stale+`error` / empty+`error`+`partial:true` (`TestHandler_Activity_LiveError`) |
| LIVE-H-06 | GET /activity | limit 0/101/abc, bad cursor, bad sort/dir/result/side, unknown wallet | 400 INVALID_FILTER (cursor sig/fp), 404 unknown (`TestHandler_Activity_LiveValidation`) |
| LIVE-H-07 | GET /performance | period 1D/7D/30D/ALL, mock live | 200 `period` echoes, `metrics`+`equity[]` (ALL equity-only when LB missing) (`TestHandler_Performance_LiveReady`) |
| LIVE-H-08 | GET /performance | HL error; period=90D; unknown/invalid | Stale+`error` / empty+`error`; 400 / 404 / 400 (`TestHandler_Performance_LiveErrorValidation`) |
| LIVE-H-09 | GET /balances|fills|orders|transfers | Interactive client paths (valid + validation) | Same shapes as §19.11 WT-H-01..09 but behind `hlLive` (TTL+single-flight); HL error degrades (never 500) (`TestHandler_LiveTabs_Interactive`) |
| LIVE-H-10 | GET /traders/ws | Connect → subscribed → wallet.* frames; ping; close | `{type:subscribed}` then `wallet.connection.updated`/`wallet.position.updated`; ping→pong; close unsubscribes (`TestHandler_WS_WalletEnvelope`) |
| LIVE-H-11 | POST /traders/{wallet}/sync | Any call (route removed) | 404/405 (no route); no `SyncResponse` in swagger (`TestHandler_Sync_Removed`) |

#### Integration (`//go:build integration`)

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| LIVE-I-01 | Positions live (fake HL) | Registry + fake `FetchClearinghouseState` → `Positions` twice 3s apart | Equal snapshot (TTL hit), `as_of` set, `ready`; zero queries to `trader_positions` (`TestRepo_LivePositions_TTL`) |
| LIVE-I-02 | Activity live (fake HL) | Fake 30d fills + funding → `Activity` default + filtered + paged | Rows ⊆ trailing 30d; `counts` match universe; `net=pnl-fees`; funding attributed; `partial` on 10k-cap (`TestRepo_LiveActivity_Window`) |
| LIVE-I-03 | Performance live (fake HL) | Same fills universe → `Performance?period=30D` + ALL | Metrics consistent with `/activity` universe; ALL from portfolio/LB; equity from `FetchPortfolio` (`TestRepo_LivePerformance_Consistent`) |
| LIVE-I-04 | Watcher multi-subscriber | 10+ browser subs one wallet (fake upstream dialer) | Exactly 1 upstream watcher (`UpstreamSubscribes=1`); last unsub tears down (`TestRepo_Watcher_SharedUpstream`) |
| LIVE-I-05 | Watcher reconnect | Kill upstream (test double) → `Reconnect` | `RECONNECT→RESYNC→LIVE`, no stale-as-LIVE; resync snapshot refreshed (`TestRepo_Watcher_Reconnect`) |
| LIVE-I-06 | Detail never reads sync tables | Positions/activity/performance flows with query-log/counting test double | Zero queries to `trader_positions`/`trader_trades`/`trader_period_metrics` (`TestRepo_LiveDetail_NoSyncReads`) |
| LIVE-I-07 | Scanner pipeline intact | `SyncWallet`/`SyncAll` daily/period/equity after teardown | Daily/period rows written; scanner suites green; no `ReplaceTradesForDay` in path (`TestRepo_ScannerAfterTeardown_Intact`) |

#### E2E (`//go:build e2e`)

| Case | Flow | Steps | Expected |
|------|------|-------|----------|
| LIVE-E-01 | Open wallet → data without sync tables | Seed registry only (no sync rows) → GET positions/activity/performance → GET ws subscribe | 200 `ready` on all tabs without any sync pass; `as_of` set; rows never null (`TestE2E_Trader_LiveDetailFlow`) |
| LIVE-E-02 | Watcher share + teardown | 10 WS subs one wallet → last unsub | 1 upstream watcher during; 0 after; memory released (`TestE2E_Trader_WatcherShare`) |
| LIVE-E-03 | Reconnect E2E | Kill upstream WS (test double) during live session | `RECONNECT→RESYNC→LIVE` frames; no full refetch; badge never LIVE on stale (`TestE2E_Trader_WatcherReconnect`) |

Teardown evidence (WS-E, no migration): `git status` shows `D migrations/000030_*`
(files withdrawn); `grep -rn "RequestSync\|StartPriority\|deriveActivityStatus\|SyncPositionsWatched\|sync_priority"` hits Go = 0 (only TESTPLAN history +
one `service.go` removal comment); `POST /traders/{wallet}/sync` + `SyncResponse`
absent from `docs/swagger.{json,yaml}` + `docs/docs.go` (0 hits); detail
`data_status` ∈ {ready,error} asserted in LIVE-H-01..08 (no syncing/stale);
scanner `trader_daily_stats`/`trader_period_metrics`/`trader_equity_daily`
pipeline + 6h cadence unchanged (LIVE-I-07).

Env deviations (M6): no cgo/gcc → gates WITHOUT `-race` (`CGO=0 go test
-count=1`); no `golangci-lint` → `go vet` + `gofmt -l` substitute.

### 19.14 Sidebar 3-event deltas (contract `SIDEBAR-3EVENTS.md` frozen 2026-10-10)

Additive over v1.2, WS-only (no swagger, no migration). Sidebar listens ONLY
to limit placements, open-dir fills, completed-cycle closes. BE deltas: D1
`wallet.fill.created` data gains `dir` (+`closedPnl` already present,
populated from userFills mapping on the watcher path); D2 NEW
`wallet.order.created` on first-seen oid (watcher `snapshot.Orders` map,
payload OrderDTO + `status:"open"`), afterwards `wallet.order.updated` as
today; D3 no change to legacy `{type:activity}` harvest path (sidebar
ignores it, trades tab untouched).

#### Unit

| Case | Function | Input | Expected |
|------|----------|-------|----------|
| SB-U-01 | `WatcherManager.OnOrder` first-seen vs repeat | New oid 111 → same oid ×2 → new oid 222 | `wallet.order.created` once (payload OrderDTO + `status:"open"`) → 2× `wallet.order.updated` (old shape, no `status`) → new oid `created` once; snapshot holds both oids (`TestWatcher_OrderCreatedOncePerOid`) |
| SB-U-02 | `mapUserFills` dir/closedPnl | Open Long/0, Close Long/12.5 + bad sz row | Dir verbatim, closedPnl parsed, bad skipped; DTO JSON always has `dir` + `closed_pnl` keys (`TestMapUserFills_PreservesDirClosedPnl`) |
| SB-U-03 | `WatcherManager.OnFill` envelope | FillDTO dir Open Long, closedPnl 0 | First frame `wallet.fill.created` data carries dir + closedPnl (`TestWatcher_OnFillEmitsDirClosedPnl`) |
| SB-U-04 | `WatcherManager.OnRawUserFill` mapping | Valid userFills row + invalid sz + unwatched wallet | Valid maps via same rules and emits (dir kept); invalid/unwatched return false, emit nothing (`TestWatcher_OnRawUserFill_MapsDir`) |

#### Integration (`//go:build integration`)

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| SB-I-01 | Watcher order created shared | Fake live seeds oid 9001 → 10 subs → OnOrder seeded/new/repeat | 1 watcher + 1 upstream subscribe; seeded → `updated` on all 10; new oid → `created` once (status open) on all 10; repeat → `updated`; last unsub tears down (`TestRepo_Watcher_OrderCreatedOnceShared`) |
| SB-I-02 | Watcher fill dir end-to-end | Subscribe → OnRawUserFill Open Short/7.5 | `wallet.fill.created` data keeps dir/closedPnl/coin (`TestRepo_Watcher_FillCreatedDirEndToEnd`) |

---

## 20. Scale, Perf & Nightly

### 20.1 Sync scale (pool, adaptive pacing, tiers)

Design: SyncAll fans out over W workers (default 4) sharing one venue rate
limiter; pacer starts at the client interval, doubles on 429/rate-limit class
(up to a cap), decays to floor on success streaks; tier by `last_trade_at`
(hot ≤7d → normal cycle, cold → 24h cycle, pending/error-due first);
portfolio fetch follows the wallet's own cycle.

| Case | Function | Input | Expected |
|------|----------|-------|----------|
| SYNC-U-01 | Pool partition | 10 wallets, 4 workers, fake fetch | Each processed exactly once, no dup/skip |
| SYNC-U-02 | Adaptive pacer | 429, 429, then success ×5 | Interval ×2 ×2, then decays to floor; bounded both ends |
| SYNC-U-03 | Tier selection | last_trade now-1d / now-30d / never-synced | hot / cold / pending-first |

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| SYNC-I-04 | Pool end-to-end | 20 wallets, pool 4, fake fills | All done, cursors advanced, counts exact |
| SYNC-I-05 | 429 recovery | Upstream 429×2 then OK (real client, fake server) | Attempt gaps grow (backoff), then ready + retry reset |
| SYNC-I-06 | Cold tier skip | Cold wallet, interval not due | Skipped this cycle; processed when due |

### 20.2 Funding collector (store-on-change)

Design: per (venue, instrument) compare incoming rate with last stored row;
store when the rate differs OR the last row is older than the 1h heartbeat
(chart continuity); otherwise skip. Kills ~99% duplicate rows at current
cadence; 90d retention stays as the safety net.

| Case | Function | Input | Expected |
|------|----------|-------|----------|
| FUND-U-01 | shouldStore decision | Same rate + fresh heartbeat / changed rate / stale heartbeat | skip / store / store |

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| FUND-I-01 | Collector cycle | Unchanged rates → no rows; changed rate → 1 row; heartbeat due → 1 row | Matches decision table end-to-end |
| FUND-I-02 | Retention endpoint green | Full cleanup after orderbook funcs removed | 200, no error |

### 20.3 Perf suite (tag `perf`)

Deterministic synthetic seeder (fixed seed): N wallets + 30D period rows with
varied metrics. Default N=100k (`PERF_WALLETS` env overrides to 500k/1M).
Run: `go test -tags=perf -run TestPerf_ ./internal/trader/`.

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| PERF-01 | Scanner p95 (100k) | 50 mixed queries (AND + sort + cursor walk) | p95 documented (measured 115ms dev, target <500ms); EXPLAIN uses indexes, no seq scan on period metrics |
| PERF-02 | Sync throughput | 1k wallets, fake fetch, pool on | ~5900/min measured, zero failures/duplicates |
| PERF-03 | WS burst 100k events | 10k unique ×10 deliveries | 100k in ~5.5s measured; bounded memory, drops counted, all unique land |

### 20.4 Nightly upstream checks (tag `nightly`, CI cron 2AM)

Read-only live shape checks (no DB writes): fail loudly on upstream drift so
daytime pipelines never silently ingest garbage. CI: `.github/workflows/ci-nightly.yml`
(`schedule: cron '0 2 * * *'`, `go test -tags=nightly ./internal/hyperliquid/`).

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| NIGHTLY-01 | Leaderboard shape | Live stats API | `leaderboardRows` present; row keys + day/week/month/allTime windows |
| NIGHTLY-02 | WS frame shape | Dial + subscribe BTC, read 1 frame | `users` has exactly 2 addresses |
| NIGHTLY-03 | Portfolio shape | Live portfolio for a known trader | 8 windows with `accountValueHistory` pairs |
| NIGHTLY-04 | Universe vs cap | Live meta universe count | Non-empty and below subscription cap (early warning) |



---

### 19.15 Multi-dex positions (contract v1.3, HIP-3)

Additive over v1.2 (positions) and v1.3 (balances). Aggregates across
the default + named perp dexes (perpDexs). No migration, no swagger schema
change.

#### Unit

| Case | Function | Input | Expected |
|------|----------|-------|----------|
| MD-U-01 | FetchPerpDexs decode | payload [null,{"name":"xyz"},{"name":"flx"}] | ["xyz","flx"], null skipped |
| MD-U-02 | FetchPerpDexs request body | httptest server | body is {"type":"perpDexs"} |
| MD-U-03 | aggregate merge | default 1 pos + xyz 2 pos | 3 rows, coin prefix kept, summary summed |
| MD-U-04 | aggregate nil summary | dex A values, dex B empty | sums equal dex A, not nil |
| MD-U-05 | aggregate partial failure | xyz errors, default ok | ready, default rows only |
| MD-U-06 | aggregate total failure | every dex errors | error, empty non-nil rows |
| MD-U-07 | aggregate all-nil field | both dexes return empty strings | field nil |
| MD-U-08 | aggregate concurrency bound | 11 dexes | at most 4 in flight at any time |
| MD-U-09 | aggregate default-dex failure | default errors, named dex ok (empty) | error (never a `ready` empty snapshot; prevents spurious $0 header on bootstrap) |

#### Integration (//go:build integration)

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| MD-I-01 | positions endpoint multi-dex | fake live with default + xyz fixtures | positions endpoint returns both dex rows, summed summary |
| MD-I-02 | balances endpoint multi-dex | fake live with default + xyz fixtures | perp account_value = sum, spot unchanged |
| MD-I-03 | dex-list cache | two calls within 5m | perpDexs fetched once |

#### E2E (//go:build e2e)

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| MD-E-01 | multi-dex wallet flow | GET /traders/{wallet}/positions | includes HIP-3 coin rows, data_status=ready, as_of non-null |


---

### 19.17 Admin settings (contract v1.5)

#### Unit

| ID | Target | Input | Expected |
|----|--------|-------|----------|
| AS-U-01 | `SetMaxWalletsPerUser` | value 0 | error (out of range) |
| AS-U-02 | `SetMaxWalletsPerUser` | value 1001 | error (out of range) |
| AS-U-03 | `SetMaxWalletsPerUser` | value 100 | persisted, cache invalidated |
| AS-U-04 | `MaxWalletsPerUser` cache | two calls within 5m | DB read once |
| AS-U-05 | `MaxWalletsPerUser` fallback | DB error | returns 50, logs warning |
| AS-U-06 | `TraderSyncHotInterval` fallback | DB error / missing key | 30m default |
| AS-U-07 | `TraderPortfolioInterval` fallback | DB error / missing key | 30m default |
| AS-U-08 | `TraderPortfolioColdInterval` fallback | DB error / missing key | 72h default |
| AS-U-09 | `SetAdminSettings` trader intervals | hot 3600, portfolio 7200, cold 43200 | persisted, `onUpdate` fired once with new values |
| AS-U-10 | `SetTraderSyncIntervals` validation | hot/portfolio out of [60,86400]; cold out of [3600,1209600] | validation error |
| AS-U-11 | Telegram digest settings defaults/set | no rows; set window 60, threshold 5, hold 600 | defaults 20s/20/300s; setters persist and getters reflect |
| AS-U-12 | `SetTelegramSettings` partial update | digest fields only | persisted; all `onUpdate` callbacks fired |
| AS-U-13 | `SetAdminSettings` telegram fields | `telegram_*` pointers | persisted to `app_settings` |

#### Handler

| ID | Case | Expected |
|----|------|----------|
| AS-H-01 | GET settings unauth | 401 |
| AS-H-02 | GET settings non-admin | 403 |
| AS-H-03 | GET settings admin | 200 `{max_wallets_per_user}` |
| AS-H-04 | PATCH settings non-admin | 403 |
| AS-H-05 | PATCH settings admin, value 100 | 200, persisted |
| AS-H-06 | PATCH settings admin, value 0 | 400 |
| AS-H-07 | PATCH settings admin, trader intervals | 200, persisted to `app_settings` |
| AS-H-08 | PATCH settings admin, interval out of range | 400 |
| AS-H-09 | GET settings admin | 200 includes `trader_sync_hot_interval_seconds`, `trader_portfolio_interval_seconds`, `trader_portfolio_cold_interval_seconds` |
| AS-H-10 | PATCH telegram settings digest fields | partial `digest_window_seconds` / `hft_order_threshold` / `hft_hold_seconds` | 200, persisted, runtime dispatcher updated |
| AS-H-11 | PATCH telegram settings invalid digest range | threshold 0, hold 10, window 3601 | 400 validation |
| AS-H-12 | GET admin settings Telegram digest | no rows | 200 includes defaults 20/20/300 |

#### Integration

| ID | Case | Expected |
|----|------|----------|
| AS-I-01 | admin sets 3, user has 2 wallets, add 2 new | 409 cap exceeded |
| AS-I-02 | admin sets 10, user has 2, add 2 new | 200, 4 wallets |
| AS-I-03 | cache invalidation after set | DB value updated, cache refreshed |

---

### 19.18 Funding arbitrage live-only (contract v1.6)

#### Unit

| ID | Target | Input | Expected |
|----|--------|-------|----------|
| FA-U-01 | `buildArbitrageToken` | fundingA missing | nil |
| FA-U-02 | `buildArbitrageToken` | fundingB missing | nil |
| FA-U-03 | `GetFundingArbitrage` | mixed available/unavailable tokens | excludes unavailable tokens from pairs |

#### Handler

| ID | Case | Expected |
|----|------|----------|
| FA-H-01 | flatten/pagination total | filtered (live-only) token count | total reflects filtered count |

---

### 19.16 Telegram notifications (contract v1.4)

#### Unit

| Case | Function | Input | Expected |
|------|----------|-------|----------|
| TG-U-07 | mapper: order created open non-reduce | WalletEvent order created | `limit_placed` |
| TG-U-08 | mapper: order created reduce-only | WalletEvent order created | `close_limit_placed` |
| TG-U-09 | mapper: canceled order | WalletEvent order updated | `order_canceled` |
| TG-U-10 | mapper: Open fill | WalletEvent fill created | `position_opened` |
| TG-U-11 | mapper: Close fill pnl>0 | WalletEvent fill created | `position_closed` (take-profit) |
| TG-U-12 | mapper: Close fill pnl<0 | WalletEvent fill created | `position_closed` (stop-loss) |
| TG-U-13 | TP/SL classification | trigger orders | LONG+above TP, LONG+below SL, SHORT inverted |
| TG-U-14 | coalescing | 3 fills in 3s | 1 intent, summed size, weighted price |
| TG-U-15 | dedup | same dedup key twice | one outbox row |
| TG-U-20 | supervisor diff | enable/disable group | Retain/Release |
| TG-U-21 | TP/SL close layout | close fill data + wallet/link | title `COIN SIDE`; full wallet is the only link; entry/exit/size/net/duration lines; no fee/Following/`Xem ví` |
| TG-U-22 | group line | group `Alpha` vs `Following` | `Nhóm: Alpha` shown; `Following` omitted |
| TG-U-23 | missing close fields | no entry/exit/duration | rendered as `—`, no raw `{placeholder}` |
| TG-U-24 | close number formatting | net `-0.2668`, fee `0.00464`, size `116` | `-$0.27`, size `116`, no `-$-…` |
| TG-U-25 | mapper close entry/net | close long/short fills | `net=closedPnl-fee`; entry derived from exit, size, side |
| TG-U-26 | coalescer close totals | multiple close fills | merged size/price, `net=sum(closedPnl)-sum(fee)`, weighted entry; latest close time |
| TG-U-27 | close duration from fill history | opener + partial/close fills in watcher snapshot | duration = close time - cycle open time; unknown opener => `—` |
| TG-U-28 | common event layout | position opened, limit, close limit, canceled, TP set, SL set | action/coin/side title; group only when real; full wallet link; label-value rows; no `who`/`Following`/`Xem ví` |
| TG-U-29 | order event rows | limit/close limit/canceled data | `Giá đặt`, `KL`, `Giá trị`, `Thời gian`; value = size × price |
| TG-U-30 | TP/SL set rows | trigger + optional limit price | value = size × trigger; `Giá giới hạn` only when limit > 0 |
| TG-U-31 | event missing values | missing price/size/time/link | `—` or omitted link; no raw `{placeholder}` |
| TG-U-32 | event locale labels | VI/EN for 6 event kinds | same layout, localized titles and labels |
| TG-U-33 | close regression | TP/SL close data | existing close layout/tests remain unchanged |
| TG-U-34 | sender 429 retry-after | 429 with `parameters.retry_after` / description fallback | retryable error; `RetryAfterOf` returns parsed duration |
| TG-U-35 | outbox worker batch | 2 due rows, limit 10 | newest-first rows sent/marked; limit passed to repo; stale rows expired (~1h cutoff) |
| TG-U-36 | outbox worker permanent error | 400 `chat not found` | not marked sent; attempts forced to max (row dropped) |
| TG-U-37 | outbox worker 429 pause | first send returns 429 retry after 60s | loop halts after row 1; next attempt >= 60s; paused RunOnce sends nothing |
| TG-U-38 | supervisor retain retry | first Retain fails (wallet not yet priority), then succeeds | failed retain is not tracked; next reconcile retries; success is tracked and not re-retained |
| TG-U-39 | digester window/dedup/buckets | intents with duplicate key, multiple wallets, flush before/after window | one bucket per user/chat/wallet; duplicate dedup key counted once; only expired buckets flush |
| TG-U-40 | digest data aggregation | limit/cancel/close intents, max groups 2 | grouped by kind+coin+side, summed size/PnL, `more` count set |
| TG-U-41 | digest render VI/EN | digest data with link/group/PnL | localized title/action labels, size/PnL lines, link, `+N` line; empty Following group omitted |
| TG-U-42 | HFT order classification | order events above threshold, then fills | orders digest only after threshold and during hold; fills always individual |

#### Integration (//go:build integration)

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| TG-I-03 | dedup across restarts | unique index | duplicate blocked |
| TG-I-04 | HFT order digest flush | threshold 1, 4 order intents, min_events 2 | first order individual; one digest outbox row (`:digest:` key), body has `3×` |
| TG-I-05 | normal order pass-through | 1 order intent, default threshold | individual order row (non-digest key), not a digest |
| TG-I-06 | fills bypass HFT digest | threshold 1, position opened/closed intents | individual fill rows, never `:digest:` |

---

## Summary

| Module | Unit | Handler | Integration | E2E | Total |
|--------|------|---------|-------------|-----|-------|
| Auth | 51 | 30 | 25 | 13 | **119** |
| Venue | 10 | 8 | 5 | 0 | **23** |
| Instrument | 9 | 8 | 5 | 0 | **22** |
| Market | 16 | 5 | 5 | 0 | **26** |
| OrderBook | 26 | 4 | existing | 0 | **30+** |
| UnifiedState | 24 | 3 | 0 | 0 | **27** |
| Opportunity | 27 | 4 | 0 | 0 | **31** |
| Strategy | 13 | 9 | existing | 0 | **22+** |
| Risk | 30 | 2 | existing | 0 | **32+** |
| Execution | 21 | 4 | existing | 0 | **25+** |
| Reconciliation | 17 | 3 | existing | 0 | **20+** |
| Storage | 17 | 2 | 0 | 0 | **19** |
| FundingArb | 7 | 2 | 0 | 0 | **9** |
| Collector | 4 | 0 | 2 | 0 | **6** |
| Trader Scanner v1.1 | 30 | 13 | 22 | 4 | **69** |
| Wallet Tabs v1 WS1-WS6 (§19.11) | 16 | 12 | 6 | 2 | **36** |
| Wallet Detail Live v1.2 (§19.13) | 16 | 11 | 7 | 3 | **37** |
| Sidebar 3-event deltas (§19.14) | 4 | 0 | 2 | 0 | **6** |
| Sync Scale | 3 | 0 | 3 | 0 | **6** |
| Perf & Nightly (perf/nightly tags) | - | - | - | - | **7** |
| Cross-module | - | - | - | - | **5** |
| Security | - | - | - | - | **6** |
| **TOTAL** | **~336** | **~106** | **~78** | **~31** | **~559** |

## Timeout optimization (BE)
- HTTP server WriteTimeout raised to 90s (worst-case live read: portfolio 12s + fills window 25s); ReadTimeout 15s, IdleTimeout 60s.
- Gin middleware `Timeout(55s)` (internal/httpserver/timeout.go) wraps trader read routes only; skips paths ending in /ws or equal to /market/subscribe. Returns 504 JSON {success:false,error:{code:GATEWAY_TIMEOUT,message:request timed out}}.
- fetchLivePerformance (1D/7D/30D) parallelizes FetchPortfolio and getFillsUniverse via sync.WaitGroup; portfolio error -> equity empty still ready; fills error -> return error; ALL unchanged.


---

### 19.19 Admin perp dexes (contract v1.6)

#### Unit

| ID | Target | Input | Expected |
|----|--------|-------|----------|
| PD-U-01 | `GetPerpDexes` cache | two calls within 5m | DB read once |
| PD-U-02 | `GetPerpDexes` fallback | DB error | returns ["xyz"] |
| PD-U-03 | `SetPerpDexes` | duplicate dex | error |
| PD-U-04 | `SetPerpDexes` | unknown dex | error (validated against FetchPerpDexs) |
| PD-U-05 | `SetPerpDexes` | valid list | persisted, cache invalidated |
| PD-U-06 | `PerpDexSettings.Validate` | empty list | valid (default only) |

#### Handler

| ID | Case | Expected |
|----|------|----------|
| PD-H-01 | GET unauth | 401 |
| PD-H-02 | GET non-admin | 403 |
| PD-H-03 | GET admin | 200 {dexes} |
| PD-H-04 | PATCH non-admin | 403 |
| PD-H-05 | PATCH admin, valid | 200, persisted |
| PD-H-06 | PATCH admin, unknown | 400 |

#### Integration

| ID | Case | Expected |
|----|------|----------|
| PD-I-01 | configured dexes fan-out | positions/orders aggregate across configured dexes |
| PD-I-02 | cache invalidation after set | DB value updated, cache refreshed |

#### E2E

| ID | Case | Expected |
|----|------|----------|
| PD-E-01 | admin updates perp dex list | subsequent trader reads use new list |

---

### 19.20 Performance PnL/VALUE series (contract v1.7)

#### Unit - parser (internal/hyperliquid)

| ID | Target | Input | Expected |
|----|--------|-------|----------|
| PS-U-01 | `FetchPortfolio` | base + perp windows with both histories | both parsed per window; perp names kept |
| PS-U-02 | `FetchPortfolio` | malformed pair / window | pair/window skipped, clean windows kept |
| PS-U-03 | `FetchPortfolio` | null/empty histories | non-nil empty slices |

#### Unit - trader service

| ID | Target | Input | Expected |
|----|--------|-------|----------|
| PS-U-04 | `mapPortfolioSeries` | mode=perps | 4 range keys; perpDay/perpWeek/perpMonth/perpAllTime sources |
| PS-U-05 | `mapPortfolioSeries` | mode=combined | 4 range keys; day/week/month/allTime sources |
| PS-U-06 | `mapPortfolioSeries` | unsorted + invalid points | sorted ASC; invalid values and time<=0 skipped |
| PS-U-07 | `Performance` | mode=bogus | `INVALID_FILTER` |
| PS-U-08 | `performanceCacheKey` | perps vs combined | distinct keys; empty mode normalizes to perps |
| PS-U-09 | `fetchLivePerformance` | series_only=true | no fills fetch; series populated; metrics=nil; equity=[] |

#### Handler

| ID | Case | Expected |
|----|------|----------|
| PS-H-01 | performance default mode | 200, `mode=perps`, 4 series keys, non-null arrays |
| PS-H-02 | performance `mode=combined` | 200, combined forwarded |
| PS-H-03 | performance `mode=bogus` | 400 `INVALID_FILTER` |
| PS-H-04 | performance unknown wallet | 404 `COMMON-903` |
| PS-H-05 | performance `series_only=true` | 200, `metrics=null`, `equity=[]`, series present |
| PS-H-06 | performance `series_only=false` (default) | 200, metrics present |

#### Integration (`//go:build integration`)

| ID | Case | Expected |
|----|------|----------|
| PS-I-01 | perps then combined within TTL | 2 portfolio fetches (mode-keyed cache); series map distinct windows |
| PS-I-02 | repeat same mode within TTL | 1 fetch; series still has all 4 range keys |

#### E2E

| ID | Case | Expected |
|----|------|----------|
| PS-E-01 | existing `TestE2E_Trader_WalletTabsFlow` | performance still 200 with default `mode=perps` and series map |

---

### 19.21 Funding Arbitrage E2E

Note: OI is USD notional (Hyperliquid converted in adapter; consistent with Binance/Extended/Variational).

#### E2E (`//go:build e2e`)

| ID | Case | Expected |
|----|------|----------|
| E2E-FND-01 | happy path | GET /v1/funding/arbitrage?venue_id=<A>,<B>: 200; exactly 1 pair; tokens len 1; symbol HUMA-PERP; funding_available=true; is_stale=false; venue_a_funding_rate 0.0001; venue_a_interval_seconds 28800; venue_a_oi 1000; venue_b_oi 2000; rate_1h_percent != nil; long_venue_id = lower-rate venue A; short = B; meta page=1 total_pages=1 has_more=false limit=50 |
| E2E-FND-02 | stale | default: 0 tokens; include_stale=true: 1 token with is_stale=true |
| E2E-FND-03 | pagination | 3 tokens (T1,T4,T5), limit=2: page1 2 tokens has_more=true total_pages=2; page2 1 token has_more=false |
| E2E-FND-04 | validation | 1 venue -> 400; duplicate venue_id -> 400 |



### 19.22 Trader Overview (contract v2.0)

Endpoint: GET /v1/traders/overview. Public (no JWT).

#### Unit (internal/trader/overview_test.go)

| ID | Case | Expected |
|----|------|----------|
| OV-U-01 | PnLBucketFor boundaries | correct bucket for each threshold (pnl=0 excluded) |
| OV-U-08 | PnL=0 excluded | PnLBucketFor(0) returns "" |
| OV-U-09 | all zero PnL | empty buckets (no pnl buckets populated) |
| OV-U-02 | AccountBucketFor boundaries | correct bucket |
| OV-U-03 | Sentiment thresholds | correct label incl. zero total -> neutral |
| OV-U-04 | LongRatio | correct ratio, zero total -> 0 |
| OV-U-05 | ApproxNotional | correct split, zero total -> 0,0 |
| OV-U-10 | ApproxNotional for account buckets | reuse helper; account bucket notional computed from volume/count |
| OV-U-11 | account bucket sentiment | sentiment derived from long_count/short_count (reuse Sentiment tests) |
| OV-U-06 | CumulativeSeries | carry forward missing days |

#### Handler (internal/trader/handler_test.go)

| ID | Case | Expected |
|----|------|----------|
| OV-H-01 | defaults | 200 with overviewFn called with defaults |
| OV-H-02 | invalid period | 400 INVALID_FILTER |
| OV-H-03 | invalid pnl_metric | 400 INVALID_FILTER |
| OV-H-04 | invalid series_days | 400 INVALID_FILTER |
| OV-H-05 | service error | 500 |

#### Integration (//go:build integration)

| ID | Case | Expected |
|----|------|----------|
| OV-I-01 | aggregate pnl buckets | correct counts/sums |
| OV-I-02 | latest equity dedup | uses latest end_equity |
| OV-I-03 | null equity excluded | not counted |
| OV-I-04 | series window | only days within window |
| OV-I-05 | venue/period isolation | empty for other venue/period |
| OV-I-06 | data status counts | distribution matches |
| OV-I-07 | volume aggregate for account buckets | volume sum and notional computed |
| OV-I-08 | account bucket sentiment from counts | sentiment matches long_count/short_count ratio |

#### E2E (//go:build e2e)

| ID | Case | Expected |
|----|------|----------|
| OV-E-01 | TestE2E_TraderOverview | 200, 6 pnl buckets, 5 account buckets, coverage counts |
| OV-E-02 | invalid params | 400 |
| OV-E-06 | account bucket notional | seed volume; assert account bucket long_notional > 0 |
| OV-E-07 | account bucket sentiment | assert account bucket sentiment != "neutral" when ratio is skewed |

### 19.23 Bucket Detail (contract v2.1)

Endpoint: GET /v1/traders/overview/buckets/:kind/:id (+ /wallets, /markets). Public (no JWT).

#### Unit (internal/trader/overview_test.go)

| ID | Case | Expected |
|----|------|----------|
| BD-U-01 | ValidBucketID | validates kind/id |
| BD-U-02 | SentimentFloat | notional ratio sentiment |
| BD-U-03 | rangeDays | 24H/7D/30D mapping |
| BD-U-04 | WinRatePct(0,0)/(2,1) | nil / 66.666... |


#### Handler (internal/trader/handler_test.go)

| ID | Case | Expected |
|----|------|----------|
| BD-H-01 | bucket detail defaults | 200 |
| BD-H-02 | invalid kind | 400 |
| BD-H-03 | invalid bucket id | 400 |
| BD-H-04 | invalid range | 400 |
| BD-H-05 | not found | 404 |

#### Integration (//go:build integration)

| ID | Case | Expected |
|----|------|----------|
| BD-I-01 | bucket summary aggregates | correct wallet count, pnl split, notional |
| BD-I-02 | positioning series | daily long share (positioning = snapshot notional, fallback trades) |
| BD-I-03 | markets aggregation | positions/trades fallback |
| BD-I-04 | wallets pagination/sort | correct order/pages |
| BD-I-05 | retention | trades 60d, snapshots 30d |
| BD-I-06 | null metrics wallet | win_rate/volume/realized_pnl are null |
| BD-I-07 | trades wallet (wins=2,losses=1) | win_rate ≈ 66.67 |
| BD-I-08 | ORDER BY win_rate DESC NULLS LAST | nulls last |


#### E2E (//go:build e2e)

| ID | Case | Expected |
|----|------|----------|
| BD-E-01 | bucket detail endpoints | 200 with seeded data |
| E2E-BD-06 | wallet no trades vs trades | "—" / correct % |

### 19.24 Trader Position Sync (removed)

Endpoint `POST /v1/admin/traders/sync-positions` was removed. Position sync now runs only through the background sync worker.
### 19.25 Asset Logo Registry (Phase 1)

#### Unit (internal/assetlogo/*_test.go, internal/assetlogo/providers/*_test.go)

| ID | Case | Expected |
|----|------|----------|
| AL-U-01 | CanonicalKeyCryptoNative format | crypto:native:BTC |
| AL-U-02 | IsValidAssetClass | true for known classes |
| AL-U-03 | TrustWallet BuildURL native | correct raw.githubusercontent URL |
| AL-U-04 | TrustWallet BuildURL token | correct assets/<contract>/logo.png URL |
| AL-U-05 | LogoDev disabled without secret | ErrProviderDisabled |
| AL-U-06 | LogoDev status 200 | ResolvedLogo with bytes + etag |
| AL-U-07 | LogoDev status 202 | RetryAfter parsed |
| AL-U-08 | LogoDev status 404 | error |
| AL-U-09 | LogoDev status 402 | error |

#### Integration (//go:build integration)

| ID | Case | Expected |
|----|------|----------|
| AL-I-01 | CreateAsset upsert by canonical_key | row updated |
| AL-I-02 | asset_aliases UNIQUE NULLS NOT DISTINCT | duplicate (NULL venue) rejected |
| AL-I-03 | ListMissingAssets | assets with missing/error logos |
| AL-I-04 | ListAssetsByVenue | assets aliased to venue |
| AL-I-05 | Seed idempotency | same count after re-run |

## Asset Logo Registry (Phase 2)

### Unit
- ASSETLOGO-STORAGE-01: LocalStorage.Put atomic write, chmod 0644, dir creation.
- ASSETLOGO-STORAGE-02: Path traversal protection rejects non-UUID assetID.
- ASSETLOGO-STORAGE-03: ValidateImage rejects non-allowed MIME (svg), oversize, bad magic bytes, invalid dimensions.
- ASSETLOGO-STORAGE-04: ValidateDownloadURL allowlists hosts.
- ASSETLOGO-CACHE-01: Cache hit returns deep copy; TTL expiry.
- ASSETLOGO-CACHE-02: Negative TTL 7d; ready TTL 30d.
- ASSETLOGO-CACHE-03: Single-flight lock serializes per asset.
- ASSETLOGO-RESOLVER-01: Enqueue dedups in-flight.
- ASSETLOGO-RESOLVER-02: Resolve returns stale/nil and enqueues.
- ASSETLOGO-RESOLVER-03: ResolveSync stores file and updates DB.
- ASSETLOGO-HANDLER-01: ServeLogo 404 when missing.
- ASSETLOGO-HANDLER-02: RefreshLogos returns enqueued/skipped.
- ASSETLOGO-HANDLER-03: ListLogos invalid status 400.

### Integration
- ASSETLOGO-INT-01: Resolver resolves via stub HTTP provider and persists file.

## Asset Logo Registry (Phase 3)

### 19.26 Asset Logo Integration

#### Unit
- OVERVIEW-BUCKET-MARKETS-LOGO-01: BucketMarkets enrichment sets asset_id/asset_category/logo_url from aliases.
- OVERVIEW-BUCKET-MARKETS-LOGO-02: Missing alias yields zero asset_id and empty logo_url.
- OVERVIEW-BUCKET-MARKETS-LOGO-03: Logo URL populated when ready, empty when missing.

#### Integration
- OVERVIEW-BUCKET-MARKETS-LOGO-INT-01: Seed asset aliases + logos -> bucket markets response includes asset_id/logo_url.

#### E2E
- E2E_ASSET_LOGO_01: markets_top includes asset_id and logo_url (or null).

## Asset Logo Registry (Phase 2)
...

## 19.26 Asset Logo Registry E2E

### E2E
- E2E_ASSET_LOGO_01: GET bucket detail markets_top includes asset_id and logo_url (ready) or empty/null (missing).
- E2E_ASSET_LOGO_02: GET /v1/assets/logos/:assetId returns 200 for ready with Cache-Control: public, max-age=31536000, immutable + ETag; 304 on If-None-Match; 404 for missing.
- E2E_ASSET_LOGO_03: POST /v1/admin/assets/logos/refresh returns 200 with enqueued count (admin auth).
- E2E_ASSET_LOGO_04: Serve route reads file from disk (no provider calls).

## Source-aware labels + live positions (bucket detail)

### Unit
- OVERVIEW-BUCKET-MARKETS-SOURCE-01: BucketDetail.MarketsSource is positions when posCount>0 else trades.
- OVERVIEW-BUCKET-MARKETS-SOURCE-02: BucketDetail.NotionalSource is period_volume.
- OVERVIEW-BUCKET-WALLET-LIVE-01: BucketWallets enriches PositionValue/SumUpnl from live positions.
- OVERVIEW-BUCKET-WALLET-LIVE-02: BucketWallets leaves PositionValue/SumUpnl null on HL error/timeout.

### Integration
- OVERVIEW-BUCKET-MARKETS-SOURCE-INT-01: repo.BucketMarkets returns source positions when positions exist.
- OVERVIEW-BUCKET-WALLET-LIVE-INT-01: HL unavailable -> PositionValue/SumUpnl null.

### E2E
- E2E_BUCKET_DETAIL_SOURCE_01: bucket detail markets_source + notional_source asserted.

### 19.27 Positions TP/SL (contract v2.2)

Endpoint: GET /v1/traders/{wallet}/positions?venue=hyperliquid&sort=coin&dir=asc. Additive fields tp_pxs/sl_pxs (number[], always present).

#### Unit (internal/trader/positions_tpsl_test.go)

| ID | Case | Expected |
|----|------|----------|
| TPSL-01 | attachTPSL nil positions | empty non-nil slice |
| TPSL-02 | attachTPSL no orders | TpPxs/SlPxs = [] |
| TPSL-03 | attachTPSL basic TP+SL (long) | TpPxs=[110], SlPxs=[90] |
| TPSL-04 | attachTPSL non-closing side excluded | empty lists |
| TPSL-10 | flatten children inherits fields | child gets parent coin/side/reduceOnly/triggerPx/orderType |
| TPSL-11 | coin suffix after last ':' | xyz:BTC matches BTC position |
| TPSL-12 | short position closing side | B side orders attached |
| TPSL-13 | sort by |px-mark| asc | 110,120,130 for mark 100 |
| TPSL-14 | mark null sorts price asc | 85,95 |
| TPSL-15 | dedupe canonical decimal | 110 and 110.0 deduped |
| TPSL-16 | tie-break price asc | equal abs distance -> price asc |
| TPSL-17 | reduce_only false excluded | empty |
| TPSL-18 | trigger_px zero excluded | empty |
| TPSL-19 | invalid trigger_px excluded | empty |
| TPSL-21 | attachTPSL does not mutate input | input unchanged |
| TPSL-26 | non-nil empty arrays | TpPxs/SlPxs non-nil |
| TPSL-31 | sortTPSL helper | sorted by abs distance |

#### Unit helpers (internal/trader/positions_tpsl_test.go)

| ID | Case | Expected |
|----|------|----------|
| TPSL-08 | normCoin suffix | "BTC" |
| TPSL-09 | parseTrigger valid/invalid | value+ok |
| TPSL-28 | isTP/isSL classification | correct booleans |
| TPSL-19 | dedupeFloats basic | unique values |

#### Service (internal/trader/service_tpsl_test.go, //go:build integration)

| ID | Case | Expected |
|----|------|----------|
| TPSL-05 | service attaches TP/SL | TpPxs/SlPxs populated |
| TPSL-20 | service frontend error non-fatal | ready, empty arrays |
| TPSL-22 | cache key unchanged (60s) | TTL hit |
| TPSL-23 | per-dex fetch | orders from all dexes |
| TPSL-24 | frontend error logged, non-fatal | ready |
| TPSL-25 | no tpslFetcher (nil cast) | positions without TP/SL |
| TPSL-27 | snapshotToDTO copies arrays | tp_pxs/sl_pxs present |
| TPSL-32 | nil arrays -> [] | non-null |

#### Handler (internal/trader/positions_handler_test.go)

| ID | Case | Expected |
|----|------|----------|
| TPSL-06 | payload carries tp_pxs/sl_pxs | arrays present |
| TPSL-29 | empty arrays serialized as [] | non-null |
| TPSL-30 | unknown wallet 404 | 404 |

#### E2E (e2e_trader_test.go, //go:build e2e)

| ID | Case | Expected |
|----|------|----------|
| TPSL-07 | positions endpoint exposes arrays | 200, non-null arrays |


### 19.28 Search empty result (null -> [])

#### Unit/Handler (internal/trader/handler_test.go)

| ID | Case | Expected |
|----|------|----------|
| SRCH-EMPTY-01 | TestHandler_Search_EmptyRowsIsArray: mock service returns Rows nil | HTTP 200, data is JSON array [], meta page/limit/has_more present |

#### Integration (internal/trader/repository_integration_test.go)

| ID | Case | Expected |
|----|------|----------|
| SRCH-EMPTY-02 | TestRepo_SearchRaw_EmptyRowsNonNil: searchRaw with roi_min=999999 | len==0 && rows != nil |

#### E2E (e2e_trader_test.go, //go:build e2e)

| ID | Case | Expected |
|----|------|----------|
| SRCH-EMPTY-03 | TestE2E_Search_ZeroResultsEmptyArray: POST /v1/traders/search roi_min 999999 | 200, data is [], meta.total 0 |

### 19.29 Event-driven position push (contract v2.3)

#### Unit (internal/trader/watcher_position_test.go)
| ID | Case | Expected |
|----|------|----------|
| POS-WS-01 | TestWatcher_PositionRefresh_Debounce | provider called once after 2s for burst |
| POS-WS-02 | TestWatcher_PositionRefresh_GateFullSkip | dropped counter, no emit |
| POS-WS-03 | TestWatcher_PositionRefresh_ErrorKeepsLast | no emit, last retained |
| POS-WS-04 | TestWatcher_PositionUpdated_BootstrapFullSnapshot | full DTO on bootstrap |
| POS-WS-05 | TestWatcher_Teardown_StopsPositionTimer | no refresh after teardown |
| POS-WS-07 | TestWatcher_Bootstrap_ProviderErrorSkipsEmptyPositions | provider error at bootstrap emits no `wallet.bootstrap.positions` (never a fabricated empty `ready`) |

#### Unit (internal/trader/positions_tpsl_test.go)
| ID | Case | Expected |
|----|------|----------|
| POS-WS-06 | TestBuildLivePositionsSnapshot_AttachesTPSL | TP/SL attached |

#### E2E (e2e_trader_test.go, //go:build e2e)
| ID | Case | Expected |
|----|------|----------|
| POS-WS-07 | TestE2E_Positions_WS_Push | client receives full snapshot after OnFill |

### 19.30 Overview performance (contract v2.4)

Endpoint: GET /v1/traders/overview (summary + buckets, no series) and GET /v1/traders/overview/series. Fixed view: 30D, realized_pnl, 30 series days; only `venue` is accepted. Legacy `period`/`pnl_metric`/`series_days` params are ignored.

#### Handler
| ID | Case | Expected |
|----|------|----------|
| OV24-H-01 | TestHandler_Overview_Shape | 200, buckets with empty series |
| OV24-H-02 | TestHandler_OverviewSeries_Shape | 200, pnl_series/account_series/series_wallets |
| OV24-H-03 | TestHandler_Overview_ETag | ETag + Cache-Control headers |

#### Service
| ID | Case | Expected |
|----|------|----------|
| OV24-S-01 | TestOverview_SWRCache | stale-while-revalidate returns stale + refresh |
| OV24-S-02 | TestOverview_Singleflight | concurrent calls single-flight |
| OV24-S-03 | TestOverview_Warm | warm populates the single venue key |

#### E2E
| ID | Case | Expected |
|----|------|----------|
| OV24-E-01 | TestE2E_Overview_Shape | /overview shape without series |

### 19.31 Overview snapshots (contract v2.5)
Table: trader_overview_snapshots (venue_id, period, pnl_metric, computed_at, payload JSONB), PK 3 cols. Only the fixed row (period=30D, pnl_metric=realized_pnl) is written; migration 000049 prunes the rest.

#### Repository
| ID | Case | Expected |
|----|------|----------|
| OV25-R-01 | TestRepo_OverviewSnapshot_Roundtrip | upsert + get round-trip |
| OV25-R-02 | TestRepo_OverviewSnapshot_Stale | stale detection |

#### Service
| ID | Case | Expected |
|----|------|----------|
| OV25-S-01 | TestOverview_SnapshotHit | L2 snapshot hit returns payload |
| OV25-S-02 | TestOverview_SnapshotStale_FallbackLive | stale snapshot falls back to live |
| OV25-S-03 | TestOverview_LiveCompute_UpsertsSnapshot | live compute upserts snapshot |

#### Handler
| ID | Case | Expected |
|----|------|----------|
| OV25-H-01 | existing overview handler tests | shape unchanged |

#### E2E
| ID | Case | Expected |
|----|------|----------|
| OV25-E-01 | TestE2E_TraderOverview | overview shape unchanged |
| OV25-E-02 | TestE2E_TraderOverview | legacy period/pnl_metric/series_days params ignored (200) |

### 19.32 Precomputed read model for bucket detail (contract v2.6)

#### Repository
| ID | Case | Expected |
|----|------|----------|
| BRM-R-01 | TestRepo_BucketReadModel_Roundtrip | upsert + get round-trip |
| BRM-R-02 | TestBucketProjector_Idempotent | projector idempotent |
| BRM-R-03 | TestBucketProjector_StaleFallback | staleness fallback |

#### Service
| ID | Case | Expected |
|----|------|----------|
| BRM-S-01 | TestBucketDetail_ReadModelHit | read model hit returns payload |
| BRM-S-02 | TestBucketDetail_StaleFallback | stale read model falls back to live |

#### E2E
| ID | Case | Expected |
|----|------|----------|
| BRM-E-01 | TestE2E_BucketDetail | bucket detail shape unchanged |

### 19.33 Wallet detail read model (contract v3.0)

#### Handler
| ID | Case | Expected |
|----|------|----------|
| WDR-H-01 | TestHandler_Detail_SyncedReadModel | default sync read model, metrics_source synced |
| WDR-H-02 | TestHandler_Detail_LiveOptIn | ?live=1 returns metrics_source live |
| WDR-H-03 | TestHandler_Performance_SyncedSeries | synced series shape |
| WDR-H-04 | TestHandler_ETag | ETag + Cache-Control headers |

#### WebSocket
| ID | Case | Expected |
|----|------|----------|
| WDR-W-01 | TestWS_SubscribeChannels | channel subscription filtering |
| WDR-W-02 | TestWS_BootstrapPerChannel | bootstrap per channel |
| WDR-W-03 | TestWS_BackpressureDropped | wallet.dropped on backpressure |
| WDR-W-04 | TestWS_ReconnectRebootstrap | rebootstrap on reconnect |

#### E2E
| ID | Case | Expected |
|----|------|----------|
| WDR-E-01 | TestE2E_WalletDetail_SyncedShape | shape unchanged, metrics_source present |

## 19.33 Market Detail (contract v3.1)

### Handler
| ID | Case | Expected |
|----|------|----------|
| MD-H-01 | TestHandler_MarketDetail_Shape | header/snapshot/coverage shape |
| MD-H-02 | TestHandler_MarketWallets_Filters | filters forwarded |
| MD-H-03 | TestHandler_MarketTrades_Shape | trades shape |
| MD-H-04 | TestHandler_AdminMarketCRUD | admin CRUD |

### Integration
| ID | Case | Expected |
|----|------|----------|
| MD-R-01 | TestRepo_MarketDetail_Header | header OI |
| MD-R-02 | TestRepo_MarketWallets_Aggregate | aggregate |
| MD-R-03 | TestRepo_MarketTrades_Pagination | pagination |

### E2E
| ID | Case | Expected |
|----|------|----------|
| MD-E-01 | TestE2E_MarketDetail_Shape | shape |

### Market Detail performance — pre-aggregated daily rollup (contract v1.0)

Migration `000051_market_daily_stats` adds `trader_market_daily_stats` (grain
`(venue_id, market, wallet_address, stat_date)`), its market/date indexes, and
`idx_trader_positions_venue_coin`; backfill is idempotent.

#### Unit
| ID | Case | Input | Expected |
|----|------|-------|----------|
| MDP-U-01 | TestMarketWalletsCacheKey_MillisNormalized | from/to differing only in time-of-day/millis | identical cache key; normalizeUTCDate → UTC midnight |
| MDP-U-02 | TestMarketWalletsCacheKey_FilterSensitivity | differing win/trades/last/groups/sort/page | distinct keys; equal values (new pointers) equal keys |
| MDP-U-03 | TestMarketWallets_Validation | empty market / bad sort/dir / win out of range / negative trades | INVALID_FILTER before repo access |

#### Integration
| ID | Case | Expected |
|----|------|----------|
| MDP-I-01 | TestRepo_MarketDailyRollup_Maintenance | ReplaceTradesForDay updates rows; stale markets of the day removed; empty recompute clears day |
| MDP-I-02 | TestRepo_GetMarketWallets_ParityWithRawTrades | aggregates match raw `trader_trades` reference over same inclusive UTC days; exact `last_trade_after` (>=) |
| MDP-I-03 | TestRepo_GetMarketSnapshot_Unchanged | snapshot sums/counts/ratio/synced_at unchanged with new positions index |
| MDP-I-04 | TestRetention_TraderMarketDaily | rollup rows older than max age pruned; recent kept |
| MDP-I-05 | TestRepo_GetMarketWallets_PaginationTotal | page 1 (2 rows, total 3), page 2 (1 row, total 3), page 3 offset-past-end (0 rows, total 3) |
| MDP-M-01 | TestMigrate_000051_MarketDailyStatsUpDown | up creates table + 3 indexes (+backfill); down drops them; re-up restores |


### 19.34 i18n (contract v3.3)

BE localize error messages per Accept-Language (Method B). See plans/wallet-tabs/contract-v3.3.md.

# Wallet Groups analytics handlers (v1.0)

| ID | Case | Input | Expected |
|----|------|-------|----------|
| H-TG-23 | GET /v1/trader-groups/{id}/stats period validation | `?period=7D` / `?period=bogus` | 200 for valid period; 400 `INVALID_PERIOD` for invalid |
| H-TG-24 | GET /v1/trader-groups/{id}/positions | owned group id | 200 with aggregated positions payload |
| H-TG-25 | GET /v1/trader-groups/{id}/performance period validation | `?period=30D` / `?period=bogus` | 200 for valid period; 400 `INVALID_PERIOD` for invalid |
| H-TG-26 | POST /v1/trader-groups/compare group count bounds | 2..10 ids / 1 id / 11 ids / malformed body | 200 for 2..10; `COMPARE_TOO_FEW` for 1; `COMPARE_TOO_MANY` for >10; 400 for bad body |


## Wallet Groups v1.1 (internal/tradergroup/)

### Unit (calc)
| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| TG-C-01 | WinRate | no trades | nil |
| TG-C-02 | WinRate | wins=3 losses=1 | 0.75 |
| TG-C-03 | ProfitFactor | no losses | nil |
| TG-C-04 | ProfitFactor | trade_count<10 | nil |
| TG-C-05 | ProfitFactor | gp=10 gl=-5 | 2.0 |
| TG-C-06 | MaxDrawdownPct | peak-to-trough | correct |

### Handler
| Case | Endpoint | Scenario | Expected |
|------|----------|----------|----------|
| TG-H-EXP-01 | GET /exposure | happy path | 200 |
| TG-H-EXP-02 | GET /exposure | auth/404/403 | correct status |

### Integration
| Case | Scenario | Expected |
|------|----------|----------|
| TG-I-01 | GroupStats freshness + win/loss counts | populated |
| TG-I-02 | Positions wallet liquidation fields | populated |

## Realtime Alert Delivery (Phase 3, contract v1.1)

### Unit
- RT-U1 SubscriptionBudget total calculation.
- RT-U2 SubscriptionBudget validation near 1000.
- RT-U3 FillKey includes venue/wallet/coin/tid/time.
- RT-U4 SelectPriorityWallets tier + tie-break.
- RT-U5 Coalescer no drop on bucket expiry.
- RT-U6 `userFills` with `isSnapshot=true` emits no fill to sinks; live frame still emits (userfills_snapshots_ignored counter increments).
- RT-U7 `orderUpdates` snapshot rows are filtered before notifier dispatch; live order updates still emit.
- RT-U8 Matcher start performs no historical REST query and enables the tracker when constructed (no feature flag).
- RT-U9 Live hinted fill batch dispatches exactly the hinted fill once; no cursor read/write.
- RT-U10 Realtime config validation always runs with no fill-notify flag; invalid P>=10 or N+2P>=1000 fails startup.
- RT-U11 Close duration is enriched from watcher fill history; public matcher records enriched fills into the snapshot without emitting duplicate events.

### Handler
- RT-H1 GET /v1/admin/realtime/status returns 200 for admin and no gap counter fields.

### Integration
- RT-I1 Migration 000047 up/down drops and recreates `notify_fill_cursor`.
- RT-I2 Follow after matcher start: only fills observed after the follow produce outbox rows.
- RT-I3 Restart with existing follow: no outbox rows for fills that happened while the process was down.
- RT-I4 `userFills` snapshot on subscribe/reconnect produces no outbox rows.

## Phase 4 Metric Correctness

### Unit
- P4-U1 recalcAll continues through period errors and returns joined error.
- P4-U2 ProfitFactor requires >=10 trades and >=1 loss (trader and tradergroup).
- P4-U3 WinRatePct/FallbackROIPct boundary values.
- P4-U4 TWRChain cash-flow-adjusted equality (group list vs detail).
- P4-U5 Orphan cycle documented current behavior (TestReconstruct_OrphanCycle_CurrentBehavior).
- P4-U6 Shadow compare incremental vs full reconstruction (TestShadowCompare_FullVsIncremental).

### Integration
- P4-I1 PeriodMetrics pnl_source/roi_source roundtrip.
- P4-I2 GroupStats ROI coverage and WindowDays.
- P4-I3 Group list/detail consistency with cash flows.

## Global Search (internal/search/)

Endpoint: `GET /v1/search/suggest?q=&limit=` — public, optional JWT, no auth behavior difference.

### Unit
| ID | Case | Input | Expected |
|----|------|-------|----------|
| GS-U-01 | Normalize | `"  SMart   Money  "` | Raw trimmed; Lower lowercased; Compact collapsed |
| GS-U-02 | Normalize full address | `0x` + 40 hex | `IsFullAddress=true`, Address normalized |
| GS-U-03 | Normalize hex query | `DEADBEEF` | Address `0xdeadbeef` |
| GS-U-04 | Normalize existing prefix | `0xABC` | Address `0xabc` |
| GS-U-05 | Query length boundaries | 1/2/100/101 chars | TooShort only for 1; TooLong only for 101 |
| GS-U-06 | ParseLimit | empty/abc/-3/0/1/10/11 | 5/5/1/1/1/10/10 |
| GS-U-07 | Empty response serialization | short query | `wallets` and `markets` are `[]`, never `null` |
| GS-U-08 | Wallet dedupe | same address on two venues | one result, highest score, venues aggregated |
| GS-U-09 | Wallet venue ordering | binance + hyperliquid tie | hyperliquid primary/first |
| GS-U-10 | Market dedupe | same `(venue, market)` twice | watched OR-merged, highest score kept |
| GS-U-11 | Market ordering | same score | watched first, then hyperliquid |
| GS-U-12 | Match mapping | tier-1/fuzzy score bands | wallet and market match enum correct |

### Handler
| ID | Case | Input | Expected |
|----|------|-------|----------|
| GS-H-01 | Default limit | `?q=btc` | 200; service receives limit 5 |
| GS-H-02 | Clamped limit | `?q=btc&limit=99` | 200; limit clamped to 10 |
| GS-H-03 | Invalid limit | `?q=btc&limit=abc` | 200; limit falls back to 5 |
| GS-H-04 | Zero limit | `?q=btc&limit=0` | 200; clamped to 1 |
| GS-H-05 | Short query | `?q=b` | 200 with empty arrays; repository not called |
| GS-H-06 | Oversized query | 101-char `q` | 400 `COMMON-902` |
| GS-H-07 | Service error | repository failure | 500 `COMMON-999` |
| GS-H-08 | Rate limit | 301 requests in 1 minute | first 300 pass; 301st 429 `RATE_LIMITED` + `Retry-After` |

### Integration (build tag `integration`)
| ID | Case | Expected |
|----|------|----------|
| GS-I-01 | Wallet exact/prefix/display tier-1 | scores 1000/900/800/700; rows returned |
| GS-I-02 | Wallet pg_trgm fuzzy fallback | misspelled display name matches |
| GS-I-03 | Disabled venue wallet exclusion | no wallet rows from disabled venue |
| GS-I-04 | Market exact/prefix/base tier-1 | scores 1000/850/950; rows returned |
| GS-I-05 | Market pg_trgm fuzzy fallback | misspelled symbol matches |
| GS-I-06 | Watched-market union + dedupe | duplicate `(venue, market)` becomes one watched result |
| GS-I-07 | Disabled venue market exclusion | no market rows from disabled venue |
| GS-I-08 | Wallet venue dedupe through service | one wallet, both venue badges |

### 19.33 Trader alias unification (contract v1.0)

Single user alias = trader_follows.alias; trader_group_members.alias dropped. Group Telegram alerts include the group name; non-group notifications unchanged.

#### Unit/Handler
| ID | Case | Expected |
|----|------|----------|
| ALIAS-H-01 | TestHandler_UpdateMembers | note-only payload; no alias in ValidatedMemberUpdate |
| ALIAS-H-02 | TestHandler_BucketWallets_PassesUserAndExposesAliasStatus | user_id forwarded; alias/data_status in response |

#### Integration
| ID | Case | Expected |
|----|------|----------|
| ALIAS-R-01 | Group lifecycle/add/update | no alias column in reads/writes; note round-trips |
| ALIAS-R-02 | FollowAliases | maps lowercased address to follow alias for the caller only |
| ALIAS-R-03 | Bucket read model | data_status round-trips; null when absent |

#### E2E
| ID | Case | Expected |
|----|------|----------|
| ALIAS-E-01 | Bucket wallets | alias returned for authenticated caller; null anonymous |
| ALIAS-E-02 | Group alerts | Telegram body prefixes group name; wallet label uses follow alias |

## Follow ? Group Unification & Notification Preferences (contract v1.0)

Migration `000052_notification_preferences`; follows always create a group membership in the same transaction; registration seeds `Main`; last-group delete is rejected; per-user category toggles gate Telegram outbox enqueue; new `liquidation_warning`, `deposit`, `withdrawal` intents.

### Unit

| ID | Target | Input | Expected |
|----|--------|-------|----------|
| FGN-U-01 | `resolveFollowGroup` default | No groups | Creates `Main`, returns its id |
| FGN-U-02 | `resolveFollowGroup` explicit foreign/missing | Foreign / random uuid | GROUP-003 / GROUP-001; no follow written |
| FGN-U-03 | `PreferenceCategory` | order/fill, liquidation, deposit/withdrawal kinds | `order_algo_fills`, `liquidation_warnings`, `deposits_withdrawals`; unknown empty |
| FGN-U-04 | `NotificationPreferences.Enabled` | all true / zero / unknown category | all enabled / all disabled / unknown ungated |
| FGN-U-05 | `MapWalletEvents` liquidation candidate | PositionSnapshotDTO with mark/liquidation | One intent per position; distance = \|mark-liq\|/\|mark\|*100; dedup `user:<id>:liq:<coin>:<side>` |
| FGN-U-06 | `MapWalletEvents` transfer | is_deposit true/false/nil | `deposit` / `withdrawal` / no intent; dedup `user:<id>:transfer:<hash>` |
| FGN-U-07 | `Dispatcher.admitLiquidation` hysteresis | 4.0 ? 4.5 ? 6.0 ? 10.5 ? 4.0 | Emit once; deadband silent; re-arm at >10; second approach emits with `:g1` suffix |
| FGN-U-08 | Delete last group | Mock store returns GROUP-004 | Handler maps to 409 GROUP-004 |

### Handler

| ID | Endpoint | Scenario | Expected |
|----|----------|----------|----------|
| FGN-H-01 | GET /v1/notification-preferences | First access / authenticated | 200; all three toggles true + `updated_at` |
| FGN-H-02 | PATCH /v1/notification-preferences | Partial `{liquidation_warnings:false}` | 200; only that field changes |
| FGN-H-03 | PATCH /v1/notification-preferences | `{}` / non-boolean / anonymous | 400 / 400 / 403 |
| FGN-H-04 | POST /v1/trader-follows | `group_id` present / absent | Store receives uuid / zero |
| FGN-H-05 | PUT /v1/trader-follows/{venue}/{address} | Body group_id + notify / empty body | Forwarded / zero group, no error |
| FGN-H-06 | DELETE /v1/trader-groups/{id} | Last group (store returns GROUP-004) | 409 GROUP-004 |

### Integration (`//go:build integration`)

| ID | Function | Scenario | Expected |
|----|----------|----------|----------|
| FGN-I-01 | Migration 000052 up/down | Apply, roll back, re-apply | Table created, dropped, restored |
| FGN-I-02 | Follow lazy-ensure | User without groups follows | `Main` created; membership row exists; re-follow skipped but membership kept |
| FGN-I-03 | Follow group ownership | Foreign / random group id | GROUP-003 / GROUP-001; transaction rolls back (no follow) |
| FGN-I-04 | Preferences upsert | Get defaults then partial patch; patch absent row | Defaults all true; only patched field changes; absent row upserts with defaults |
| FGN-I-05 | EnsureDefaultGroup | Register seed called twice | Exactly one `Main` group per user |
| FGN-I-06 | Dispatcher preference gate | deposits_withdrawals off then on | No outbox row while off; one row when on |
| FGN-I-07 | Delete last group | Two groups ? delete one ? delete last | First succeeds; last returns GROUP-004 |

### E2E (`//go:build e2e`)

| ID | Flow | Steps | Expected |
|----|------|-------|----------|
| FGN-E-01 | Register ? follow with group | register ? list groups (`Main`) ? follow with `group_id` ? group members | Follow + membership atomic; default group present |
| FGN-E-02 | Toggle preference gates delivery | register ? connect telegram ? PATCH toggle off ? dispatch category ? toggle on | No outbox while off; outbox when on |

## Following ? Group Members Unification (contract v1.0, `plans/following-into-members/contract.md`)

Migration `000055_follow_group_members`; membership and follow are unified in both directions: adding a member follows it, removing from the last group unfollows, and global unfollow detaches the wallet from all groups.

### Unit

| ID | Target | Input | Expected |
|----|--------|-------|----------|
| FGM-U-01 | AddMembers follow upsert | New member | Follow created with `notify_enabled=true`; existing follow untouched |
| FGM-U-02 | RemoveMembers last group | Remove only membership | Follow deleted |
| FGM-U-03 | RemoveMembers multi-group | Wallet still in another group | Follow kept |

### Handler

| ID | Endpoint | Scenario | Expected |
|----|----------|----------|----------|
| FGM-H-01 | GET /v1/trader-groups/{id}/members | Members list | Rows include `notify_enabled` |
| FGM-H-02 | DELETE /v1/trader-follows | Unfollow | 200 `{unfollowed}`; memberships removed |
| FGM-H-03 | DELETE /v1/trader-follows/{venue}/{address} | Unfollow one | 200 `{unfollowed}`; memberships removed |

### Integration (`//go:build integration`)

| ID | Function | Scenario | Expected |
|----|----------|----------|----------|
| FGM-I-01 | Migration 000055 | Membership without follow, then up | Follow backfilled (notify true); idempotent re-run keeps one |
| FGM-I-02 | MembershipFollowUnification | Add to A and B ? remove A ? remove B | Follow created; kept after A; deleted after B; members expose notify |
| FGM-I-03 | Unfollow removes memberships | Follow + second group ? unfollow | Follow and two memberships gone; two removal events |
| FGM-I-04 | Telegram signal delivery (`TargetsForWallet`) | membership+follow; group+follow; follow off/group on; both off | 1 outbox row; 1 row (per-user dedup); 0 rows (member muted); 0 rows; muted member absent from `WatchedWallets`; no stale `m.alias` error |

## Data Consistency & Total Account Value (contract v1.0, `plans/data-consistency/contract.md`)

Migration `000056_equity_perp_split`; period metrics are canonical from the synced DB on every surface; perps and combined equity are stored separately; wallet header total = perp + spot available; hot sync cadence 30m. Scheduler base tick is 1m; hot/cold cadence is gated by runtime admin settings (`trader_sync_hot_interval_seconds`, `trader_portfolio_interval_seconds`, `trader_portfolio_cold_interval_seconds` via `PATCH /v1/admin/settings`), not env.

### Unit

| ID | Target | Input | Expected |
|----|--------|-------|----------|
| DC-U-01 | Spot USD valuation | USDC + token with mid / token without mid | `value_usd`; `total_usd`/`available_usd`; null for missing mid |
| DC-U-02 | Total account value | perp + spot available / spot-only / perp-only | sum / spot available / perp value |
| DC-U-03 | Perps performance mode | equity rows with perp + base columns | perps uses perp columns; combined uses base |
| DC-U-04 | `walletDue` hot gate | hot wallet synced 5m ago, default 30m; then 1m gate; pending wallet; cold wallet synced 5m ago | false; true; true; false |
| DC-U-05 | `SyncService.SetIntervals` | defaults; set 5m/10m/24h; then zeros | 30m/30m/72h; applied; zeros keep current |

### Integration (`//go:build integration`)

| ID | Function | Scenario | Expected |
|----|----------|----------|----------|
| DC-I-01 | Migration 000056 | up → down → up | perp columns present / removed / restored |
| DC-I-02 | `Performance(sync=true)` perps vs combined | equity rows with perp columns; intraday samples | 30D and 24H series differ by mode |
| DC-I-03 | Sync equity | portfolio base + perp windows | `end_equity_perp` / `account_value_perp` populated |
| DC-I-04 | Group/overview equity | equity rows | perp columns used with base fallback |

### FE

| ID | Target | Expected |
|----|--------|----------|
| DC-F-01 | Wallet header | total account value + Perp/Spot breakdown + Synced badge |
| DC-F-02 | Balances tab | per-token USD value + spot total/available |
| DC-F-03 | Detail/performance fetch | `sync=1`; refetch 60s; no live fills for period metrics |

## Sync Batch & Priority Retry (contract v1.0, `plans/sync-batch-priority/contract.md`)

Migration `000057_sync_batch_indexes` (indexes only). Each scheduler tick runs at
most `trader_sync_batch_size` wallets (default 100, admin-tunable, no env).
Candidates are ordered by follows/groups due, oldest data vintage, errors before
pending/ready, then scheduling timestamp. Error retries use 0–30% jitter; 10
consecutive 429s abort the batch; `onSyncComplete` is throttled to 5m.

### Unit

| ID | Target | Input | Expected |
|----|--------|-------|----------|
| SB-U-01 | `SyncService.SetBatchSize` | default; 50; 0; 9999 | 100; 50; clamp 10; clamp 500 |
| SB-U-02 | `selectDueBatch` | hot/cold/error/pending items, limit 2 | only due, capped, input order preserved |
| SB-U-03 | `retryJitter` | same address/retry twice; base 10m | deterministic, `[0, 0.3*base]` |
| SB-U-04 | `fanOutAbort` | 20 items, workers 1, threshold 3, all 429 | aborted, `failed >= 3 && failed < 20` |
| SB-U-05 | `shouldFireSyncComplete` | t0; t0+1m; t0+5m | true; false; true |
| SB-U-06 | `walletDue` | error inside/after backoff+jitter | false/true |

### Integration (`//go:build integration`)

| ID | Case | Expected |
|----|------|----------|
| SB-I-01 | `ListSyncBatch` priority | interest due → NULL vintage error → older ready → fresh |
| SB-I-02 | Batch cap | 12 due, batch 10 → 10 + 2 + 0; no wallet repeats before hot gate |
| SB-I-03 | Early abort | 10 wallets, all 429, threshold 3 → stops with <10 attempts |
| SB-I-04 | Cooling-down skip | `TestSync_BackoffAndRetry` still skips cooling wallets |
| SB-I-05 | Existing pool/cold tests | `TestSync_PoolEndToEnd`, `TestSync_ColdTierSkip` green |
| SB-I-06 | Migration 000057 | indexes exist after up, dropped after down, restored on re-up |

### Admin handler/service

| ID | Case | Expected |
|----|------|----------|
| SB-H-01 | GET admin settings | includes `trader_sync_batch_size` (default 100) |
| SB-H-02 | PATCH batch 250 | 200, persisted, `onUpdate` applies runtime |
| SB-H-03 | PATCH batch 9 / 501 | 400 validation |
| SB-H-04 | restart | seeded default 100 only when key absent; DB value wins |

### Acceptance

- Logs: `candidates=400 selected=100 done=... aborted=false`.
- Follows/groups wallets are selected before backlog when due; errored wallet
  with old `last_fills_sync_at` returns before fresh ready wallets.
- 429 streak stops the batch early; bucket projector refresh ≤ once/5m.
- PATCH `trader_sync_batch_size` changes the next tick without restart.

## HL Rate Budget & Data Reuse (contract v1.0, `plans/hl-rate-budget/contract.md`)

BE only; no wire/DTO/migration changes. `sync=1` / `search` remain DB-only; `live=1`
stays the explicit interactive opt-in. W5 note: `ALL` still aggregates 365d over
`trader_daily_stats`; non-hot first passes may only fetch 90d, so their `ALL`
history can be shorter (no `is_partial` change in v1).

### Unit

| ID | Target | Scenario | Expected |
|----|--------|----------|----------|
| HRB-U-01 | `Budget.Acquire` | 60 weight/min shared burst, then over-cap | Exactly 60 admitted; refill at 1 token/s; cap respected |
| HRB-U-02 | `Budget.Acquire` | Reserve 60 of 120 | Background drains shared only; interactive drains reserve first |
| HRB-U-03 | `ParseRetryAfter` | `5`, HTTP-date, garbage, `-3`, empty | 5s, delta, 0, 0, 0 |
| HRB-U-04 | `Budget.Report429` | Retry-After 5s then Acquire | First wait >= 5s; global pause deadline set |
| HRB-U-05 | `Client` | 429 without budget | Error surfaced; no budget pause; legacy pacer path |
| HRB-U-06 | `getPortfolio` | Two reads + ALL/series/1D paths | One portfolio fetch; one `portfolio\|venue\|wallet` entry |
| HRB-U-07 | `getPortfolio` | Entry past TTL, within 5m | Stale served immediately; exactly one async refresh |
| HRB-U-08 | `getPortfolio` | Entry older than max-stale | Synchronous refetch (single-flight) |
| HRB-U-09 | `getPortfolio` | Fetch error with retained entry | Stale data + original fetchedAt + error |
| HRB-U-10 | `getPortfolio` | 5 concurrent misses | One upstream call (single-flight) |
| HRB-U-11 | `evictWalletCachesIfNeeded` | 6 portfolio keys, cap 3 | Oldest dropped; non-wallet keys untouched |
| HRB-U-12 | `lookbackForTier` | Hot / cold / missing `last_trade_at` | Hot 365d; cold and missing 90d |
| HRB-U-13 | `SyncOptions.withDefaults` | Zero options | Hot portfolio 24h, cold 72h, lookbacks 365d/90d |
| HRB-U-14 | `OnUserFillsSnapshot` | 250 fills, repeated snapshot | Buffer capped at 200, deduped, newest first |
| HRB-U-15 | `WatcherManager.WithUserSubCap` | Cap 1, 2 normal + 1 priority wallet | Only first normal + priority subscribe; refcount releases |
| HRB-U-16 | `bootstrapValue` | Repeated subscribe/teardown | Fills/orders/funding fetched once per TTL |
| HRB-U-17 | UserStream snapshot | Snapshot frame with capable sink | `OnUserFillsSnapshot` called; ignored counter unchanged |
| HRB-U-18 | Config loader | Defaults and invalid/out-of-range values | Contract �4 defaults; invalid falls back with warning; reserve <= total |

### Handler

| ID | Endpoint | Scenario | Expected |
|----|----------|----------|----------|
| HRB-H-01 | POST `/v1/traders/search` | DB-backed batch read | 200; 0 upstream HL calls |
| HRB-H-02 | GET `/v1/traders/:wallet?sync=1` | DB-backed detail | 200; 0 HL calls; `metrics_source=synced` |
| HRB-H-03 | GET `/v1/traders/:wallet/performance?sync=1` | DB-backed performance | 200; 0 HL calls; shape unchanged |
| HRB-H-04 | GET `/v1/traders/:wallet` | Live fetch error, fresh DB row | 200; `metrics_source=synced`, `data_status=error`, non-null `as_of` |

### Integration (`//go:build integration`)

| ID | Case | Expected |
|----|------|----------|
| HRB-I-01 | Batch conformance with counting fake HL | Search + detail sync + performance sync => 0 calls |
| HRB-I-02 | Live failure + no live cache + fresh DB vintage | Detail/Performance DB fallback (`synced`, error, DB as_of) |
| HRB-I-03 | Live failure + DB vintage older than `HL_DB_FALLBACK_MAX_AGE` | No fallback (live error shape preserved) |
| HRB-I-04 | `syncEquity` success warms `portfolio\|venue\|wallet` | Immediate live read => 0 portfolio calls; published entry wins |
| HRB-I-05 | 429 injection with Retry-After | Fake HL records global pause; no hot loop |
| HRB-I-06 | WS bootstrap over cap | Over-cap wallet still serves REST bootstrap snapshot |

### E2E

| ID | Flow | Expected |
|----|------|----------|
| HRB-E-01 | Wallet detail `sync=1` SSR path | Header + metrics render unchanged (no wire change) |
| HRB-E-02 | Wallet detail live path with HL error | Stale/DB fallback renders header + non-null `as_of`, `data_status=error` |
| HRB-E-03 | Repeated profile views within TTL | Repeat tab switches reuse cached portfolio/bootstrap (no visible change) |

Swagger: no endpoint/DTO changes in v1.0, so no `swag init` output is expected; the
swagger sync test remains the guard.

---

## 20. Copy Trade (Paper) (`internal/copytrade/`)

Feature contract: `plans/copy-trade/contract.md` v1.0. Paper-only, L3.
Migration `000058_copy_trade` (contract labels it 000057 but that slot is already
`000057_sync_batch_indexes`).

### 20.1 Unit

| Case | Function | Input | Expected |
|------|----------|-------|----------|
| CT-U-01 | MapAction | open/close � BUY/SELL | open BUY?LONG, open SELL?SHORT, close SELL?reduce LONG, close BUY?reduce SHORT |
| CT-U-02 | NormalizeDir | "Open Long", "close", "deposit" | open, close, not-ok |
| CT-U-03 | TargetNotional | FIXED / PCT_EQUITY / RATIO | sizing_value / pct�equity / ratio�traderNotional |
| CT-U-04 | TargetNotional cap | max_notional_usd > 0 and 0 | min(target, cap); 0 = no cap |
| CT-U-05 | Margin/Qty | notional/leverage; notional/price | correct; zero price ? 0 |
| CT-U-06 | UnrealizedPnL | long/short mark up/down | signed correctly |
| CT-U-07 | LiquidationPrice | LONG/SHORT, entry*(1�1/lev+mmr) | mirrored; lev 0 ? 0 |
| CT-U-08 | Fee/RealizedPnL | notional�feeRate; reduce net of fee | correct |
| CT-U-09 | Equity/FreeMargin | cash + Supnl - Smargin | correct; closed excluded |
| CT-U-10 | DecideHedge open | hedge off opposite / hedge on / same-side add | skip `opposite_position_open` / allow / add |
| CT-U-11 | DecideHedge reduce | cap at size / partial / no position | capped / partial / skip `no_matching_position` |
| CT-U-12 | CallbackData HMAC | sign?parse?verify; tamper | roundtrip; =64 bytes; tamper fails |
| CT-U-13 | Validate | account/config request bounds | �9 rules enforced |

### 20.2 Handler

| Case | Endpoint | Scenario | Expected |
|------|----------|----------|----------|
| CT-H-01 | POST /v1/copy/accounts | valid | 201 summary |
| CT-H-02 | POST /v1/copy/accounts | invalid body / validation | 400 |
| CT-H-03 | GET /v1/copy/accounts | page/page_size | 200 `{accounts}` + meta |
| CT-H-04 | GET /v1/copy/accounts/:id | not owner | 403 |
| CT-H-05 | GET /v1/copy/accounts/:id | bad id | 400 |
| CT-H-06 | POST /v1/copy/configs | duplicate trader | 409 |
| CT-H-07 | DELETE /v1/copy/configs/:id | valid | 200 `{removed:true}` |
| CT-H-08 | POST /v1/copy/signals/:id/execute | valid | 200 CopySignal |
| CT-H-09 | GET /v1/copy/signals | bad account_id | 400 |
| CT-H-10 | POST /v1/copy/telegram/callback | bad token | 403 |
| CT-H-11 | POST /v1/copy/telegram/callback | valid | 200 `{ok:true}` |
| CT-H-12 | any copy route | no JWT | 403 |
| CT-H-13 | any copy route | flag off | 404 (routes not mounted) |

### 20.3 Integration (`//go:build integration`)

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| CT-I-01 | CreateSignalIfAbsent | same (config_id, source_tid, coin) twice | second no-op (dedup) |
| CT-I-02 | ExecuteSignal | 8 concurrent execute of one PENDING | exactly one paper_fill; status EXECUTED; cash moved once |
| CT-I-03 | Service.ResetAccount | epoch-1 account reset | V2: current_epoch=2, paper_account_resets 1->2, history epoch 1 ended + epoch 2 current, open positions closed |
| CT-I-04 | CreateConfig | duplicate (user,venue,wallet) | conflict |
| CT-I-05 | Migration 000058 | down then up in a rolled-back tx | 5 tables dropped then recreated |

### 20.4 E2E (deferred to QA conformance)

Followed fill ? auto copy position; Telegram callback executes manual copy;
insufficient margin ? SKIPPED; reset restores balance.

### 20.5 Copy-trade feature flag (admin API, 2026-12-10)

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| CT-FLAG-01 | appsettings.CopyTradeEnabled | no row / invalid value | default false, cache primed |
| CT-FLAG-02 | appsettings.SetCopyTradeEnabled | admin PATCH copy_trade_enabled=true | persisted "true", cache updated |
| CT-FLAG-03 | GET /v1/public/features | flag on/off | `{copy_trade_enabled: bool}` without auth |
| CT-FLAG-04 | PATCH /v1/admin/settings | copy_trade_enabled | 200 AdminSettings with new value |
| CT-FLAG-05 | copytrade.Handler | flag off then on without restart | 404 COMMON-909 then 200 |
| CT-FLAG-06 | copytrade.Service.ExecuteByCallback | flag off | COMMON-909, no execution |

### 20.6 Copy-trade follow/config fixes (2026-12-10)

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| CT-CFG-01 | Repository.CreateConfig | wallet not followed | COPY-001 (422) |
| CT-CFG-02 | Repository.UpdateConfig | move to own second account | paper_account_id updated |
| CT-CFG-03 | Repository.UpdateConfig | move to another user's account | AUTH-005 forbidden |
| CT-CFG-04 | Repository.UpdateConfig | missing target account | COMMON-903 |
| CT-CFG-05 | Service.UpdateConfig | PATCH paper_account_id | merged and persisted |

### 20.7 Copy-trade v2 engine (2026-12-11)

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| CT-V2-U-01 | CheckEntryGuard | strict LONG/SHORT equal/worse; off | pass at equal; `PRICE_WORSE_THAN_TRADER` when worse; off always passes |
| CT-V2-U-02 | OpenFillPrice / CloseFillPrice | strict, guard off, close | trader VWAP; mark ��5 bps adverse |
| CT-V2-U-03 | PlanProportionalClose | ratio, full close, dust, missing baseline, step | proportional, full, DUST_BELOW_STEP, NO_POSITION_BASELINE, floor |
| CT-V2-U-04 | groupFlushDeadline | tail, extension, max wait, late fill | debounce extends to 1000ms cap |
| CT-V2-U-05 | evaluateOpenRisk | pause, daily loss/new day, drawdown, exposure/coin/positions, equal boundary | first failing reason; daily auto-resumes next UTC day; equal allowed |
| CT-V2-U-06 | UpdateRiskRequest.Validate | negative / above-cap limits / bad paused_by | validation error; 0 allowed (disables) |
| CT-V2-I-01 | CreateGroupedSignal | two fills same oid | size=sum, price=VWAP, 2 component fills, group_seq 0 |
| CT-V2-I-02 | CreateGroupedSignal | late fill / duplicate fill | group_seq 1; duplicate ignored |
| CT-V2-I-03 | Service.OnFillIntent | two fills same oid within 250ms | one signal with grouped size/price |
| CT-V2-I-04 | ExecuteSignalV2 | risk exposure limit | SKIPPED RISK_EXPOSURE, no position, day/peak persisted |
| CT-V2-I-05 | ResetAccountV2 | reset with open position | epoch+1, reset_close old epoch, reset ledger row, manual pause kept, peak cleared, idempotent |
| CT-V2-I-06 | RejectSignal | pending manual signal | SKIPPED `rejected`, action_by/action_at persisted, idempotent |
| CT-V2-I-07 | Service.CreateConfig | persistent slots full | COPY-002 409, config insert rolled back |
| CT-V2-I-08 | ResetAccountV2 | keep_history=false | old epoch fills/signals/positions/contributions deleted |
| CT-V2-I-09 | ResetAccountV2 | keep_configs=false | configs soft-deleted and hidden from list/create |
| CT-V2-I-10 | ExecuteSignalV2 | second grouped signal same source_oid exceeds FIXED budget | SKIPPED ORDER_BUDGET_EXHAUSTED |
| CT-V2-I-11 | SignalFills | grouped signal page | component fills attached to GET signals |
| CT-V2-I-12 | FeeSchedule | GET/PATCH account fees | defaults 5/2; patch validated 0..1000; v2 feeRate uses row |
| CT-V2-I-13 | AccountHistory | after reset | reset epoch + current epoch, equity_before retained, realized/fees/fills totals |
| CT-V2-I-14 | ClosePaperPosition | manual full close | position CLOSED, trade fill, contributions closed, cash moved once; AccountFills 200 with NULL sources + kind=trade |

## Maintenance Mode (contract v1, 2026-12-16)

### Unit (`internal/appsettings`)

| ID | Target | Input | Expected |
|----|--------|-------|----------|
| MM-U-01 | `MaintenanceEnabled` / `MaintenanceMessage` defaults (missing row) | empty `app_settings` | `maintenance_mode=false`, `maintenance_message=""` |
| MM-U-02 | `MaintenanceEnabled` / `MaintenanceMessage` defaults (read error) | repo returns error | defaults `false`/`""`; `GetFeatureFlags` does not fail |
| MM-U-03 | `SetMaintenanceEnabled` persists and primes cache | set true then false | persisted `"true"`/`"false"`; getters return immediately without waiting TTL |
| MM-U-04 | maintenance cache TTL | read then change DB within 5s | cached values returned, no extra DB reads |
| MM-U-05 | `SetMaintenanceMessage` trim + rune validation | `"  Back at 10:00  "`, 500 runes (multi-byte) with whitespace, 501 runes, whitespace-only | trimmed persisted; 500 runes passes; 501 runes -> `COMMON-902` with `maintenance_message must be at most 500 characters`; empty allowed |
| MM-U-06 | `SetAdminSettings` partial maintenance update | mode only, then message only | other field unchanged; both reflected in cache, `GetAdminSettings`, `GetFeatureFlags` |
| MM-U-07 | `SetAdminSettings` invalid maintenance message | 501 runes | validation error `COMMON-902` |
| MM-U-08 | `GetFeatureFlags` / `GetAdminSettings` include both fields | stored `maintenance_mode=true`, `maintenance_message="  Back soon  "` | both responses include `maintenance_mode=true`, `maintenance_message="Back soon"` |

### Handler (`internal/appsettings`)

| ID | Case | Expected |
|----|------|----------|
| MM-H-01 | GET `/v1/admin/settings` includes maintenance fields | 200 `{maintenance_mode: true, maintenance_message: "Back at 10:00"}` |
| MM-H-02 | PATCH `/v1/admin/settings` with `maintenance_mode` + `maintenance_message` (user_id context) | 200 full `AdminSettings` with trimmed values; existing fields present; persisted to `app_settings` |
| MM-H-03 | PATCH `/v1/admin/settings` partial maintenance update | 200, only supplied field changed, other maintenance field preserved |
| MM-H-04 | PATCH `/v1/admin/settings` maintenance message 501 runes | 400 validation envelope with code `COMMON-902`; message not persisted |
| MM-H-05 | GET `/v1/public/features` maintenance defaults (no rows, no auth) | 200 `{copy_trade_enabled:false, maintenance_mode:false, maintenance_message:""}` (both always present) |
| MM-H-06 | GET `/v1/public/features` maintenance set | 200 `{maintenance_mode:true, maintenance_message:"Scheduled upgrade"}` |

## 22. HTTP performance suite (k6) — Watchlist / Trader Scanner / Overview

Runbook: `perf/README.md`. Targets an isolated test/perf database and a
deterministic Hyperliquid mock; production defaults are unchanged.

Server flags covered by unit tests (`cmd/server/main_test.go`,
`internal/config/hl_base_url_test.go`, `internal/hyperliquid/stats_base_url_test.go`):

| Case | Function | Scenario | Expected |
|------|----------|----------|----------|
| PERF-FLAG-01 | parseServerOptions | no flags | HL base empty (mainnet), live pacer 200ms |
| PERF-FLAG-02 | parseServerOptions | `-hl-base-url` set/with slash | normalized URL; stats + info clients use it |
| PERF-FLAG-03 | parseServerOptions | invalid URL / pacer 0s / 11s / unknown flag | error, server refuses to start |
| PERF-FLAG-04 | `-hl-live-pacer` | default / 1ms | 200ms default; override applied to LiveClient |
| PERF-FLAG-05 | hyperliquid.WithStatsBaseURL | leaderboard fetch | requests hit override `/Mainnet/leaderboard`, default untouched |
| PERF-MOCK-01 | perf/hlmock contract | real `hyperliquid.Client` calls | every `/info` type decodes; 40 fills newest-first, 1D window 4 fills, 30D window 40, 8 portfolio windows, empty leaderboard/meta |

k6 cases (`perf/k6`, mock + seeded perf backend with `-hl-base-url` and
`-hl-live-pacer 1ms`):

| Case | Script | Scenario | Expected |
|------|--------|----------|----------|
| PERF-HTTP-01 | `smoke.js` | 1 pass over every endpoint (reads, detail tabs, aliases, mutations) | 100% checks, 0 failed requests |
| PERF-HTTP-02 | `all.js` / `scenarios/watchlist-read.js` | groups list/overview/compare, group detail bundle, secondary bundle, follows | p95/p99 within thresholds; checks > 99% |
| PERF-HTTP-03 | `scenarios/follows-read.js` | follows list/keys/overview/status | p95/p99 within thresholds |
| PERF-HTTP-04 | `scenarios/scanner-read.js` | search sorts/filters/page/cursor, synced wallet detail + performance, market detail/wallets/trades | p95/p99 within thresholds; cursor page uses sealed query |
| PERF-HTTP-05 | `scenarios/overview-read.js` | overview + series; pnl/account bucket detail+wallets+markets with period/range variants | p95/p99 within thresholds |
| PERF-HTTP-06 | `scenarios/wallet-live.js` | positions/activity/balances/fills/orders/transfers/performance/detail live via mock HL; immediate cache-hit repeats | cold mock + warm cache thresholds pass; zero 5xx |
| PERF-HTTP-07 | `scenarios/watchlist-writes.js` | disposable group CRUD/favorite/duplicate/members, alerts CRUD/read-all/aliases, follow/unfollow/preferences | checks pass; groups/duplicates deleted, spare wallets unfollowed |
| PERF-HTTP-08 | seed `-clean` | run after seed + smoke + writes | perf venue/user/groups/follows/registry rows removed, no other DB rows touched |
| PERF-HTTP-09 | baseline run | default dataset (100k wallets / 30k overview cohort) | results recorded in `docs/PERFORMANCE.md` |

## Performance Phase 1 (`perf-phase1`, contract v1.0)

Canonical: `plans/perf-phase1/contract.md`. Scope: overview series cache/snapshot/SWR, follows
list batched group names (no N+1), compare bounded parallel per-group work, and k6 threshold updates.

### Unit

| Case ID | Target | Input | Expected |
|---------|--------|-------|----------|
| PERF-P1-U-01 | `TestOverviewSeries_FreshCacheHitClonesAndNormalizes` | fresh memory entry, mixed-case venue, caller mutates returned slices | metadata normalized (`venue`, `30D`, `realized_pnl`, `30`); returned slices independent of cache |
| PERF-P1-U-02 | `TestCloneOverviewSeries_EmptySlicesNonNil` | empty `OverviewSeries` | cloned `pnl_series` and `account_series` are non-nil `[]` |
| PERF-P1-U-03 | `TestRunCompareGroupWork_BoundedConcurrencyAndOrder` | 10 group ids with blocking work | at most 4 groups in flight; groups/series returned in request order |
| PERF-P1-U-04 | `TestRunCompareGroupWork_DeterministicErrorPrecedence` | errors at request indices 1 and 4, index 4 fails later | returns index-1 error; all work finishes; no partial results |
| PERF-P1-U-05 | `TestRepo_Compare_Validation` | 1 group / 11 groups | `COMPARE_TOO_FEW` / `COMPARE_TOO_MANY` before DB access |
| PERF-P1-U-06 | `TestGroupNamesKey_NormalizesAddress` / `TestSortGroupNames_Ascending` | mixed-case padded address; unsorted group names | same key; group names sorted ascending |

### Integration (`//go:build integration`)

| Case ID | Target | Scenario | Expected |
|---------|--------|----------|----------|
| PERF-P1-I-01 | `TestRepo_OverviewSeriesSnapshot_RoundTrip` | absent lookup, upsert, overwrite | absent returns `(nil,nil)`; upsert/get/overwrite match `computed_at` + JSON payload |
| PERF-P1-I-02 | `TestOverviewSeries_SnapshotFreshHitAndFallback` | live compute then source rows removed; snapshot removed; corrupt fresh snapshot; missing snapshot | fresh snapshot (<45m) serves old data and populates memory; corrupt/missing falls back to live compute and rewrites snapshot |
| PERF-P1-I-03 | `TestOverviewSeries_StaleSnapshotFallsBackToLive` | snapshot `computed_at` >45m old + seeded live data | stale snapshot ignored; live series returned and snapshot refreshed |
| PERF-P1-I-04 | `TestOverviewSeries_ExpiredServesStaleAndRefreshesOnce` | expired memory entry + 5 concurrent callers | all callers get stale immediately; one async compute and one snapshot upsert (singleflight) |
| PERF-P1-I-05 | `TestOverviewSeries_SnapshotUpsertFailureDoesNotFailResponse` | snapshot upsert query canceled mid-request | series response still succeeds; snapshot absent |
| PERF-P1-I-06 | `TestOverviewSeries_LiveComputeErrorPreservedAndUnknownVenue` | live aggregate error with no entry; unknown venue | error returned; unknown venue -> `INVALID_FILTER` (`400`) |
| PERF-P1-I-07 | `TestService_RefreshOverviewSnapshots_WarmsOverviewAndSeries` | refresh seeded venue | overview + series snapshots upserted; both memory caches populated |
| PERF-P1-I-08 | `TestService_WarmOverviewCache_WarmsBoth` | `WarmOverviewCache` on default venue | overview + series snapshots and memory caches warmed |
| PERF-P1-I-09 | `TestMigrate_000069_OverviewSeriesSnapshotsUpDownUp` | dedicated test DB: `up` -> `down 1` -> `up` | table exists, removed, recreated |
| PERF-P1-I-10 | `TestRepo_List_FollowsBatchGroupNames` | 4 follows, 3 groups, overlap, no-group row, filters/search/sort/dir/page | `in_groups` sorted names for all rows, no-group `[]`, filters/search/page/total unchanged; exactly 1 batch group-name query and no per-follow query |
| PERF-P1-I-11 | `TestRepo_Compare_ParallelRequestOrderAndOverlap` | 4 groups requested out of order, concurrent calls, foreign/missing groups | groups/series follow request order, same member counts/stats/overlap/warnings, concurrent `-race` clean, `GROUP-003`/404 unchanged |
| PERF-P1-I-12 | `TestOverviewSeries_SnapshotHitReturnsIndependentClone` | fresh DB snapshot hit, mutate returned `PnlSeries`/`AccountSeries`, snapshot+source rows deleted, repeated memory hits | cached/returned rows unchanged vs live baseline; returned slice backing storage independent of cache |

### Performance (k6, QA/orchestrator)

| Case ID | Target | Scenario | Expected |
|---------|--------|----------|----------|
| PERF-P1-P-01 | `perf/k6/lib/thresholds.js`, `perf/README.md` | threshold table review | `overview_series` 500/1000, `follows_list` 300/600, `group_compare` 1000/2000; all other limits unchanged |
| PERF-P1-P-02 | `smoke.js` / `all.js` on seeded perf DB | QA full run | 100% checks, 0 failed requests, all thresholds pass; baseline recorded in `docs/PERFORMANCE.md` |

## Performance Phase 2 (`perf-phase2`, contract v1.0)

Canonical: `plans/perf-phase2/contract.md`. Scope: group-list cash-flow decoupling —
migration 000070 (`trader_wallet_daily_cashflow` + `trader_wallet_cashflow_state`),
DB-only batch read in `Repository.List` (180-day lookback, 1h freshness, zero-transfer valid
state, `period=ALL` partial/null and no enqueue), bounded background cash-flow worker
(paginated 180-day fetch, 4 concurrency, 100-page cap, transactional replace, error backoff,
15m repair sweep max 200, 24h orphan cleanup), add-member trigger, and k6 threshold update.
No route/DTO/handler/swagger changes.

### Unit

| Case ID | Target | Input | Expected |
|---------|--------|-------|----------|
| PERF-P2-U-01 | `TestAggregateCashflows_FormulaAndUTCBucketing` | deposit/withdraw/internalTransfer, nil `IsDeposit` + withdraw, `UsdcValue` vs `Amount`, both missing, non-UTC timestamps, nil rows | signed cash flows summed per UTC day; `UsdcValue` preferred; withdraw negative; missing amount 0; empty map for nil rows |
| PERF-P2-U-02 | `TestCashflowStateValid_FreshnessAndLookback` | ready + exactly 1h old, >1h stale, future timestamp, error status, nil state, nil `last_success_at`, insufficient lookback, requiredDays 0 | boundary 1h valid; stale/error/missing/nil/insufficient/0 invalid; future timestamp fresh |
| PERF-P2-U-03 | `TestRequiredLookbackDays` | `1D/7D/30D/90D/ALL/bad` | 1/7/30/90; `ALL` and unknown -> 0 (never valid, no read/enqueue) |
| PERF-P2-U-04 | `TestNormalizeWalletKeyAndTruncateError` | padded mixed-case address; long/nil errors | lower/trimmed key; error truncated to `maxCashflowErrorLen`; nil error empty |
| PERF-P2-U-05 | `TestCashflowBackoff` | attempts 0,1,2,3,4,99 | 1m,1m,5m,15m,1h,1h (bounded exponential) |
| PERF-P2-U-06 | `TestFetchAllTransferPages_Pagination` / `TestFetchAllTransferPages_EdgeErrors` | 3-page cursor walk; nil fetcher/page; has_more without cursor; fetch error; canceled ctx | follows `NextCursor` with days=180/limit=500; edge errors and context cancellation propagated |
| PERF-P2-U-07 | `TestFetchAllTransferPages_PageCapFailsWithoutPartial` | endless `HasMore`/`NextCursor` pages | stops after 100 pages (50k rows), returns error and no partial rows |
| PERF-P2-U-08 | `TestCashflowWorker_QueueCoalesceNonBlockingDrop` / `TestCashflowWorker_StartStopsOnContextCancel` | bounded queue capacity 1; duplicate/in-flight key; full queue; stale-read counter; Start+cancel | duplicate coalesces, full drop counted, enqueue non-blocking, counters queued/dropped/stale; Start stops on ctx cancel |

### Integration (`//go:build integration`)

| Case ID | Target | Scenario | Expected |
|---------|--------|----------|----------|
| PERF-P2-I-01 | `TestMigrate_000070_WalletCashflowUpDownUp` | dedicated DB `up` -> `down 1` -> `up` | both tables exist, dropped, recreated |
| PERF-P2-I-02 | `TestRepo_List_CashflowDBOnlyBatchQueriesAndZeroRows` | ready member with daily rows; 7 members / zero daily rows | exactly 2 batch cash-flow queries regardless of member count; zero live fetcher calls; valid zero-row state partial=false + ROI non-null; no enqueue |
| PERF-P2-I-03 | `TestRepo_List_CashflowMatchesLegacyFixture` | seeded state+daily rows vs legacy `walletCashFlows` fixture | identical TWR/ROI |
| PERF-P2-I-04 | `TestRepo_List_CashflowInvalidStatesAndALL` | stale, error, insufficient lookback, missing state; `period=ALL` | invalid -> partial=true, ROI=null, state batch read (no daily query when no valid key) + 1 enqueue/stale read; ALL -> partial/ROI null, 0 queries/enqueues/stale reads |
| PERF-P2-I-05 | `TestRepo_AddMembers_TriggersEnqueueOnce` | successful add then idempotent re-add | add enqueues once; skip does not enqueue |
| PERF-P2-I-06 | `TestRepo_Worker_PaginationPersistAndListRoundTrip` | 2-page fake fetch; old >180d row seeded | transactional replace aggregates daily flow, deletes older rows, ready state 180d/attempts 0; subsequent List returns ROI; refreshed counter 1 |
| PERF-P2-I-07 | `TestRepo_Worker_FailureBackoffPreservesLastSuccessAndSkipsNotDue` | fetch error twice, next_retry_at future/past | error state increments attempts, sets 1m then 5m backoff, keeps last_success/lookback/daily rows; not-due job returns nil without fetch; failed counter 2 |
| PERF-P2-I-08 | `TestRepo_Worker_PageCapFailsWithoutPartialRows` | endless pagination | job fails, no daily rows persisted, error state attempts 1 |
| PERF-P2-I-09 | `TestRepo_Worker_RepairSweepSelection` / `TestRepo_Worker_RepairSweepLimit200` | fresh/ready, stale/ready, error due, error not due, missing state, non-member; 205 missing members | selects only missing/error-due/stale member keys, excludes fresh/not-due/non-member, capped at 200 |
| PERF-P2-I-10 | `TestRepo_Worker_CleanupOrphans` | current member, removed member, orphan wallet with state+daily rows | current rows retained; orphan/removed rows deleted |

### Performance (k6, QA/orchestrator)

| Case ID | Target | Scenario | Expected |
|---------|--------|----------|----------|
| PERF-P2-P-01 | `perf/k6/lib/thresholds.js`, `perf/README.md` | threshold table review | `watchlist_list` 500/1000; all other limits unchanged; README table updated |
| PERF-P2-P-02 | `smoke.js` / `all.js` on seeded perf DB (list with missing/stale states) | QA full run | smoke 100% checks/0 failed; all.js 100% checks/0 failed and all thresholds pass; latency remains DB-only with async worker refresh |

## Performance Phase 3 (`perf-phase3`, contract v1.0)

Canonical: `plans/perf-phase3/contract.md`. Scope: group summary read model —
migration 000071 (`trader_group_summaries` + `idx_group_summaries_computed_at` +
equity covering index `idx_equity_wallet_date_perp`), DB-only fast path in
`Repository.List` (15m freshness, live fallback + non-blocking enqueue),
bounded deduplicating summary projector/worker (10m 30D sweep max 100 groups,
concurrency 2, invalidation on member add/remove, no HL calls), cold overview
series consolidation to one materialized SQL pass, bucket startup projector
warm-up for active venues, and k6 threshold/cold script updates. No route/DTO/
handler/swagger/FE changes.

### Unit

| Case ID | Target | Input | Expected |
|---------|--------|-------|----------|
| PERF-P3-U-01 | `TestSummaryUsable_FreshnessBoundary` | computed_at exactly 15m old, >15m stale, future, zero | exactly 15m usable; older/zero stale; future treated fresh |
| PERF-P3-U-02 | `TestPeriodWindow_DaysAndBounds` | `1D/7D/30D/90D/ALL` | days 1/7/30/90/400; UTC day-truncated from/to bounds |
| PERF-P3-U-03 | `TestGroupItemFromSummary_UsesLiveMetadataAndFollows` | summary metrics + live metadata/followed_count | live name/description/favorite/notify/updated_at/followed_count preserved; metric/status/partial/missing fields copied; returned pointers cloned |
| PERF-P3-U-04 | `TestGroupSummaryWorker_QueueCoalesceNonBlockingDropAndCounters` | queue capacity 1; duplicate (group,period); full queue; nil group; stale reads | duplicate coalesces; full queue drops non-blocking; queued/dropped/stale counters match; nil group rejected |
| PERF-P3-U-05 | `TestGroupSummaryWorker_StartStopsOnContextCancel` | Start + cancel | worker exits promptly on context cancellation |
| PERF-P3-U-06 | `TestGroupSummaryWorker_RequiredEnqueueMarksPendingDirty` | same `(group_id, period)` already queued; required invalidation enqueue; clearPending | pending job marked dirty without duplicate queued/dropped; clearPending clears pending+dirty |

### Integration (`//go:build integration`)

| Case ID | Target | Scenario | Expected |
|---------|--------|----------|----------|
| PERF-P3-I-01 | `TestMigrate_000071_PerfPhase3UpDownUp` | dedicated DB `up` -> `down 1` -> `up` | summary table + persisted `trader_group_summary_versions` + `idx_group_summaries_computed_at` + `idx_equity_wallet_date_perp` created, dropped, recreated; existing `idx_equity_wallet_date` kept |
| PERF-P3-I-02 | `TestRepo_List_SummaryParityAllPeriods` | seeded group with equity/positions/cashflow + empty group; `1D/7D/30D/90D/ALL`; sort/status/pagination variants | summary fast path equals live `List` for all metric fields, status, partial, missing_wallets, member_count, metadata, followed_count, ordering, total and pagination |
| PERF-P3-I-03 | `TestRepo_List_SummaryFreshnessFastPathAndStaleFallback` | fresh synthetic summary (<15m), then aged >15m | fresh uses summary with no stale/enqueue; stale returns live fallback identically and increments stale_reads + queued non-blocking |
| PERF-P3-I-04 | `TestRepo_SummaryWorker_FailureLeavesOldRowAndCountsFailure` | old summary row + failing worker DB | worker failure counted, existing row/computed_at untouched, List never fails because of projector |
| PERF-P3-I-05 | `TestRepo_SummaryInvalidation_AddRemoveDeleteAndEnqueue` | successful add, no-op re-add, successful remove, group delete | add/remove delete all period rows and enqueue 30D; no-op add preserves rows/no enqueue; group delete cascades summary rows |
| PERF-P3-I-06 | `TestRepo_SummaryWorker_SweepBoundedAndSkipsEmpty` | 105 non-empty groups + 5 empty groups; sweepLimit override 500 | sweep selects/enqueues at most 100 groups; empty groups never selected |
| PERF-P3-I-07 | `TestRepo_AggregateOverviewSeries_SingleQueryAndParity` | seeded wallets with pnl buckets, COALESCE perp equity, null/zero exclusions, 40d-old daily rows, empty venue | pnl+account series consolidated into one parallel filter-aggregate pass plus one concurrent distinct wallet-count pass (verified via recorder; JIT locally off); pnl_series/account_series rows/order/values and series_wallets match legacy queries including reference dataset; empty returns zero rows/count |
| PERF-P3-I-08 | `TestRepo_AggregateOverviewSeries_EquityPerpIndexUsed` | EXPLAIN consolidated series query with legacy equity index removed in tx | plan uses `idx_equity_wallet_date_perp` |
| PERF-P3-I-09 | `TestBucketProjector_RefreshActiveWarmsVenue` | active venue with data; cold BucketDetail fallback; then RefreshActive | cold fallback returns correct detail; RefreshActive sets projector ready and warms bucket read model; warm read path returns same bucket |
| PERF-P3-I-10 | `TestRepo_SummaryRefresh_InFlightInvalidationRejectedAndRetried` | worker paused after loading old memberships/computing; AddMembers commits atomic invalidation while job in-flight; List + release | version-guarded publish rejects stale result, invalidation deletes old row atomically, pending job marked dirty, List serves live 2-member fallback, retry publishes fresh 2-member summary without failed counter |
| PERF-P3-I-11 | `TestRepo_SummaryRefresh_QueuedInvalidationNotLost` | same `(group_id, period)` job queued (not running); AddMembers invalidates; start worker | pending job marked dirty, version advances once, post-invalidation refresh runs and serves 2-member summary with refreshed counter |

### Performance (k6, QA/orchestrator; local/manual only — no CI workflow changes)

| Case ID | Target | Scenario | Expected |
|---------|--------|----------|----------|
| PERF-P3-P-01 | `perf/k6/lib/thresholds.js`, `perf/k6/cold.js`, `perf/README.md` | threshold/script/doc review | `watchlist_list` 300/600; `cold_overview` 1500/3000; `cold_bucket` 2000/4000; all other limits unchanged; cold script has no warm-up/discovery pass; cold procedure documented |
| PERF-P3-P-02 | `cold.js` after clearing perf venue snapshot/bucket rows + BE restart | coordinator cold run | `cold_overview` p95<1500/p99<3000; `cold_bucket` p95<2000/p99<4000; checks pass, 0 failed requests |
| PERF-P3-P-03 | `smoke.js` / `all.js` canonical seed (`100k/30k/10x50/500`) | coordinator baseline/acceptance run | smoke 100% checks/0 failed; all.js 100% checks/0 failed and all thresholds pass (`watchlist_list` p95<300, p99<600; `group_compare` p95<1000 no regression; warm overview series/bucket unchanged) |


## Phase 3 — pg-write-optimization (Schema, Indexes, Partitions)

### 3A Wallet-event dedup hash index (D5)

| Case ID | Target | Scenario | Expected |
|---------|--------|----------|----------|
| PG3A-U-01 | `internal/trader/fills.go` | `upsertWalletEventsChunk` conflict target | uses `ON CONFLICT ((md5(dedup_key)), occurred_at) DO NOTHING` |
| PG3A-I-01 | migration 000072 | up/down/up | expression unique index exists on parent + children + future partition |
| PG3A-I-02 | `trader_wallet_event` | duplicate insert batch | no error, duplicate ignored |
| PG3A-I-03 | `trader_wallet_event` | concurrent duplicate batches | no constraint violation, rows deduped |
| PG3A-I-04 | collision pre-check SQL | run on parent/children | 0 rows |
| PG3A-I-05 | migration 000073 | up/down | old unique index dropped / recreated |
| PG3A-I-06 | rollback flow | revert BE before dropping old index | no conflict-target-without-index state |

### 3B trader_fill_buffer weekly partitions (D8)

| Case ID | Target | Scenario | Expected |
|---------|--------|----------|----------|
| PG3B-U-01 | `internal/trader/partitions.go` | `weekStartUTC` Monday boundary | Monday 00:00 UTC |
| PG3B-U-02 | `internal/trader/partitions.go` | `weekKey` ISO week | `YYYYwWW` |
| PG3B-I-01 | migration 000074 | up/down | weekly partitions + backfill parity + `_old` retained |
| PG3B-I-02 | `EnsureTraderPartitions` | fill_buffer weekly mode | current + next week created |
| PG3B-I-03 | `DropTraderPartitionsOlderThan` | weekly upper bound <= cutoff | partitions dropped, in-window rows kept |
| PG3B-I-04 | `RunFullCleanup` | fill buffer | no row-level DELETE; partition drop only |
| PG3B-I-05 | late/backfill insert | week older than cutoff | partition created then removable by next drop |

### 3C Proof-gated index consolidation (D9)

| Case ID | Target | Scenario | Expected |
|---------|--------|----------|----------|
| PG3C-D-01 | candidate indexes | pg_stat_statements + EXPLAIN + benchmark | documented; no drops without evidence (deferred pending DB) |


## DB-016 - Reliability & recovery scenario tests

Reference: `docs/database-optimization/09-reliability-and-recovery.md` §3, §6.
All failure-injection tests run only on an ephemeral PostgreSQL / staging
environment, never against production. Automated tests live in
`internal/trader/db016_scenarios_integration_test.go` (tag `integration`) and
`internal/trader/db016_scenarios_test.go` (unit).

### Scenario matrix

| Scenario | Automated test / manual procedure | Tag | Status |
|----------|-----------------------------------|-----|--------|
| 3.1 PG unavailable | Manual procedure A (staging, ephemeral PG stop/start) | manual/staging | documented |
| 3.2 Crash during batch | `TestSync_CrashRecovery` (cursor rollback simulation) + manual B (SIGKILL mid-pass) | integration / manual | automated (sim) + manual |
| 3.3 App restart (graceful) | `TestSyncService_Start_ClosesDoneOnCancel`, `TestSyncService_Start_DrainAbortsAfterTimeout`, `TestWSHarvest_Start_DrainsQueueOnCancel` + manual C (SIGTERM) | unit / manual | automated (unit) + manual |
| 3.4 DB restart | Manual procedure D (`docker service update --force`, never `docker restart`) | manual/staging | documented |
| 3.5 Duplicate replay | `TestDB016_DuplicateReplay_NoDupRowsAndMetricsStable` (+ `TestSync_FullPipeline` rerun) | integration | automated |
| 3.6 Out-of-order events | `TestDB016_OutOfOrderEvents_LateFillRebuildsDeterministically` (+ `TestPhase2_WalletEventsIncremental_ParityLateMissingStateAndAtomicRollback`) | integration | automated |
| 3.7 Upstream network interruption | `TestSync_BackoffAndRetry`, `TestSync_UpstreamTimeout` (mock upstream) + manual E (block egress) | integration / manual | automated (mock) + manual |
| 3.8 Queue saturation | `TestDB016_QueueSaturation_BoundedQueueDropsByBatchSize`, `TestWSHarvest_SubmitDropsWhenFull` | unit | automated |
| 3.9 Partial batch failure | `TestDB016_PartialBatchFailure_ChunkRollbackCommitsEarlierOnly`, `TestPhase2_UpsertBufferFills_ChunkBoundaryAndPartialError` | integration | automated |
| 3.10 Transaction rollback | `TestDB016_TransactionRollback_SingleChunkFailureLeavesNoRows`, `TestRetryDeadlock_Counters`, `TestPhase2_WalletEventsIncremental_ParityLateMissingStateAndAtomicRollback` | integration / unit | automated |
| 3.11 Disk space exhaustion | Manual procedure F (isolated container, small quota) | manual/staging | documented |
| 3.12 Graceful shutdown | `TestDB016_GracefulShutdown_SyncServiceInFlightPassCompletes`, `TestDB016_GracefulShutdown_WSHarvestFlushesPendingToDB`, `TestSyncService_Start_DrainAbortsAfterTimeout`, `TestWSHarvest_Start_DrainsQueueOnCancel` + manual C | integration / unit / manual | automated |

### Manual / staging procedures (do NOT run in production)

Common setup: isolated staging backend + ephemeral PostgreSQL; record UTC
start time; capture backend logs and the verification queries in 09 §5.5
before/after. Snapshot health endpoint + metrics before each step.

**§A - 3.1 PostgreSQL unavailable**
1. With staging backend running, stop PG in the isolated env (e.g. `docker compose stop postgres`).
2. Observe 2-3 sync ticks and one WSHarvest interval; start PG again.
3. Evidence: logs show DB errors; failed passes record `sync_status='error'` with cursor unchanged (`trader_sync_state`); no stuck connections; first `SyncAll` after PG returns succeeds.
4. Pass: no panic/goroutine leak; no duplicate or partial rows (replay a wallet: `inserted=0`); recovery within one sync tick; error logs name the DB failure.

**§B - 3.2 Application crash during a batch**
1. In staging, wait until a `SyncWallet` pass is writing fills/events, then `SIGKILL` the backend mid-pass.
2. Restart backend; wait for next sync tick; run duplicate-replay checks (09 §3.5) on the affected wallet.
3. Evidence: killed pass did not finalize cursor/`backfill_completed_at`; `needs_reprocess` true until a successful pass; no duplicate `(venue,wallet,market,tid,filled_at)` fills or duplicate dedup-hash events.
4. Pass: no duplicate rows; final daily/period metrics match a clean run over the same range.

**§C - 3.3 / 3.12 Application restart & graceful shutdown**
1. In staging, send `SIGTERM` to the backend during normal sync + WS traffic; measure shutdown duration.
2. Evidence: logs for `sync drain complete ... drained=true` and WSHarvest drain flush without error; HTTP shutdown <= 15 s; after exit `pg_stat_activity` shows no connections from old process; restart logs show migrations current and first `SyncAll` succeeds.
3. Pass: shutdown <= 15 s plus configured grace (DrainTimeout); no dropped WSHarvest batch (unless killed mid-flush); no connection leaks; no migration errors on restart.

**§D - 3.4 Database restart**
1. In staging, restart PG with `docker service update --force <postgres-service>` (never `docker restart`); keep backend running.
2. After PG is healthy, wait two sync ticks; check logs and state.
3. Evidence: in-flight query errors logged; pool reconnects without backend restart; `trader_sync_state.updated_at` advances; no stuck connections beyond configured timeouts (DB-004).
4. Pass: no data corruption; sync lag clears within two ticks; no manual backend restart needed.

**§E - 3.7 Upstream network interruption**
1. In staging, block outbound access to the venue API during a sync tick (netns/firewall in test env only); restore after one tick.
2. Evidence: `FetchTraderFills` error; `trader_sync_state.sync_status='error'`, `last_error` set, cursor unchanged; period `data_status` flips to `error`/`stale` while `as_of`/PnL vintage is preserved; retry after backoff; later success clears error.
3. Pass: `RealizedPnL`/period metrics retain previous vintage during failure; error pass returns fetch error; cooling-down wallets skipped; subsequent pass recovers.

**§F - 3.11 Disk space exhaustion**
1. In an isolated container with a small DB volume quota, fill the volume; run retention cleanup + a sync pass; then free space.
2. Evidence: writes fail with clear PG disk-full errors logged with cause; process stays up; retention deletes may fail; after space restored sync/retention succeed.
3. Pass: no panic/crash; errors logged with underlying cause; successful writes and retention resume after space is restored; no partial/corrupt rows.
