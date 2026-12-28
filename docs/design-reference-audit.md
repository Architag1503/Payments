# Paynest Design Reference Audit

Deep research audit of **Polar**, **Payload CMS**, and **Ghost** conducted across their official marketing sites, documentation portals, and open-source GitHub repositories before designing Paynest's unified interface system.

> **Verification & Scope Note:** All observations below are based on direct unauthenticated inspection of public websites and public GitHub source trees. Live authenticated dashboards behind sign-in walls (`polar.sh/dashboard`, `payloadcms.com/cloud`, `account.ghost.org/signin/` / `/ghost/`) were **not** bypassed or accessed; dashboard observations reflect public preview compositions, official docs screenshots, and open-source UI package architectures (`clients/packages/orbit`, `packages/ui`, `clients/shade`).

---

## 1. Reference Analysis: Polar

- **Inspected Surfaces:** `https://polar.sh/`, `https://polar.sh/resources/pricing`, `https://polar.sh/docs/introduction`, and `https://github.com/polarsource/polar` (`clients/packages/orbit`, `clients/packages/ui`, `clients/apps/web`).
- **Gated Boundary:** `https://polar.sh/dashboard` redirects to `/auth?return_to=%2Fdashboard` (uninspected behind login).

### What Is Worth Learning
- **Restrained Monochromatic Dark Depth:** Dark theme anchors on near-black layers (`#0a0a0a` canvas, elevated dark charcoal cards separated by crisp `1px` borders) where indigo/emerald highlights serve data signals rather than decorative chrome.
- **Dual-Tone Display Typography:** Primary headline statements (`"Usage in, revenue out"`) pair bright `#FFFFFF` foreground lines with muted `#848484` secondary statements inside regular/medium weights and tight line-heights, establishing hierarchy without oversized glow text.
- **Master-Detail 3-Column Analytics:** Public hero dashboard compositions organize operational flows into a 3-pane workspace: left navigation/meter selector, center primary metric + timeframe pills (`24h / 7d / 30d / 90d`) + bar/area chart + customer breakdown table, and right metadata inspector.
- **Interactive Tabbed Product Showcase:** `"From usage to revenue"` uses clickable vertical workflow states (`Measure / Charge / Understand / Sell`) to swap device-framed product previews cleanly.
- **Tiered Token Discipline (`orbit`):** Separates primitive values (`value.stylex.ts`: raw color/font/line-height scales) from semantic tokens (`semantics.stylex.ts`: background/text/border roles and responsive typography roles).
- **Focused Overlay Mechanics (`Modal` & `InlineModal`):** `LazyMotion` (`domAnimation`) delivers ultra-crisp `0.1s` scale transitions for centered modals and smooth horizontal slide-overs for right-docked inspection drawers, paired with focus locking and body-scroll locks.

### What Should Not Be Used
- Adopting Polar's zero-radius stark gray-on-black monochrome wholesale without fintech color hierarchy—Paynest handles high-stakes ledger states, FX spreads, and risk holds where semantic status clarity matters.
- Migrating to `@stylexjs/stylex` when Paynest already runs Tailwind CSS v4 + CSS variables cleanly.
- Copying Polar's AI usage-metering copy or SaaS Merchant-of-Record fee structures (`5% + 50c`).

### How Polar Transforms Into Original Paynest Components
- **Paynest Master-Detail Ledger & Transfer Inspector:** Pair Paynest's center ledger/transfer stream with a slim right metadata drawer showing idempotency fingerprints, posting invariants (`sum(debit - credit) = 0`), and saga states.
- **Interactive Infrastructure Showcase:** On Paynest's homepage, let visitors step interactively across core capabilities (`Vaults & Ledgers / Saga Transfers / Multi-Currency FX / Risk & Webhooks`), dynamically previewing a realistic live dark console frame.

---

## 2. Reference Analysis: Payload CMS

- **Inspected Surfaces:** `https://payloadcms.com/`, `/use-cases`, `/developers`, `/get-started`, `/enterprise`, `/docs/getting-started/what-is-payload`, `/docs/admin/overview`, and `https://github.com/payloadcms/payload` (`packages/ui`, `packages/next`).
- **Gated Boundary:** `https://payloadcms.com/cloud` redirects to `/login` (not accessed). Open-source `@payloadcms/ui` (`packages/ui/src/css/` and components) provided full visibility into Admin UI patterns.

### What Is Worth Learning
- **Architectural 1px Hairline Grids:** `payloadcms.com` uses continuous vertical and horizontal `1px` grid dividers accented with tiny `+` crosshair intersections, creating technical rigor and spatial order without floating bubbly containers.
- **Layered Pure CSS Token System (`packages/ui/src/css/`):** Organizes `colors.css`, `color-ramps.css`, `typography.css`, `spacing.css`, `radius.css`, `elevations.css`, and `forms.css` inside `@layer`, including dedicated `--color-border-control` and `[data-enhanced-contrast]` accessibility tokens.
- **Command-Center Shell (`DefaultTemplate`, `Nav`, `AppHeader`):** Sticky `275px` left navigation divided into clean `NavGroup` categories separated by `1px` horizontal rules, paired with a sticky top control bar (`StepNav` breadcrumbs + contextual `Actions` + `Cmd/Ctrl+K` `CommandPalette`).
- **Container-Queried Stacked Drawers (`elements/Drawer`):** Right-docked slide drawers (`clamp(600px, 40vw, 1080px)`) track `drawerDepth`, shift ancestor drawers cleanly left by `16px`, lock body scroll, and adapt inner layouts via CSS container queries (`@container drawer`).
- **Structured `66/33` Split View (`views/Edit`):** Detail views separate primary interactive timelines/forms (`66%`) from a sticky right inspector panel (`33%` / `325px`) separated by a `1px` hairline vertical divider.
- **Dense Standardized Form Tokens (`forms.css`):** Clear field heights, explicit required indicators, inline error markers, and focused high-contrast rings across inputs and grouped field rows.

### What Should Not Be Used
- Pure black `#000000` + harsh white section inversions on fintech dashboards—heavy white/black flips strain financial operations teams; Paynest keeps a cohesive deep midnight obsidian hierarchy (`#080B12` -> `#0D1220` -> `#121A29`).
- Dense CMS `12px` default body copy across marketing and overview cards—Paynest balances readable `14px`–`15px` prose with compact `12px`–`13px` tabular metadata.

### How Payload Transforms Into Original Paynest Components
- **Paynest Architectural Grid Sections:** Subtle hairline CSS grid framing with corner crosshair markers (`+`) on homepage capability matrices and `/pricing` comparison blocks.
- **Paynest Shell & Detail Inspector:** Clean grouped sidebar navigation, `StepNav` breadcrumb bar with contextual action slots, container-friendly right detail drawers for Transactions/Disputes/Risk Reviews, and `66/33` split detail views for Transfers & Webhooks.

---

## 3. Reference Analysis: Ghost

- **Inspected Surfaces:** `https://ghost.org/`, `https://explore.ghost.org/`, `https://docs.ghost.org/`, `https://account.ghost.org/signin/`, and `https://github.com/TryGhost/Ghost` (`clients/shade`, `clients/admin`, `clients/admin-x-framework`).
- **Gated Boundary:** `/ghost/` Admin panels require signing in at `https://account.ghost.org/signin/` (not accessed); `clients/shade` and `clients/admin` source files were inspected directly.

### What Is Worth Learning
- **5-Layer `clients/shade` Component Architecture:** Clean boundary discipline separating layout/typography primitives (`primitives`), accessible interactive UI (`ui`), stateless compound patterns (`patterns`: `PageHeader`, `FilterBar`, `KpiTabs`, `SettingGroup`, `DirtyConfirmDialog`), and full-page compositions (`page-templates`: `ListPage`, `DetailPage`).
- **Typography Craft & Editorial Rhythm:** Tight negative heading tracking (`-0.02em` to `-0.03em`), balanced custom heading weights (`540`/`600`), generous section breathing room, short uppercase eyebrows, and crisp subtitle hierarchy (`primary | secondary | tertiary` tones).
- **Composable Clickable Rows (`RowPrimaryAction` / `RowSurface`):** Whole table/list rows highlight subtly on hover and navigate/open details cleanly when clicked, while secondary inline buttons (`Copy`, action menus) remain independently clickable (`data-row-secondary`).
- **Settings Navigation & Grouped Cards (`clients/admin/src/settings/`):** Keyword-searchable settings sidebar (`/`, `Esc` shortcuts) paired with clean `SettingGroup` card sections and dedicated URL/route organization (`profile`, `security`, `notifications`, `team`, `billing`).
- **Selective Frosted Sidebar & Scroll Masks:** Subtle glass translucency (`backdrop-blur`, hairline translucent border, soft scroll-fade indicator) reserved for floating navigation overlays rather than polluting dense ledger cards.
- **Pricing Comparison Precision:** Interactive monthly/annual billing toggle and structured feature matrix tables with crisp tabular alignment, em-dashes (`–`) for unavailable items, and calm FAQ accordions.
- **Restrained Timing Curves (`tailwind.theme.css`):** Consistent `150ms` (`fast`) / `250ms` (`base`) transitions with smooth deceleration (`cubic-bezier(0.2, 0, 0, 1)`).

### What Should Not Be Used
- Publisher light-mode coral/magenta branding (`#ff0095`), creator newsletter vocabulary, or floating Portal subscription widgets.
- Unrestrained decorative shadows designed for editorial blog imagery rather than precision financial tools.

### How Ghost Transforms Into Original Paynest Components
- **Paynest Editorial Hierarchy & Prose:** Clean Geist Sans headlines (`-0.025em` tracking, weight `600`), uppercase eyebrows, generous whitespace across `/about`, `/features`, `/docs`, and interactive billing/tier comparison matrices on `/pricing`.
- **Paynest Multi-Route Settings (`SettingsShell`):** Grouped `SettingGroup` panels and clean left settings sub-navigation across `/dashboard/settings/{profile,security,notifications,team,billing}`.
- **Paynest Selectable Data Rows:** Smooth clickable ledger/transfer/webhook rows with safe secondary Copy/Replay/Inspect controls.

---

## 4. Reference Comparison Matrix

| Area | Polar | Payload | Ghost | Paynest Implementation |
|---|---|---|---|---|
| **Navigation** | Top 4-item bar + dark mega-menus (`Features`, `Docs`); compact mobile slide drawer | Sticky top header + GitHub stars + `Cmd+K` search + sticky sidebar `NavGroup` rules | Single-row header + `Product`/`Resources` dropdowns; keyword-searchable settings sidebar | Unified glass-obsidian sticky marketing navbar with feature/developer dropdowns; grouped collapsible dashboard sidebar (`WorkspaceSwitcher`, `Breadcrumbs`, `Ctrl+K` palette) |
| **Landing Page** | Dual-tone dark minimalism + interactive tabbed dashboard showcase | Architectural 1px grid lines with `+` crosshairs + CLI preview + numbered capability grid | Editorial whitespace, bold typography pairing, multi-column rhythm, restrained toast/hero cues | Original dark obsidian fintech canvas (`#080B12`) + 3D layered card/ledger-topology Hero + interactive product switcher + architectural crosshair grids + 12 structured sections |
| **Dashboard** | 3-pane master-detail analytics, timeframe pills, metric KPIs, customer table | Modular widget grid (`13px` radius, `1px` borders) + sticky header bar + locale selector | `KpiTabs`, `GhAreaChart`, `ListPage` scroll-to-sticky header handover, calm surface contrast | Executive Financial Command Center (`Good morning, welcome back.`), balanced metric grid, 5 interactive Recharts visualizations, risk/wallet/transfer telemetry |
| **Tables** | `@tanstack/react-table` wrapped in `1px` bordered surface with pagination | Keyboard-navigable full-row grid (`48px` rows, `1px` dividers, bottom bulk selection bar) | `RowSurface` / `RowPrimaryAction` composable rows + `FilterBar` | TanStack Table with hairline dividers, clickable row-to-drawer trigger + independent Copy/Inspect actions, tabular `Geist Mono` amounts |
| **Forms** | `react-hook-form` + `zod` + controlled custom inputs (`MoneyInput`) + typed `ConfirmModal` | Standardized `forms.css` control tokens, bold labels, required indicators, high-contrast focus borders | `DirtyConfirmDialog`, clean grouped setting cards, clear validation hints | Accessible `react-hook-form` + `zod` + integer minor-unit `AmountInput` with semantic focus/error rings and `ConfirmDialog` safeguards |
| **Animations** | `LazyMotion` `0.1s` micro-scale modals + GSAP landing accents | Crisp slide-over drawers (`drawerDepth` stacking offsets) + subtle accordion expands | Restrained `150ms`/`250ms` cubic-bezier transitions + smooth dropdown/tab motion | Three-tier motion system: R3F 3D Hero topology + GSAP ScrollTrigger marketing reveals + restrained `150ms–220ms` Motion UI transitions |
| **Typography** | Tight display weights + bright/muted contrast pairs + monospace identifiers | Compact dense `12px`/`14px` admin scale + monospace technical labels | `-0.025em` tight display tracking + clear primary/secondary/tertiary text tones | `Geist Sans` + `Geist Mono` tabular numerals (`tabular-nums`), tight editorial display headings (`-0.03em`), clear 3-step contrast hierarchy |
| **Mobile UI** | Stacked columns + left full-height slide drawer | Bottom sticky mobile docs bar + responsive `@container` drawers | Single-column flow + full-screen mobile settings overlay | Zero-overflow `390px` header, slide-over nav drawers, touch-friendly filters, horizontally scrollable data tables, lightweight SVG fallback on reduced motion |
