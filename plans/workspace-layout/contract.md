# Strategy Workspace Layout (customizable grid + trading tabs) — FE Contract v1.0

> **Status:** Approved / frozen (FE-only; no BE/API change)
> **Date:** 2026-12-25
> **Canonical:** `go_be_arbitrage/plans/workspace-layout/contract.md`
> **Mirror:** `FE_arbitrage/plans/workspace-layout/contract.md` (byte-identical, same SHA-256)
> **Change control:** human approval + version bump + mirror sync.
> **Workspace docs (FE only):** `FE_arbitrage/plans/workspace-layout/{queue.md,sessions.md,checkpoints.md,dispatch-fe-batch1.md}`

## 1. Goal

Turn `/strategy-bot/workspace` into a Binance-Futures-style customizable panel canvas, and add the
trading tabs panel inside it.

1. **Grid canvas**: the workspace is a 12-column grid that fills the desktop viewport. Panels
   (cards) can be **dragged by their header** to change position, **resized by edge/corner
   handles**, **closed** via a header `×`, and **re-added** from an "Add panel" menu. The layout
   is persisted in `localStorage` and can be reset to default.
2. **Trading panel**: a new panel content with 6 tabs like the Binance positions module —
   `Positions (0)`, `Open Orders (0)`, `Order History`, `Trade History`,
   `Transaction History`, `Position History` — each tab showing its column header row plus an
   empty-state line (UI shell only, no API data). At the far right of the tab row: two disabled
   buttons `Paper Trade` and `Bot`.
3. **Mobile (< 1024px)**: panels stack vertically in saved layout order (no drag/resize),
   add/close/reset still work.
4. **No API / BE / WS change.** Layout persistence is local only. No mock/conformance artifacts.

## 2. Decisions (frozen, human-confirmed 2026-12-25)

| ID  | Decision |
| --- | -------- |
| D1  | Layout engine: **`react-grid-layout@3.1.0`** (worker runs `pnpm add react-grid-layout@3.1.0` in `FE_arbitrage`; transitive `react-draggable@5`, `react-resizable@5` come with it). Read the installed package README/types after install — v3 API may differ from v1 examples; adapt code to the installed API while preserving every behavior in this contract. If the package is unusable with React 19 (import crash / cannot render / cannot satisfy required behaviors), **stop and report `BLOCKED`** with the raw error; do NOT hand-roll another layout engine. |
| D2  | Grid: 12 columns (`GRID_COLS=12`), virtual row count `GRID_ROWS=12`, gap `GRID_GAP=12` px (`margin=[12,12]`, `containerPadding=[0,0]`). Row height on desktop is derived from the measured canvas height: `rowHeight = max(32, floor((canvasHeight - 11*12) / 12))`; canvas scrolls vertically when content is taller. |
| D3  | Panel catalog (exactly 5 types, all **singleton**, no other panels): `chart`, `variableConfig`, `trading`, `paperTrade`, `bot`. |
| D4  | Catalog geometry (grid cells, `w×h`, min `minW×minH`): `chart` 8×8 (min 5×5, default add 8×8); `variableConfig` 4×8 (min 3×4, add 4×8); `trading` 8×4 (min 4×3, add 8×4); `paperTrade` 4×4 (min 3×3, add 4×4); `bot` 4×4 (min 3×3, add 4×4). |
| D5  | Default layout (4 panels, mirrors the current 4 regions): `chart {x:0,y:0,w:8,h:8}`, `variableConfig {x:8,y:0,w:4,h:8}`, `trading {x:0,y:8,w:8,h:4}`, `bot {x:8,y:8,w:4,h:4}`. `paperTrade` is not in the default layout; it is only added via the Add panel menu. Panel id `i` = panel type. |
| D6  | Panel titles: `chart` → `workspacePanelChart`; `variableConfig` → existing `workspaceConfigTitle`; `trading` → `workspacePanelTrading`; `paperTrade` → `workspacePanelPaperTrade`; `bot` → `workspacePanelBot`. `paperTrade` and `bot` panel bodies show centered muted text `workspacePanelComingSoon`. `variableConfig` body stays empty (as today). |
| D7  | Drag: mouse/pointer drag by the panel header (`.workspace-panel-drag`, cursor grab/grabbing). Closing button and other interactive header controls carry `.workspace-panel-no-drag` and are passed as RGL `draggableCancel`. RGL config: vertical compaction, `allowOverlap=false`, `preventCollision=false`, `resizeHandles` = all 8 edges/corners where the installed API allows. |
| D8  | Keyboard alternative (desktop): the panel header is focusable (`tabIndex=0`, `role="group"`, `aria-label={t('workspacePanelHeaderLabel', {title})}`). Arrow keys move the panel 1 cell (`movePanel(type, dx, dy)`); `Shift`+arrow keys resize by 1 cell (`resizePanel(type, dw, dh)`). `ArrowRight`→dx+1 (or dw+1), `ArrowLeft`→dx-1 (dw-1), `ArrowDown`→dy+1 (dh+1), `ArrowUp`→dy-1 (dh-1). Keyboard edits are **rejected (no-op)** when they would leave the grid bounds (`x<0`, `x+w>12`, `y<0`), go below `minW/minH`, or overlap another panel. |
| D9  | Store: zustand + `persist` (`name: 'hyperscan.workspace.layout'`, `version: 1`, localStorage, SSR-safe storage wrapper like `src/lib/stores/theme.ts`). Only `panels` is persisted. Persisted/corrupt data is always passed through `normalizePanels` on merge. |
| D10 | `normalizePanels(input: unknown)` rules: non-array → default panels; keep only entries whose `i` is a known `PanelType` (first occurrence wins, later duplicates dropped); coerce `x,y,w,h` with `Math.floor` and finite-number check else drop entry; clamp `w` to `[minW, 12]`, `h` to `[minH, 24]`, `x` to `[0, 12-w]`, `y` to `[0, 96]`; then resolve overlaps deterministically in input order by pushing a later item down (`y = max bottom of accepted items it overlaps`) until it overlaps nothing; if result is empty → default panels. |
| D11 | `findFreeSlot(panels, type)`: scan `y` from `0` to `maxBottom(panels)` inclusive, `x` from `0` to `12 - defaultW`; return the first `(x,y)` whose `defaultW×defaultH` rect is inside columns and overlaps no panel; if none, return `{x:0, y:maxBottom(panels)}`. |
| D12 | Store actions: `addPanel(type)` (no-op if already present; uses `findFreeSlot`), `removePanel(type)` (no-op if absent or `panels.length <= 1`), `applyLayout(layout)` (accepts RGL items `{i,x,y,w,h}[]`; maps `i`→type; runs `normalizePanels`; no-op if deep-equal to current panels), `movePanel(type, dx, dy)`, `resizePanel(type, dw, dh)`, `resetLayout()` (default panels). |
| D13 | Toolbar above the canvas, right-aligned: `Add panel` (`Button variant="outline" size="sm"`, PlusIcon; opens `DropdownMenu` listing catalog types **not currently placed**, in catalog order; selecting one calls `addPanel`; trigger disabled when all 5 are placed) and `Reset layout` (`Button variant="ghost" size="sm"`, RotateCcwIcon; calls `resetLayout`). |
| D14 | Panel chrome (`WorkspacePanel`): root `<section aria-labelledby>` card `bg-surface border-border-subtle rounded-xl border` with a `h-9` header row: title `<h2 class="text-text-secondary min-w-0 flex-1 truncate text-xs font-semibold">` + close button (`×`, `XIcon size-3.5`, `aria-label={t('workspaceClosePanel', {title})}`, class `workspace-panel-no-drag`, icon button `size-7`, muted → hover `interactive-hover`/`text-text-primary`, focus ring; `disabled` when `panels.length <= 1`). Body wrapper `min-h-0 flex-1 overflow-hidden`. |
| D15 | Trading panel is the same UI shell decided earlier (tabs + 2 disabled buttons), embedded as the `trading` panel body. Fully i18n'd; counts shown as `(0)` inside the label for `Positions` and `Open Orders` only; other 4 tabs have no count. |
| D16 | `Paper Trade` (variant `default`) and `Bot` (variant `outline`) buttons in the trading tab row are native `disabled`, `size="sm"`, no `onClick`; each wrapped in a `<span>` with `title={t('workspacePanelComingSoon')}` (disabled buttons have `pointer-events-none`). No tooltip primitive needed. |
| D17 | Mobile/narrow (`< 1024px`, matchMedia): no RGL; render panels as a vertical stack sorted by `(y, x)` using the same `WorkspacePanel` chrome without drag class/tabIndex/keyboard/resize handles. Body heights per type: `chart h-[420px]`, `variableConfig h-32`, `trading h-[320px]`, `paperTrade h-40`, `bot h-40`. Toolbar, close (same rule) and Add/Reset still work. Desktop switch = `window.matchMedia('(min-width: 1024px)').matches`; if `matchMedia` is unavailable (jsdom), treat as desktop (`true`). |
| D18 | Page integration: `workspace/page.tsx` keeps all data hooks (venues/pairs/klines) and builds the chart panel content (pair search + timeframes + refresh toolbar, plus the existing loading/error/empty/chart body) as `chartContent: React.ReactNode`; it renders `<WorkspaceGrid chartContent={...} />` inside a flex-column root `lg:h-[calc(100dvh-4rem-3rem)] lg:min-h-[520px]` (h1 `sr-only` stays). Page loads `WorkspaceGrid` with `next/dynamic` + `ssr: false` (same pattern as `PriceChart`) to avoid localStorage/RGL hydration mismatch. |
| D19 | Chart panel body: `chartContent` is a `<div className="flex h-full min-h-0 flex-col">` containing the toolbar row (existing classes) and the chart body wrapper (`relative min-h-0 flex-1 overflow-hidden px-2 pt-2 pb-1`). `PriceChart` already uses `autoSize: true`, so it resizes with the panel. |
| D20 | No commits/pushes. Visual snapshots are NOT regenerated. Pre-existing uncommitted files in `FE_arbitrage` (strategy-bot, top-nav work) must not be touched or reverted. |

## 3. Wireframe / layout

```text
Desktop (>= 1024px): page root flex column, height = 100dvh - header - padding (min 520px)
┌──────────────────────────────────────────────────────────────────────────┬───────────────────┐
│                              chart (8×8)                                 │ variableConfig    │
│  [Search venue or pair ▾] [15m][1h][4h][1d]                        [⟳]   │       (4×8)       │
│  ┌────────────────────────────────────────────────────────────────────┐  │                   │
│  └────────────────────────────────────────────────────────────────────┘  │                   │
├──────────────────────────────────────────────────────────────────────────┼───────────────────┤
│                              trading (8×4)                               │      bot (4×4)    │
│ [Positions (0)] [Open Orders (0)] Order History Trade History Transact…  │  Coming soon.     │
│ Symbol  Size  Entry Price  Break Even Price  Mark Price  Liq.Price  …    │                   │
│                         No open positions.                               │                   │
└──────────────────────────────────────────────────────────────────────────┴───────────────────┘
  ↑ 12-col grid, 12px gaps; above the canvas right-aligned toolbar: [+ Add panel] [↺ Reset layout]
```

Trading tab row: left = tabs in a horizontally scrollable strip (hidden scrollbar, buttons
`shrink-0 whitespace-nowrap`); right = `[Paper Trade] [Bot]` disabled, `shrink-0`, outside the
scroll area, `pl-2` gap. Active tab = filled pill `bg-surface-tertiary text-text-primary`;
inactive = `text-text-muted` + hover `bg-interactive-hover hover:text-text-primary`.

Tab column sets (exact order; `L` = left aligned, `R` = right aligned):

| Tab | Columns |
| --- | ------- |
| positions | Symbol L · Size R · Entry Price R · Break Even Price R · Mark Price R · Liq. Price R · Margin Ratio R · Unrealized PnL R |
| openOrders | Symbol L · Type L · Side L · Price R · Size R · Filled R · Status L · Time L |
| orderHistory | Symbol L · Type L · Side L · Price R · Size R · Filled R · Status L · Time L |
| tradeHistory | Symbol L · Side L · Price R · Size R · Fee R · Realized PnL R · Time L |
| transactionHistory | Time L · Type L · Asset L · Amount R · Balance R · Status L |
| positionHistory | Symbol L · Side L · Size R · Entry Price R · Exit Price R · Realized PnL R · Opened L · Closed L |

## 4. File / code contract

### 4.1 New files

**`src/lib/workspace-layout/layout.ts`** (pure, no React/store imports):

```ts
export const WORKSPACE_LAYOUT_STORAGE_KEY = 'hyperscan.workspace.layout';
export const GRID_COLS = 12;
export const GRID_ROWS = 12;
export const GRID_GAP = 12;
export const MIN_ROW_HEIGHT = 32;

export type PanelType = 'chart' | 'variableConfig' | 'trading' | 'paperTrade' | 'bot';
export const PANEL_TYPES: readonly PanelType[]; // catalog order: chart, variableConfig, trading, paperTrade, bot

export interface PanelCatalogEntry {
  type: PanelType;
  titleKey: string;   // strategyBot i18n key (D6)
  defaultW: number;
  defaultH: number;
  minW: number;
  minH: number;
}
export const PANEL_CATALOG: Record<PanelType, PanelCatalogEntry>; // D4 values

export interface WorkspacePanel {
  i: PanelType;
  x: number;
  y: number;
  w: number;
  h: number;
}

export const DEFAULT_PANELS: readonly WorkspacePanel[]; // D5
export function createDefaultPanels(): WorkspacePanel[]; // deep copy

export function normalizePanels(input: unknown): WorkspacePanel[];          // D10
export function findFreeSlot(
  panels: readonly WorkspacePanel[],
  type: PanelType,
): { x: number; y: number };                                                // D11

export function movePanelRect(
  panels: readonly WorkspacePanel[],
  type: PanelType,
  dx: number,
  dy: number,
): WorkspacePanel[] | null; // null when no-op/rejected (bounds, min, overlap); else new array (others untouched)

export function resizePanelRect(
  panels: readonly WorkspacePanel[],
  type: PanelType,
  dw: number,
  dh: number,
): WorkspacePanel[] | null; // clamp w to [minW, 12-x], h to [minH, 24]; null if unchanged or overlaps
```

Overlap rule: two rects overlap iff `ax < bx+bw && ax+aw > bx && ay < by+bh && ay+ah > by`. Moving
by keyboard does NOT push other panels; it either succeeds into an empty target rect or returns
`null`. `y` has no upper bound for move/resize (only `normalizePanels` clamps to 96).

**`src/lib/stores/workspace-layout.ts`**:

```ts
export interface WorkspaceLayoutState {
  panels: WorkspacePanel[];
  addPanel: (type: PanelType) => void;
  removePanel: (type: PanelType) => void;
  applyLayout: (layout: ReadonlyArray<{ i: string; x: number; y: number; w: number; h: number }>) => void;
  movePanel: (type: PanelType, dx: number, dy: number) => void;
  resizePanel: (type: PanelType, dw: number, dh: number) => void;
  resetLayout: () => void;
}
export const useWorkspaceLayoutStore: UseBoundStore<StoreApi<WorkspaceLayoutState>>;
```

Initial state `panels: createDefaultPanels()`. `persist` options per D9; safe storage wrapper
identical in shape to `theme.ts` (localStorage when `window` exists, no-op storage on server);
`merge` runs `normalizePanels((persisted as {panels?: unknown})?.panels)` over the current state.
`applyLayout` maps `i` → `PanelType` (unknown `i` dropped by `normalizePanels`), no-ops when the
normalized result deep-equals current `panels` (relaxed/roundtripped RGL layout must not loop).
`movePanel`/`resizePanel` use the helpers and no-op on `null`.

**`src/app/[locale]/(protected)/strategy-bot/workspace/_components/workspace-trading-panel.tsx`**
(`'use client'`, exports `WorkspaceTradingPanel`, no props):

- Root `<div className="flex h-full min-h-0 flex-col">`.
- Header row `<div className="flex items-center gap-2 px-2 pt-2">`:
  - scroll strip `<div role="tablist" aria-label={t('workspaceTradingTabsLabel')} className="flex min-w-0 flex-1 items-center gap-1 overflow-x-auto [scrollbar-width:none] [&::-webkit-scrollbar]:hidden">`.
  - six tab buttons (`type="button"`, `role="tab"`, `id="workspace-trading-tab-{id}"`,
    `aria-controls="workspace-trading-panel-{id}"`, `aria-selected`, roving `tabIndex` active=0
    else -1, `onClick`, `onKeyDown` handling ArrowLeft/ArrowRight/Home/End + focusing the new
    tab). Class: `inline-flex shrink-0 items-center rounded-md px-2.5 py-1.5 text-xs font-medium whitespace-nowrap transition-colors motion-reduce:transition-none focus-visible:ring-2 focus-visible:ring-focus-ring focus-visible:outline-none` + active `bg-surface-tertiary text-text-primary` / inactive `text-text-muted hover:bg-interactive-hover hover:text-text-primary`.
  - labels: `positions` → `${t('workspaceTabPositions')} (0)`, `openOrders` →
    `${t('workspaceTabOpenOrders')} (0)`, others plain label.
  - right actions `<div className="flex shrink-0 items-center gap-1.5 pl-2">` with the two
    disabled buttons (D16). `Paper Trade` uses `workspacePanelPaperTrade`, `Bot` uses
    `workspacePanelBot`.
- Tab panel `<div role="tabpanel" id="workspace-trading-panel-{tab}" aria-labelledby="workspace-trading-tab-{tab}" className="min-h-0 flex-1 overflow-auto">`:
  - `<table className="w-full border-collapse text-xs">`; `<thead>` with sticky row
    (`sticky top-0 z-10 bg-surface`), each `<th>` `text-text-muted px-3 py-2 font-medium whitespace-nowrap` + `text-left` or `text-right` per table above; `<tbody>` renders one row
    `<tr><td colSpan={cols.length} className="text-text-muted px-3 py-8 text-center text-sm">{emptyText}</td></tr>`.
  - Empty-state keys per tab: `positions`→`workspaceEmptyPositions`,
    `openOrders`→`workspaceEmptyOpenOrders`, `orderHistory`→`workspaceEmptyOrderHistory`,
    `tradeHistory`→`workspaceEmptyTradeHistory`,
    `transactionHistory`→`workspaceEmptyTransactionHistory`,
    `positionHistory`→`workspaceEmptyPositionHistory`.
  - Column label keys in the table rows: `workspaceCol*` (see §4.3).

**`.../workspace/_components/workspace-panel.tsx`** (`'use client'`, exports `WorkspacePanel`):

```ts
interface WorkspacePanelProps {
  type: PanelType;
  title: string;
  desktop: boolean;        // true => drag class, tabIndex/role/keyboard, cursor
  canClose: boolean;
  onClose: () => void;
  children: React.ReactNode;
  className?: string;      // root section extra classes (RGL wrapper already injected on parent div)
  bodyClassName?: string;  // mobile fixed heights; desktop omits/uses default
}
```

- Implements D14/D8/D16. Title id: `workspace-panel-title-{type}`; `<section aria-labelledby>`.
  Header: `<div>` with classes `border-border-subtle flex h-9 shrink-0 items-center gap-2 border-b pr-1 pl-3`; when `desktop === true` add `workspace-panel-drag cursor-grab touch-none select-none active:cursor-grabbing focus-visible:ring-2 focus-visible:ring-focus-ring focus-visible:outline-none`, `tabIndex={0}`, `role="group"`, `aria-label={t('workspacePanelHeaderLabel', { title })}`,
  `onKeyDown` → store `movePanel`/`resizePanel` (`preventDefault` on handled keys). Header is NOT
  a nested interactive per WAI (it is a `div role="group"` with tabIndex; close button inside is
  excluded from drag via `workspace-panel-no-drag`). Close button per D14.
- Body `<div className={cn('min-h-0 flex-1 overflow-hidden', bodyClassName)}>{children}</div>`.
- Uses `useTranslations('strategyBot')` and `useWorkspaceLayoutStore` action selectors.

**`.../workspace/_components/workspace-grid.tsx`** (`'use client'`, exports `WorkspaceGrid`):

```ts
interface WorkspaceGridProps {
  chartContent: React.ReactNode; // toolbar + chart body, flex column, fills panel body
}
```

- Root `<section aria-label={t('workspaceGridLabel')} className="flex min-h-0 flex-1 flex-col gap-3">`.
- Toolbar per D13 (`DropdownMenu` primitives from `@/components/ui/dropdown-menu`, pattern as in
  `header/top-nav.tsx`). Addable types = `PANEL_TYPES.filter((type) => !panels.some(p => p.i === type))`.
- Desktop (`isDesktop` per D17):
  - Outer `<div ref={canvasRef} className="relative min-h-0 flex-1 overflow-y-auto">`; measure
    width+height with `useElementSize<HTMLDivElement>(canvasRef)`; render the RGL grid only when
    `width > 0`; `rowHeight` per D2. Pass the measured `width` to RGL (`GridLayout` `width` prop,
    or the installed v3 equivalent).
  - RGL config per D7/D1. Direct RGL children: `<div key={type} className="min-h-0 min-w-0"><WorkspacePanel .../></div>`
    so RGL's cloneElement positioning (`style`, `className`, refs) lands on the wrapper div, not
    on the panel component.
  - `onLayoutChange` → `applyLayout(layout)` (map to `{i,x,y,w,h}` only).
  - Panel content by type: `chart` → `chartContent`; `variableConfig` → `null`; `trading` →
    `<WorkspaceTradingPanel />`; `paperTrade`/`bot` →
    `<div className="text-text-muted flex h-full items-center justify-center px-3 text-sm">{t('workspacePanelComingSoon')}</div>`.
  - `onClose` → `removePanel(type)`; `canClose={panels.length > 1}`; `desktop={true}`.
- Mobile (`!isDesktop`): ordered = `[...panels].sort((a,b) => a.y - b.y || a.x - b.x)`; render
  each wrapped in `<div key={type}>` with `WorkspacePanel desktop={false} bodyClassName={mobileBodyClass[type]}` per D17.
- Imports the RGL theme CSS required by the installed package (README) and relies on §4.2 CSS
  overrides for placeholder/resize-handle styling.

### 4.2 Modified files

- **`src/app/[locale]/(protected)/strategy-bot/workspace/page.tsx`**
  - Keep h1 `sr-only`, data hooks, `chartBody` branches, handlers and `PriceChart` dynamic import
    exactly as today.
  - `const WorkspaceGrid = dynamic(() => import('./_components/workspace-grid').then((mod) => mod.WorkspaceGrid), { ssr: false, loading: () => <div className="text-muted-foreground flex min-h-[320px] flex-1 items-center justify-center"><Loader2Icon className="size-5 animate-spin" aria-hidden="true" /></div> });`
  - Root: `<div className="flex flex-col gap-3 lg:h-[calc(100dvh-4rem-3rem)] lg:min-h-[520px]">` containing the h1, then `<WorkspaceGrid chartContent={chartContent} />`, where `chartContent` is the existing chart toolbar row + chart body wrapper inside `<div className="flex h-full min-h-0 flex-col">`.
  - Remove the old 4-region static grid, old chart `<section>`, old config `<aside>`, both
    `aria-hidden` placeholders, and the old `workspaceConfigTitle` heading from the page (the
    title now lives in the `variableConfig` panel chrome via `PANEL_CATALOG`).
- **`src/app/globals.css`** — append a `Strategy workspace grid` block (after existing blocks):
  - `.workspace-grid .react-grid-placeholder` (or installed class): `background: var(--primary-subtle); border: 1px dashed var(--primary-border); border-radius: 0.75rem; opacity: 1;`
  - resize handles: remove/hide the library's default arrow image; render subtle corner/edge
    marks using `var(--border-strong)`, opacity `0` by default, `1` on `.react-grid-item:hover`,
    `.react-grid-item:focus-within`, `.react-grid-item.resizing`; make edge handles thin
    (`width/height` 8–10px) so they do not cover content.
  - `.workspace-grid .react-grid-item.react-draggable-dragging { z-index: 30; }` + subtle
    `box-shadow`; item transitions (`transform 200ms ease`, `width/height 200ms ease`) disabled
    under `@media (prefers-reduced-motion: reduce)`.
  - Class names MUST match the installed react-grid-layout v3 CSS — read its bundled stylesheet
    first and adapt selectors.
- **`src/messages/en.json`** + **`src/messages/vi.json`** — add these keys under `strategyBot`
  (exact values; keep parity test green; 2-space JSON formatting, no duplicate keys):
  - `workspaceGridLabel`: `"Workspace panels"` / `"Các ô workspace"`
  - `workspaceAddPanel`: `"Add panel"` / `"Thêm ô"`
  - `workspaceResetLayout`: `"Reset layout"` / `"Bố cục mặc định"`
  - `workspaceClosePanel`: `"Close {title}"` / `"Đóng {title}"`
  - `workspacePanelHeaderLabel`: `"{title}. Arrow keys move, Shift plus arrow keys resize."` / `"{title}. Phím mũi tên để di chuyển, Shift cộng mũi tên để đổi kích thước."`
  - `workspacePanelChart`: `"Chart"` / `"Biểu đồ"`
  - `workspacePanelTrading`: `"Trading"` / `"Giao dịch"`
  - `workspacePanelPaperTrade`: `"Paper Trade"` / `"Paper Trade"`
  - `workspacePanelBot`: `"Bot"` / `"Bot"`
  - `workspacePanelComingSoon`: `"Coming soon."` / `"Sắp ra mắt."`
  - `workspaceTradingTabsLabel`: `"Trading tabs"` / `"Thẻ giao dịch"`
  - `workspaceTabPositions`: `"Positions"` / `"Vị thế"`
  - `workspaceTabOpenOrders`: `"Open Orders"` / `"Lệnh đang mở"`
  - `workspaceTabOrderHistory`: `"Order History"` / `"Lịch sử lệnh"`
  - `workspaceTabTradeHistory`: `"Trade History"` / `"Lịch sử khớp lệnh"`
  - `workspaceTabTransactionHistory`: `"Transaction History"` / `"Lịch sử giao dịch"`
  - `workspaceTabPositionHistory`: `"Position History"` / `"Lịch sử vị thế"`
  - `workspaceEmptyPositions`: `"No open positions."` / `"Chưa có vị thế mở."`
  - `workspaceEmptyOpenOrders`: `"No open orders."` / `"Không có lệnh đang mở."`
  - `workspaceEmptyOrderHistory`: `"No order history."` / `"Chưa có lịch sử lệnh."`
  - `workspaceEmptyTradeHistory`: `"No trade history."` / `"Chưa có lịch sử khớp lệnh."`
  - `workspaceEmptyTransactionHistory`: `"No transaction history."` / `"Chưa có lịch sử giao dịch."`
  - `workspaceEmptyPositionHistory`: `"No position history."` / `"Chưa có lịch sử vị thế."`
  - columns (en / vi):
    - `workspaceColSymbol`: `"Symbol"` / `"Mã"`
    - `workspaceColSize`: `"Size"` / `"Khối lượng"`
    - `workspaceColEntryPrice`: `"Entry Price"` / `"Giá vào"`
    - `workspaceColBreakEvenPrice`: `"Break Even Price"` / `"Giá hòa vốn"`
    - `workspaceColMarkPrice`: `"Mark Price"` / `"Giá đánh dấu"`
    - `workspaceColLiqPrice`: `"Liq. Price"` / `"Giá thanh lý"`
    - `workspaceColMarginRatio`: `"Margin Ratio"` / `"Tỷ lệ ký quỹ"`
    - `workspaceColUnrealizedPnl`: `"Unrealized PnL"` / `"PnL chưa thực hiện"`
    - `workspaceColType`: `"Type"` / `"Loại"`
    - `workspaceColSide`: `"Side"` / `"Chiều"`
    - `workspaceColPrice`: `"Price"` / `"Giá"`
    - `workspaceColFilled`: `"Filled"` / `"Đã khớp"`
    - `workspaceColStatus`: `"Status"` / `"Trạng thái"`
    - `workspaceColTime`: `"Time"` / `"Thời gian"`
    - `workspaceColFee`: `"Fee"` / `"Phí"`
    - `workspaceColRealizedPnl`: `"Realized PnL"` / `"PnL đã thực hiện"`
    - `workspaceColAsset`: `"Asset"` / `"Tài sản"`
    - `workspaceColAmount`: `"Amount"` / `"Số lượng"`
    - `workspaceColBalance`: `"Balance"` / `"Số dư"`
    - `workspaceColExitPrice`: `"Exit Price"` / `"Giá thoát"`
    - `workspaceColOpened`: `"Opened"` / `"Mở lúc"`
    - `workspaceColClosed`: `"Closed"` / `"Đóng lúc"`
  - Do not remove existing `strategyBot.workspace*` keys.
- **`package.json`** + **`pnpm-lock.yaml`** — `pnpm add react-grid-layout@3.1.0`.
- **`docs/test-cases.md`** — add section `## Strategy Workspace Layout (customizable grid + trading tabs) — 2026-12-25` with unit + E2E coverage tables and changelog line (see §5).

### 4.3 Out of scope / must not change

- `go_be_arbitrage/**`, `plans/workspace-layout/contract.md`, `plans/supervisor/**`, any
  pre-existing uncommitted file unrelated to this feature (strategy-bot pages, top nav, etc.).
- `src/components/shared/strategy-bot/price-chart.tsx` (keep `autoSize: true`), `pair-search.tsx`,
  `src/hooks/use-market-chart.ts`, `src/services/**`, `src/types/**`, `api/**` routes.
- `src/components/shared/strategy-bot/params-editor.tsx` etc. (variableConfig body stays empty).
- No backend calls, no API contract changes, no new i18n namespaces outside `strategyBot`.

## 5. Tests contract

### 5.1 Unit (vitest, jsdom)

**New `tests/unit/lib/workspace-layout.test.ts`**

1. Catalog/constants: `GRID_COLS=12`, `GRID_ROWS=12`, `GRID_GAP=12`, `MIN_ROW_HEIGHT=32`,
   `WORKSPACE_LAYOUT_STORAGE_KEY='hyperscan.workspace.layout'`; `PANEL_TYPES` order;
   catalog default/min sizes per D4; `DEFAULT_PANELS` exact 4 items/coords per D5;
   `createDefaultPanels()` returns a fresh copy.
2. `normalizePanels`: `undefined`/`null`/`'x'`/`{}`/`[]` → default; drops unknown `i`; dedupes
   same `i` keeping first; floors/clamps non-finite, `w<minW`, `x+w>12`, negative `x/y`, huge
   `h`; pushes overlapping later item down until no overlap (deterministic example); result
   passes an overlap+min-size+bounds invariant check.
3. `findFreeSlot`: on `[]` → `{x:0,y:0}`; on default panels for `paperTrade` returns a slot that
   overlaps none and fits cols; on a fully packed 12×12 grid returns `{x:0, y:maxBottom}`.
4. `movePanelRect`: valid move returns new array with only target changed (input not mutated);
   clamps x at 0 and at `12-w`; y clamps at 0; move into occupied rect → `null`; move of unknown
   type → `null`.
5. `resizePanelRect`: grows/shrinks within bounds; clamps at `minW/minH`; clamps `w` at `12-x`;
   resize that would overlap → `null`; resize to identical size → `null`.
6. Store `useWorkspaceLayoutStore`: reset before each test via
   `useWorkspaceLayoutStore.setState({ panels: createDefaultPanels() })`. `addPanel('paperTrade')`
   adds at free slot; duplicate `addPanel` no-op; `removePanel('bot')` removes; `removePanel`
   when 1 panel left is no-op; `applyLayout` maps `i`, drops unknown, no-ops when deep-equal;
   `movePanel`/`resizePanel` delegate; `resetLayout` restores default; `localStorage.getItem('hyperscan.workspace.layout')`
   contains the persisted panels after an action (json `state.panels`).

**New `tests/unit/components/workspace-trading-panel.test.tsx`** (NextIntlClientProvider en +
`TooltipProvider` not needed):

1. Renders `tablist` with 6 tabs in exact order; accessible names: `Positions (0)`,
   `Open Orders (0)`, `Order History`, `Trade History`, `Transaction History`,
   `Position History`; default selected = `Positions (0)` (`aria-selected="true"`, roving
   tabIndex 0 on active, -1 on others).
2. Selected tab panel shows Positions column headers (`Symbol`, `Size`, `Entry Price`,
   `Break Even Price`, `Mark Price`, `Liq. Price`, `Margin Ratio`, `Unrealized PnL`) and
   `No open positions.`.
3. Click `Order History` → headers change (Symbol/Type/Side/Price/Size/Filled/Status/Time) and
   `No order history.`; click `Transaction History` → `No transaction history.`.
4. Keyboard: focus active tab, `ArrowRight` moves selection to next tab and updates panel;
   `End` jumps to `Position History`; `Home` back to `Positions (0)`.
5. `Paper Trade` and `Bot` buttons are disabled (`toBeDisabled`) and present to the right of the
   tablist; each wrapped in an element with `title="Coming soon."`.

**New `tests/unit/components/workspace-grid.test.tsx`**

Mock `react-grid-layout` with a lightweight stub (jsdom has no layout/ResizeObserver sizing —
stub the default export to render each child inside a div; ensure `useElementSize` returns a
usable width, e.g. mock `@/hooks/use-element-size` → `{ ref: () => {}, width: 1200, height: 720 }`
plus the plain shape if needed. Also `window.matchMedia` is absent in jsdom → desktop path). Wrap
in `NextIntlClientProvider` en.

1. Default render: 4 regions (`section[aria-labelledby]`) named Chart, Variable config, Trading,
   Bot (accessible names via headings); `Chart` region contains the passed `chartContent`;
   `Trading` region contains the tablist + 2 disabled buttons; `Bot` shows `Coming soon.`.
2. Toolbar: buttons `Add panel` and `Reset layout`; `Add panel` opens a menu with exactly one
   item `Paper Trade` (the only type not placed).
3. Add `Paper Trade` → Paper Trade region appears; `Add panel` trigger becomes disabled (all 5
   placed). (If Base UI DropdownMenu interaction is unreliable in jsdom, cover menu open/select
   in E2E and assert the trigger/disabled state + use `useWorkspaceLayoutStore.getState().addPanel('paperTrade')` +
   rerender in unit; report which approach was used.)
4. Close: click `Close Bot` → Bot region gone; menu lists `Bot` again. With only one panel left
   the close button is disabled.
5. Reset: after `addPanel('paperTrade')` + `removePanel('chart')`, click `Reset layout` → default
   4 regions.
6. Keyboard: focus the Chart header (`role="group"` name containing `Chart`), `ArrowRight` →
   chart `x` +1 in store; `Shift+ArrowDown` → chart `h` +1; an overlapping move (`ArrowLeft` when
   x=0) is no-op. Re-render stays consistent.
7. Mobile: stub `window.matchMedia` to `matches: false`; renders 5 regions (after adding
   paperTrade) stacked in `(y,x)` order with no `role="group"` drag headers and no resize
   handles; close/add still work.

**Update `tests/unit/components/strategy-workspace-page.test.tsx`**

- Add `vi.mock('@/app/[locale]/(protected)/strategy-bot/workspace/_components/workspace-grid', ...)`
  returning `{ WorkspaceGrid: ({ chartContent }) => <div data-testid="workspace-grid">{chartContent}</div> }`.
- Replace the "four-panel layout" assertions (4 `section, aside`, config heading) with: h1
  `Strategy workspace` present, `workspace-grid` testid present containing the chart toolbar
  (search combobox, timeframes, refresh) and `price-chart`. Keep every other existing test
  (defaults, dropdown, filtering, keyboard, Escape, timeframe, errors/retry, empty, refresh).
- Keep the existing `next/dynamic` mock (PriceChart stub).

### 5.2 E2E (`tests/e2e/strategy-workspace.spec.ts`)

Reuse the existing `seedAuth` + `mockChrome` + kline routes. In `seedAuth`/`beforeEach`, clear the
saved layout before the app boots (`localStorage.removeItem('hyperscan.workspace.layout')` in the
init script) so tests are isolated. Set viewport explicitly when needed. Existing tests: replace
the `section, aside` count 4 / `Variable config` heading checks with panel assertions (heading
`Variable config` is still visible as a panel title; heading `Strategy workspace` still attached).

Add cases (default viewport 1280×800 unless noted):

- **WS-01 default layout + trading tabs**: goto `/en/strategy-bot/workspace`; headings `Chart`,
  `Variable config`, `Trading`, `Bot` visible; tabs `Positions (0)`, `Open Orders (0)`, and the
  4 history tabs visible; `Paper Trade` + `Bot` buttons disabled; click `Order History` →
  `No order history.` visible and `Symbol`/`Status` headers visible; search/timeframe/chart
  still work (canvas visible).
- **WS-02 drag move + persistence + reset**: drag the `Chart` panel header down-right by ~2
  columns/2 rows (`mouse.move`/`down`/`move` with steps/`up`); assert its bounding box changed
  (x or y increased) and `Trading` moved/compacted; `page.reload()` → layout persisted
  (chart box still displaced, localStorage key present); click `Reset layout` → chart returns to
  the default top-left position and default 4 panels are shown.
- **WS-03 resize**: drag the `Trading` panel's resize handle (SE/corner handle inside the
  trading panel item; read the handle class from the installed RGL stylesheet) outward; assert
  the trading panel's width or height increased; reload → persisted.
- **WS-04 add/close panels**: click `Add panel` → menu item `Paper Trade` → click it → heading
  `Paper Trade` panel visible with `Coming soon.`, `Add panel` trigger disabled; click
  `Close Paper Trade` → gone and `Paper Trade` in the Add menu again; close `Chart`, `Variable
  config`, `Bot` → with only `Trading` left its close button is disabled.
- **WS-05 keyboard move/resize**: focus the `Chart` header (`getByRole('group', { name: /Chart/ })`),
  `ArrowRight` → bounding box x increases; `Shift+ArrowDown` → height increases.
- **WS-06 mobile 390×844**: headings for all 4 default panels visible, stacked (chart above
  trading, etc.), no drag/resize handles, toolbar buttons visible; tab switching works.

Run with the existing dev servers (`$env:PW_PORT='3000'`; BE `:8080`, FE `:3000` are expected up).
If E2E cannot run because dev servers are unreachable or do not serve the new dependency,
report `ENV-BLOCKED` with raw output; type-check, lint, prettier and unit tests must still pass.

## 6. Verification commands (from `D:\Code projects\FE_arbitrage`, PowerShell)

```powershell
pnpm add react-grid-layout@3.1.0
pnpm type-check
pnpm lint
pnpm vitest run tests/unit/lib/workspace-layout.test.ts tests/unit/components/workspace-trading-panel.test.tsx tests/unit/components/workspace-grid.test.tsx tests/unit/components/strategy-workspace-page.test.tsx tests/unit/lib/messages-parity.test.ts
pnpm exec prettier --check <changed ts/tsx/json/md files>
$env:PW_PORT='3000'; pnpm exec playwright test tests/e2e/strategy-workspace.spec.ts
```

- `pnpm lint`: 0 errors, no new warnings. Prettier: all changed files clean.
- Do NOT run `pnpm test` full suite unless a targeted run reveals cross-test impact; do NOT run
  `--update-snapshots`.
- Report raw failures; retry flaky E2E max 2 times.

## 7. Acceptance criteria

1. `/strategy-bot/workspace` renders a 12-col grid canvas filling the desktop viewport with the
   default 4 panels: Chart (contains the working pair search/timeframes/refresh + chart),
   Variable config (empty body), Trading (tabs shell), Bot (`Coming soon.`).
2. Panels drag by header (with live placeholder), resize by edges/corners, stay inside the
   12-col grid, respect min sizes, and vertical-compact like Binance.
3. Header `×` closes a panel (disabled on the last panel); `Add panel` menu only lists types not
   placed (all 5 singleton) and adds at the first free slot; `Reset layout` restores defaults.
4. Layout persists in `localStorage` (`hyperscan.workspace.layout`) across reloads and survives
   corrupt/legacy values via `normalizePanels`; no console errors.
5. Keyboard: focused header arrow keys move 1 cell, Shift+arrow resizes 1 cell, invalid
   moves/resizes (bounds/overlap/min) are no-ops; headers have accessible names with the hint.
6. Trading panel: 6 tabs in order with counts `(0)` only on Positions/Open Orders; clicking and
   arrow keys switch tabs, panels show the exact column headers + empty-state copy; the two
   buttons on the far right are `Paper Trade` and `Bot`, both disabled, `title="Coming soon."`.
7. Mobile (<1024px): stacked panels with the D17 body heights, no drag/resize, add/close/reset
   work.
8. i18n keys added in both `en.json` and `vi.json` with exact values from §4.2; parity test
   green; no hardcoded user-facing text.
9. Verification commands in §6 pass (E2E env-blocked reported, not hidden); `docs/test-cases.md`
   updated; no commit/push; no snapshot updates; pre-existing uncommitted work untouched.

## 8. Risks / notes

- **react-grid-layout v3 API**: the installed version may use different export names/props/CSS
  paths than v1 examples. Read `node_modules/react-grid-layout/README.md` + types + CSS first;
  satisfy behavior only. If blocked by React 19, stop and report `BLOCKED` (D1).
- **jsdom**: RGL/resize measurement does not work in jsdom — mock `react-grid-layout` and
  `use-element-size` in the grid unit test; verify real drag/resize in Playwright.
- **E2E drag/resize**: RGL needs real pointer events with steps and a stable bounding box;
  assert the panel's bounding box / transform rather than pixel-exact positions.
- **Playwright dev server**: new dependency needs the running `next dev` (port 3000) to pick it
  up; if module-not-found after `pnpm add`, wait a moment for recompile; do not kill Orca
  terminals; report `ENV-BLOCKED` with the raw error if it persists.
- **Hydration**: `WorkspaceGrid` is `dynamic(..., { ssr: false })`; its internal initial
  `isDesktop` stays hydration-safe because it never renders on the server.
- **RGL onLayoutChange loops**: `applyLayout` must no-op on deep-equal normalized layout.
- **Store persistence in unit tests**: zustand persist writes to jsdom localStorage; reset both
  `useWorkspaceLayoutStore.setState({ panels: createDefaultPanels() })` and `localStorage` in
  `beforeEach`.
- **Trading panel width**: the 8-col default width is narrower than all 6 tabs + buttons; the
  tab strip scrolls horizontally with a hidden scrollbar by design (buttons stay fixed right).
- **Pre-existing uncommitted files**: many modified/untracked files from earlier features exist;
  `git diff --stat` in the checkpoint should list this feature's paths only.

## 9. Task queue

`FE_arbitrage/plans/workspace-layout/queue.md` — batch 1: FE implementation (this contract);
batch 2: QA after orchestrator verification. Worker: Beam Contributor
(`opencode-go/beam-contributor`), dispatch spec `dispatch-fe-batch1.md`.

## 10. Version

- **v1.0 — 2026-12-25** — initial freeze (approved in chat). FE-only; No API changes; no
  mock/conformance.
