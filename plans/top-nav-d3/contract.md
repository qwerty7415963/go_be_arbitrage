# Top Navigation D3 (one-row + "More") — FE Contract v1.0

> **Status:** Approved / frozen (FE-only; no BE/API change)
> **Date:** 2026-12-21
> **Canonical:** `go_be_arbitrage/plans/top-nav-d3/contract.md`
> **Mirror:** `FE_arbitrage/plans/top-nav-d3/contract.md` (byte-identical, same SHA-256)
> **Change control:** human approval + version bump + mirror sync.
> **Workspace docs (FE only):** `FE_arbitrage/plans/top-nav-d3/{queue.md,sessions.md,checkpoints.md}`

## 1. Goal

Replace the desktop vertical sidebar (272px wide at lg+) with a **single-row horizontal
header menu** ("D3: one-row + More"):

1. Main content gets the full width (+272px at lg+); there is no second nav row at any
   breakpoint; header stays 56px (mobile) / 68px (desktop).
2. **4 primary destinations** are direct text links in the header: Overview, Trader Scanner,
   Funding Arbitrage, Watchlist.
3. The remaining **3 destinations** live in a **"More" dropdown**: Copy trade (feature-flagged,
   fail-open), Strategy Bot, Settings.
4. **Search** is no longer an inline header input: a trigger button opens the existing search
   Dialog (icon-only below 1440px; labelled collapsed-field button at >= 1440px). Ctrl/Cmd+K
   still opens the dialog.
5. **Mobile (< 1024px)**: existing mobile header + 5-item bottom nav stay unchanged (only the
   search icon sits beside the right-side controls instead of next to the brand).
6. **No API / BE / WS change.** No mock/conformance artifacts required.

## 2. Decisions (frozen)

| ID  | Decision |
| --- | -------- |
| D1  | Navigation model: desktop sidebar removed; header is one row at every breakpoint; no second-row nav, no icon rail, no bottom nav on desktop. |
| D2  | Primary nav items, exact order: `overview` (`/traders/overview`, `LayoutDashboardIcon`), `scanner` (`/traders`, `RadarIcon`), `fundingArbitrage` (`/funding-arbitrage`, `TrendingUpIcon`), `groups` (`/groups`, `FolderIcon`). Labels reuse `navigation.*` keys. |
| D3  | More menu items, exact order: `copyTrade` (`/copy-trade`, `ArrowLeftRightIcon`, feature `copyTrade`), `strategyBot` (`/strategy-bot`, `BotIcon`), `settings` (`/settings`, `SettingsIcon`). |
| D4  | i18n: add only `navigation.more` -> en `"More"`, vi `"Khác"` (both files, parity test must stay green). Visible labelled search trigger uses `common.search`; icon-only search button uses `search.open`. |
| D5  | Copy trade visibility uses `useCopyTradeFeature()` fail-open: hidden only when flags loaded and `copy_trade_enabled === false`. The More trigger active state is computed over the **visible** More items only. |
| D6  | Mobile: `MobileBottomNav` visual output and item set unchanged: Overview, Watchlist (`groups`), Trader Scanner (primary), Funding Arbitrage, Settings. Refactor only to reuse the shared config/helpers. |
| D7  | Brand lives in the header at all widths: logo mark always visible; wordmark hidden ONLY in 1024–1279px (`lg:hidden xl:inline`), visible below lg and at >= 1280. The brand link has `aria-label={t('common.appName')}` so its accessible name is never just "A". |
| D8  | Header DOM order (also tab order): brand link -> `TopNav` (hidden below lg) -> flexible spacer containing `GlobalSearch` aligned right -> right controls (`ThemeToggle` hidden below sm, `LanguageSwitcher`, `ConnectWalletButton`). One `<header>`, no second row. |
| D9  | Desktop nav item geometry & states: full header height (`h-full`), `px-2 xl:px-3`, `text-sm font-medium whitespace-nowrap`; inactive `text-text-secondary`; hover `bg-interactive-hover text-foreground` (flat, full height, no radius); active `text-primary-text` + 2px bottom notch `bg-primary-text` (`after:` pseudo, `inset-x-2 xl:inset-x-3`, `bottom-0`, `h-0.5`); focus `focus-visible:ring-2 focus-visible:ring-focus-ring focus-visible:ring-inset focus-visible:outline-none`; `aria-current="page"`; `motion-reduce:transition-none`; color/background transitions only. |
| D10 | More trigger: `<button type="button">` rendered via `DropdownMenuTrigger`, same geometry/typography/states as a nav item, `gap-1`, label `t('more')` + `ChevronDownIcon` (`aria-hidden`, `size-4`, rotates 180deg when the trigger has Base UI `data-popup-open`, e.g. trigger `group` + `group-data-[popup-open]:rotate-180`). When any visible More item is active the trigger gets the active classes **and** `data-active="true"` (else `data-active="false"`); no `aria-current` on the button. Menu uses the existing `DropdownMenu` primitive (`align="start"`, Content `w-auto min-w-52`); items are real links: `<DropdownMenuItem render={<Link href={item.href} aria-current={active ? 'page' : undefined} />} className="gap-2 py-1.5">` with icon (`size-4`) + label + trailing `<CheckIcon aria-hidden className="text-primary-text ml-auto size-4" />` for the active item. Esc / outside click close the menu and focus returns to the trigger (Base UI defaults). |
| D11 | Search trigger (`GlobalSearch`): remove the inline `SearchPanel` input. Render exactly two triggers that share the same dialog state: (a) icon-only `<Button type="button" variant="ghost" size="icon-sm" className="min-[1440px]:hidden">` with `SearchIcon`, `aria-label={t('open')}`; (b) labelled `<button type="button" className="hidden ... min-[1440px]:inline-flex">` containing `SearchIcon` (aria-hidden), visible text `tc('search')`, and keycaps `Ctrl`/`⌘` + `K` (same kbd styling as SearchPanel, container `aria-hidden`) — **no `aria-label`** so its accessible name is the visible label. Both: `aria-haspopup="dialog"`, `aria-keyshortcuts="Control+K Meta+K"`, `onClick` opens the dialog. Only one trigger is displayed at any width (CSS breakpoint, SSR-safe). Keep the window Ctrl/Cmd+K listener; `isMac` via `useState(false)` + effect on `navigator.userAgent` (same pattern as SearchPanel, avoids hydration mismatch). Dialog content unchanged (`SearchPanel variant="dialog"`, `autoFocus`, `onNavigate` closes, close button). |
| D12 | Active matching helper: `stripLocalePrefix(pathname, locales)` removes a leading `/vi` or `/en` segment only when followed by `/` or end (e.g. `/english` untouched). `isNavItemActive(normalizedPathname, href)` is true on exact match or `normalized === href` / starts with `href + '/'`, EXCEPT `/traders` never matches `/traders/overview` or its subtree; `/traders/overview` matches itself and descendants. `isAnyNavItemActive` maps the same rule over a list. |
| D13 | Cleanup: delete `src/components/shared/layout/sidebar/` (4 files) and `src/lib/stores/app.ts`; remove all imports/references. No dead sidebar code left. |
| D14 | Visual baselines: do **NOT** regenerate snapshots in this batch (explicit approval pending). Desktop `visual.spec.ts` baselines (default viewport 1280, `main` + full-page modal) are expected to differ because `main` grows +272px wide; report this as a known diff. Narrow (640px) baselines are unchanged. |
| D15 | Pre-existing worktree: repo is on branch `feat/strategy-bot-fe` with pre-existing uncommitted strategy-bot work. Do not touch, revert or commit it. Never run `git commit`/`git push`. |

## 3. Responsive layout contract

Base font is 17px (`html { font-size: 17px }`): `h-16` = 68px, `h-14` = 59.5px, `w-8` = 34px,
`px-2` = 8.5px/side, `px-3` = 12.75px/side, `size-4` = 17px, `px-6` = 25.5px/side.
Do not "fix" measured sizes for a 16px root.

Viewport tiers (Tailwind `lg` = 1024px, `xl` = 1280px, arbitrary `min-[1440px]`):

| Tier | Brand | Primary + More | Search trigger | Header | Main |
| ---- | ----- | -------------- | -------------- | ------ | ---- |
| `< 1024` | logo + wordmark | hidden (bottom nav unchanged) | icon-only (34–38px) | `h-14` 59.5px | full width minus mobile padding |
| `1024–1279` | logo only (`w-8` mark) | links `px-2`; More `px-2` | icon-only | `h-16` 68px | +272px vs sidebar |
| `1280–1439` | logo + wordmark | links `px-3`; More `px-3` | icon-only | `h-16` 68px | +272px vs sidebar |
| `>= 1440` | logo + wordmark | links `px-3`; More `px-3` | labelled collapsed-field button (~167px EN / ~181px VI) | `h-16` 68px | +272px vs sidebar |

Measured fit at the lower bound of each desktop tier (VI = longer locale; EN has >= 100px more
slack in every tier):

| Viewport | Interior width | Fixed sum (VI, approx) | Slack (VI) | Slack (EN) |
| -------- | -------------- | ---------------------- | ---------- | ---------- |
| 1024     | 973            | ~953                   | ~20px      | ~103px     |
| 1280     | 1229           | ~1089                  | ~140px     | ~223px     |
| 1440     | 1389           | ~1232                  | ~157px     | ~254px     |

Overflow safety: the primary `<ul>` is `min-w-0 overflow-x-auto` with hidden scrollbar
utilities (`[scrollbar-width:none] [&::-webkit-scrollbar]:hidden`), `whitespace-nowrap`; the
More trigger, search trigger and controls are `shrink-0`. At the measured strings the primary
list must NOT scroll at 1024/1280/1440 in VI or EN (e2e asserts `scrollWidth <= clientWidth`).

Wireframes:

```text
>= 1280 (>= 1440: search trigger shows label + Ctrl K keycaps)
┌───────────────────────────────────────────────────────────────────────────────────────────────┐
│ [A] Arbitrage  Overview  Trader Scanner  Funding Arbitrage  Watchlist  More ▾   [Search Ctrl K] ☾ EN [Connect Wallet] │ 68px
└───────────────────────────────────────────────────────────────────────────────────────────────┘
               └────────── active: text-primary-text + lime notch 2px on bottom hairline ──────────┘

1024–1279 (logo only, icon search; VI fits with ~20px slack)
┌───────────────────────────────────────────────────────────────────────────────────────────────┐
│ [A]  Tổng quan  Máy quét trader  Funding Arbitrage  Danh sách theo dõi  Khác ▾      🔍  ☾ EN [Connect Wallet]  │ 68px
└───────────────────────────────────────────────────────────────────────────────────────────────┘

< 1024 — unchanged mobile header (brand + search icon + controls) + bottom nav 5 items
```

More menu (primitive styling, `bg-elevated`, `border-border`, `rounded-lg`, `shadow-lg`):

```text
┌────────────────────────────┐
│ ⇄  Sao chép giao dịch      │
│ 🤖 Strategy Bot            │
│ ⚙  Cài đặt              ✓  │   ← ✓ = CheckIcon text-primary-text; item has aria-current="page"
└────────────────────────────┘
```

## 4. Component & file contract

### 4.1 New files

**`src/config/navigation.ts`**

```ts
export type NavFeature = 'copyTrade';

export interface NavItem {
  href: string;
  icon: LucideIcon;
  labelKey: string;
  feature?: NavFeature;
  mobilePrimary?: boolean; // true only for scanner in MOBILE_NAV_ITEMS
}

export const PRIMARY_NAV_ITEMS: readonly NavItem[]; // 4 items, D2 order
export const MORE_NAV_ITEMS: readonly NavItem[];    // 3 items, D3 order, copyTrade has feature: 'copyTrade'
export const MOBILE_NAV_ITEMS: readonly NavItem[];  // 5 items: overview, groups, scanner (mobilePrimary), fundingArbitrage, settings

export function stripLocalePrefix(pathname: string, locales: readonly string[]): string;
export function isNavItemActive(normalizedPathname: string, href: string): boolean; // input already normalized
export function isAnyNavItemActive(normalizedPathname: string, items: readonly NavItem[]): boolean;
```

- `stripLocalePrefix`: `new RegExp('^/(vi|en)(?=/|$)')` built from the passed `locales`;
  result `''` becomes `'/'`; `/english/traders` is untouched.
- `isNavItemActive`: `normalized === href || (normalized.startsWith(href + '/') && !(href === '/traders' && normalized.startsWith('/traders/overview')))`.

**`src/components/shared/layout/header/top-nav.tsx`** — `'use client'`, exports `TopNav`
(no props required; optional `className` allowed). `MoreMenu` may be a private component in the
same file.

- Path: `const normalized = stripLocalePrefix(usePathname(), locales)` (`usePathname` from
  `next/navigation`; `locales` from `@/config/i18n`). Translations: `useTranslations('navigation')`.
  Flag: `const { copyTradeEnabled } = useCopyTradeFeature()`.
- `<nav aria-label={t('mainNav')} className="hidden h-full min-w-0 items-stretch lg:flex">`.
- Primary `<ul>`: `flex min-w-0 items-stretch gap-0.5 overflow-x-auto [scrollbar-width:none] [&::-webkit-scrollbar]:hidden`;
  each `<li className="flex">` wraps a next-intl `Link` (`@/i18n/navigation`).
- Link class: active/inactive exactly per D9; include
  `relative inline-flex shrink-0 items-center px-2 text-sm font-medium whitespace-nowrap transition-colors motion-reduce:transition-none focus-visible:ring-focus-ring focus-visible:ring-2 focus-visible:ring-inset focus-visible:outline-none xl:px-3`
  plus active `text-primary-text after:bg-primary-text after:absolute after:inset-x-2 after:bottom-0 after:h-0.5 after:content-[''] xl:after:inset-x-3`
  or inactive `text-text-secondary hover:bg-interactive-hover hover:text-foreground`.
- `visibleMoreItems = MORE_NAV_ITEMS.filter((item) => item.feature !== 'copyTrade' || copyTradeEnabled)`.
- More trigger + content + items exactly per D10 (icons not in primary links, only in the menu).

### 4.2 Modified files

- **`src/components/shared/layout/header/index.tsx`**
  - `<header className="bg-surface border-border-subtle flex h-14 items-center gap-2 border-b px-3 lg:h-16 lg:px-6">`
  - Brand `Link href="/"`: `aria-label={t('appName')}`, `className="flex shrink-0 items-center gap-2"`, logo mark unchanged (`bg-primary text-primary-foreground flex h-8 w-8 items-center justify-center rounded-md`, letter `A`), wordmark `<span className="text-base font-semibold lg:hidden lg:text-lg xl:inline">{t('appName')}</span>` (hidden ONLY at 1024–1279).
  - `<TopNav />`.
  - `<div className="flex min-w-0 flex-1 items-center justify-end"><GlobalSearch /></div>`.
  - Right controls wrapper unchanged content/classes (`flex shrink-0 items-center gap-1 lg:gap-2`; `ThemeToggle` inside `hidden sm:block`; `.preserve-control-size.language-switcher` `LanguageSwitcher`; `ConnectWalletButton`).
  - Remove the old `mx-2 mx-4` inline-search wrapper and the `lg:hidden` brand class.
- **`src/components/shared/search/global-search.tsx`**
  - Per D11. Keep `'use client'`, Ctrl/Cmd+K effect, `Dialog`/`DialogContent`/`DialogTitle`
    + `SearchPanel variant="dialog"` block unchanged. Remove `<SearchPanel variant="inline" />`
    and the `SearchPanel` import only if still needed (dialog keeps it).
  - Labelled button visual: `h-9 shrink-0 items-center gap-2 rounded-lg border border-border px-3 text-sm text-text-muted transition-colors hover:bg-interactive-hover hover:text-foreground focus-visible:ring-focus-ring focus-visible:ring-2 focus-visible:outline-none motion-reduce:transition-none whitespace-nowrap` (+ `hidden min-[1440px]:inline-flex`). Keycap `<kbd>` style copied from `search-panel.tsx` (h-5, min-w-5, rounded, border, `bg-surface-secondary`, `text-[11px] font-medium`). Wrap keycaps in `<span aria-hidden>` with `ml-2`/`ml-3`.
  - Icon-only mobile button keeps `variant="ghost"` `size="icon-sm"`; change `lg:hidden` to `min-[1440px]:hidden`, add `aria-haspopup="dialog"` + `aria-keyshortcuts="Control+K Meta+K"`, remove from any wrapper that would hide it at lg.
- **`src/components/shared/layout/app-layout.tsx`**
  - `<div className="flex h-dvh flex-col overflow-hidden">` -> `<Header />` -> session-expired banner (unchanged) -> `<main className="flex-1 overflow-y-auto p-4 pb-[calc(var(--bottom-nav-height)+var(--safe-area-bottom)+1rem)] lg:p-6 lg:pb-6">{children}</main>` -> `<MobileBottomNav />` -> `<ConnectWalletModal />`.
  - Remove desktop sidebar wrapper, `Sheet`/`SheetContent`/`SheetTitle`, `Sidebar`, `useAppStore`, and the now-unused `t('menu')` usage; keep `useTranslations('common')` for `sessionExpired`/`dismiss` and `Button`.
- **`src/components/shared/layout/mobile-bottom-nav.tsx`**
  - Replace local `NAV_ITEMS` + `isActivePath` with `MOBILE_NAV_ITEMS`, `locales`, `stripLocalePrefix`, `isNavItemActive`; UI/classes/aria unchanged (`primary` from `item.mobilePrimary`).
- **`src/messages/en.json`** / **`src/messages/vi.json`**
  - Add `"more": "More"` / `"more": "Khác"` inside `navigation` (same place, 2-space formatting, no duplicate keys).
- **`docs/test-cases.md`**
  - New section `## Top Navigation (D3: one-row + More) — 2026-12-21` with coverage summary,
    unit cases, E2E table (TN-01..TN-06), notes/changelog.
  - Global Search section: update `GS-E2E-01`, `GS-E2E-02`, `GS-E2E-04`, `GS-E2E-05` wording from
    inline input to dialog-via-trigger; update unit count for `global-search.test.tsx` if changed;
    add changelog line.
  - `COPY-FLAG-01` row: replace "sidebar hides/shows copy trade after flags refetch" with
    "top nav More menu hides/shows copy trade after flags refetch".
  - Changelog bullet for this feature (what changed, tests run).

### 4.3 Deleted files

- `src/components/shared/layout/sidebar/index.tsx`
- `src/components/shared/layout/sidebar/sidebar-nav.tsx`
- `src/components/shared/layout/sidebar/sidebar-header.tsx`
- `src/components/shared/layout/sidebar/sidebar-footer.tsx`
- `src/lib/stores/app.ts` (used only by `app-layout.tsx`; Sheet never had an opener)
- Verify with grep across `src/` and `tests/` for `layout/sidebar`, `stores/app`, `useAppStore`,
  `sidebarOpen`, `toggleSidebar` -> zero matches.

### 4.4 Out of scope / must not change

- `src/components/shared/search/search-panel.tsx` (leave both variants in place; `inline` just
  becomes unused).
- `LanguageSwitcher`, `ThemeToggle`, `ConnectWalletButton`, `SearchPanel` dialog behavior,
  all hooks/services/types/API calls, `src/i18n/**`.
- Visual snapshot files; `plans/supervisor/**`; `plans/top-nav-d3/contract.md`; any
  `go_be_arbitrage/**` file; pre-existing uncommitted strategy-bot files.

## 5. Tests contract

### 5.1 Unit (vitest include: `tests/unit/**/*.test.{ts,tsx}`)

**New `tests/unit/config/navigation.test.ts`**

1. Config arrays: `PRIMARY_NAV_ITEMS` length 4, exact order/hrefs/labelKeys; `MORE_NAV_ITEMS`
   length 3 in order with `copyTrade` carrying `feature: 'copyTrade'`; `MOBILE_NAV_ITEMS` length 5
   with `scanner` `mobilePrimary: true`; all hrefs unique.
2. `stripLocalePrefix`: `/en/traders` -> `/traders`; `/vi` -> `/`; `/vi/groups/g1` -> `/groups/g1`;
   `/english/traders` unchanged; `/traders` unchanged; `/strategy-bot/abc` unchanged.
3. `isNavItemActive`: exact matches; nested (`/traders/0xabc` vs `/traders`,
   `/strategy-bot/123` vs `/strategy-bot`, `/groups/g1` vs `/groups`,
   `/funding-arbitrage/x` vs `/funding-arbitrage`); `/traders/overview` and
   `/traders/overview/account/whale` -> `overview` true, `scanner` false; unrelated false;
   `/` false for all.
4. `isAnyNavItemActive` over `MORE_NAV_ITEMS`: `/strategy-bot/123`, `/settings`, `/copy-trade/abc`
   true; `/traders` false.

**New `tests/unit/components/top-nav.test.tsx`**

Mock pattern like `tests/unit/components/global-search.test.tsx`: wrap in
`NextIntlClientProvider` (en), mock `@/i18n/navigation` `Link` -> `<a href={href} {...rest}>`,
mock `next/navigation` `usePathname` per case (include a locale-prefixed path to exercise
stripping), mock `@/hooks/use-feature-flags` `useCopyTradeFeature`.

1. Renders 4 primary links with labels + hrefs; active route has `aria-current="page"` only on
   the matching link.
2. More trigger renders label "More"; `data-active="false"` on `/en/traders/overview`; opens
   (click / keyboard) and shows 3 `menuitem`s: Copy trade, Strategy Bot, Settings.
3. On `/en/strategy-bot/abc`: trigger `data-active="true"`; opened menu shows Strategy Bot
   `menuitem` with `aria-current="page"`.
4. Flag off (`copyTradeEnabled: false`): menu has 2 `menuitem`s (Strategy Bot, Settings), no
   Copy trade; flag on/pending -> 3.
   (If Base UI portal/menu interaction is unreliable in jsdom, keep static/trigger assertions in
   unit and cover menu open/close in E2E; report which in the checkpoint.)

**Update `tests/unit/components/global-search.test.tsx`**

- Keep all `SearchPanel` tests unchanged.
- Existing `opens the search dialog from the mobile search icon` must still pass (unique
  `Open search` button name).
- Add: labelled trigger with accessible name `Search` opens the same dialog (placeholder input
  inside dialog); before opening, no inline `combobox` is rendered (`queryByRole('combobox')`
  is null); keep the Ctrl+K dialog test.

### 5.2 E2E

**New `tests/e2e/top-navigation.spec.ts`** (mock auth like `trader-overview.spec.ts`:
localStorage tokens + `/api/v1/auth/me` + `/api/v1/auth/refresh`; mock
`**/api/v1/public/features` (`{ success: true, data: { copy_trade_enabled: true|false } }`);
add minimal page mocks so navigation targets render without console errors — reuse mock shapes
from `strategy-bot.spec.ts` / `settings-auth.spec.ts` where needed). Set viewport explicitly
per test with `page.setViewportSize`.

- **TN-01 — 1280px EN, one-row chrome & active link**: open `/en/traders/overview`; visible:
  links `Overview`, `Trader Scanner`, `Funding Arbitrage`, `Watchlist`, button `More`; Overview
  link has `aria-current="page"`; no `aside` element on the page; click `Trader Scanner` -> URL
  `/en/traders`, its link gets `aria-current="page"` and Overview loses it; header height
  <= 80px; no vertical second nav row; primary nav list `scrollWidth <= clientWidth`; no page
  horizontal overflow (`document.documentElement.scrollWidth <= window.innerWidth`).
- **TN-02 — More menu navigation (keyboard + pointer)**: flag on; from overview open `More`
  button -> 3 `menuitem`s; click `Strategy Bot` -> URL `/en/strategy-bot`; More trigger has
  `data-active="true"`; reopen More -> Strategy Bot `menuitem` has `aria-current="page"`; press
  `Escape` -> menu closes and focus returns to the More trigger; reopen with keyboard (focus
  trigger, `Enter`), `ArrowDown` + `Enter` navigates to another More destination (e.g.
  Settings).
- **TN-03 — Copy trade flag in More menu**: flag off -> open More -> 2 `menuitem`s, no
  `Copy trade` (count 0); flag on (separate test or reload) -> `Copy trade` `menuitem` present.
- **TN-04 — 1024px VI compact tier**: open `/vi/traders/overview`; brand wordmark hidden (brand
  link accessible name still `Arbitrage`); 4 primary links + `Khác` visible; header height
  <= 80px; primary nav list `scrollWidth <= clientWidth` (no scroll); no page horizontal
  overflow.
- **TN-05 — 1440px labelled search trigger**: open `/en/traders/overview` at 1440x900; button
  `Search` (labelled trigger) visible; `Open search` icon button hidden; click `Search` ->
  dialog with placeholder `Search wallets and markets...`; Escape closes; `Control+K` opens
  dialog again.
- **TN-06 — 390px mobile unchanged**: open `/en/traders/overview` at 390x844; exactly one
  visible `navigation` named `Main navigation` (the bottom nav) containing links Overview,
  Watchlist, Trader Scanner, Funding Arbitrage, Settings; top nav links (e.g. `More`) hidden;
  header shows brand link and `Open search` button; no page horizontal overflow.

**Update existing E2E**

- `tests/e2e/global-search.spec.ts`: remove every dependency on the desktop inline input.
  `gotoScanner` must wait for the header search trigger (`getByRole('button', { name: 'Open search' })`
  at the default 1280 viewport). Test 1 (rename to dialog flow): open dialog via the header
  trigger, fill/select inside `getByRole('dialog')`, assert redirect + recent search (reopen
  dialog and focus its input to see `Recent searches`). Test 3 (empty/error): open dialog via
  trigger, use dialog input. Test 2 (Ctrl+K) stays.
- `tests/e2e/trader-overview.spec.ts`: rename `navigates to scanner via sidebar` ->
  `navigates to scanner via top navigation`; keep link click; add `aria-current="page"`
  assertion before/after if simple.
- `tests/e2e/copy-trade.spec.ts` (`shows disabled state and skips copy API when the flag is
  off`, ~line 604): replace `getByRole('link', { name: 'Copy trade' })` count 0 with: open the
  More menu, then assert `getByRole('menuitem', { name: 'Copy trade' })` count 0 (the old
  assertion would pass vacuously because menu items are not mounted while closed).
- Do not edit: `accessibility.spec.ts`, `keyboard.spec.ts`, `i18n-switch.spec.ts` — re-run them.
  `keyboard.spec.ts` expects the 640/375 header search control to be labelled `Open search`
  (not `Search`).
- Visual: do NOT run `--update-snapshots`; desktop baselines are expected to differ (D14).

## 6. Verification commands

Run from `D:\Code projects\FE_arbitrage` (PowerShell):

```powershell
pnpm type-check
pnpm lint
pnpm vitest run tests/unit/config/navigation.test.ts tests/unit/components/top-nav.test.tsx tests/unit/components/global-search.test.tsx tests/unit/lib/messages-parity.test.ts
pnpm exec prettier --check <changed ts/tsx/json/md files>
$env:PW_PORT='3000'; pnpm exec playwright test tests/e2e/top-navigation.spec.ts tests/e2e/global-search.spec.ts tests/e2e/trader-overview.spec.ts tests/e2e/copy-trade.spec.ts tests/e2e/accessibility.spec.ts tests/e2e/keyboard.spec.ts
```

- E2E reuses the running dev server on port 3000 (`PW_PORT=3000`, as noted in
  `docs/test-cases.md`); BE `:8080` + FE `:3000` are expected to be up.
- If E2E is blocked by environment (servers unreachable, lock), report `ENV-BLOCKED` with the
  raw error; type-check, lint, prettier, targeted unit must still pass.
- `pnpm lint` must have 0 errors and no new warnings (pre-existing warnings allowed).
- Report (in the impl checkpoint) any E2E case that failed or was skipped with raw output.

## 7. Acceptance criteria

1. Desktop has no sidebar (`aside` absent) and no second nav row; header is one row:
   56px mobile, 68px at >= 1024.
2. >= 1024: 4 primary text links + `More` trigger visible; main content spans full width
   (+272px vs before); no horizontal page overflow at 1024/1280/1440 in VI and EN; primary
   list does not scroll at 1024 VI.
3. Active destination shows `aria-current="page"` + primary-text + 2px lime notch; hover is flat
   `interactive-hover` + foreground text; focus ring visible; states never color-only.
4. `More` opens a menu with Copy trade (flag-gated), Strategy Bot, Settings as real links;
   active child marks the trigger (`data-active="true"`) and the menu item (`aria-current` +
   check icon); Esc closes and returns focus to the trigger; keyboard can open and navigate.
5. Below 1024: mobile header + bottom nav 5 items unchanged; brand clickable home link with
   accessible name at all widths; wordmark hidden only at 1024–1279.
6. Search: no inline input on desktop; icon-only trigger < 1440, labelled trigger >= 1440; both
   open the existing dialog; Ctrl/Cmd+K works; exactly one trigger visible per width.
7. `navigation.more` added in both en/vi; parity test green; no other new/changed keys.
8. `src/components/shared/layout/sidebar/**` and `src/lib/stores/app.ts` deleted with zero
   remaining references.
9. Verification commands in §6 pass (E2E env-blocked is reported, not hidden); docs updated;
   no commit/push; no snapshot updates; pre-existing strategy-bot changes untouched.

## 8. Risks / notes

- **Base UI link items**: `DropdownMenuItem render={<Link ... />}` must produce a menuitem link
  that navigates on click and Enter/Space and closes the menu. If it fails typing or behavior,
  fallback to `onClick={() => router.push(item.href)}` on the `DropdownMenuItem` (pattern of
  `LanguageSwitcher`) and report the fallback; E2E TN-02 covers this.
- **1024px VI slack is ~20px**; do not add extra padding/gaps in the lg tier. The primary list
  has `overflow-x-auto` as a silent fallback; TN-04 asserts it is not needed.
- **Two search triggers in DOM** (one `display:none` via CSS): give them distinct accessible
  names (`Open search` icon button vs visible `Search`/`Tìm kiếm` label) so unit tests in jsdom
  never hit duplicate roles.
- **Global search unit test** `opens the search dialog from the mobile search icon` relies on
  the unique `Open search` name.
- **`keyboard.spec.ts`** at 640/375 asserts the header search control is not named `Search`;
  keep `Open search` for the icon-only trigger.
- **Expected visual diffs**: 7 desktop PNG baselines in `tests/e2e/visual.spec.ts-snapshots/`
  (main width changes by +272px; header height unchanged). Regenerate only with explicit human
  approval in a later batch.
- **Pre-existing uncommitted files** (strategy-bot feature) are in the same working tree;
  `git diff --stat` in the checkpoint should list only this feature's paths on top of them.

## 9. Task queue

See `FE_arbitrage/plans/top-nav-d3/queue.md` (batch 1: FE implementation; batch 2: QA after
orchestrator verification).

## 10. Version

- **v1.0 — 2026-12-21** — initial freeze (approved). FE-only; No API changes; no mock/conformance.
