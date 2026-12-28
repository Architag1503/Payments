# Paynest UI Audit (`web/` & Backend Integration Inventory)

Comprehensive pre-redesign audit of `A:\GolangProjects\Payments\payments\web` and its integration boundary with the Go microservices backend (`cmd/`, `internal/`).

---

## 1. Existing Page Inventory

### Public Marketing Routes (`web/app/(marketing)/`)
| Route | File | Current Role & State |
|---|---|---|
| `/` | `app/(marketing)/page.tsx` | 10-section landing page via `LandingSections.tsx` |
| `/features` | `app/(marketing)/features/page.tsx` | Static 6-card capability overview |
| `/pricing` | `app/(marketing)/pricing/page.tsx` | 3 deployment/commercial sample tiers |
| `/about` | `app/(marketing)/about/page.tsx` | Brief mission & 3 invariant cards |
| `/contact` | `app/(marketing)/contact/page.tsx` | Validated contact form (local feedback toast) |
| `/security` | `app/(marketing)/security/page.tsx` | Technical security highlights |
| `/docs` | `app/(marketing)/docs/page.tsx` | Single flat endpoint table (no sidebar nav/TOC) |
| `/terms` | `app/(marketing)/terms/page.tsx` | Placeholder MIT / reference notice |
| `/privacy` | `app/(marketing)/privacy/page.tsx` | Data/token storage privacy summary |
| *(missing)* | — | `/product` and public `/developers` routes requested in Phase 5 |

### Authentication Routes (`web/app/(auth)/`)
| Route | File | Current Role & State |
|---|---|---|
| `/login` | `app/(auth)/login/page.tsx` | Split-screen email/password login (`POST /api/auth/login`) |
| `/signup` | `app/(auth)/signup/page.tsx` | Registration (`POST /api/auth/register`) + strength indicator |
| *(missing)* | — | `/register` route alias (Phase 5 expects `/register`) |
| `/onboarding` | `app/(auth)/onboarding/page.tsx` | Workspace / currency quick setup wizard |
| `/forgot-password` | `app/(auth)/forgot-password/page.tsx` | Planned-feature notice (Auth lacks email reset API) |
| `/reset-password` | `app/(auth)/reset-password/page.tsx` | Planned-feature notice |
| `/verify-email` | `app/(auth)/verify-email/page.tsx` | Planned-feature notice |
| `/two-factor` | `app/(auth)/two-factor/page.tsx` | Planned-feature notice |
| `/unauthorized` | `app/(auth)/unauthorized/page.tsx` | Role/auth denial screen |

### Authenticated Application Routes (`web/app/(app)/`)
| Route | File | Current Backend Alignment & Gaps |
|---|---|---|
| `/dashboard` | `app/(app)/dashboard/page.tsx` | Financial metrics + Recharts (no welcome header `"Good morning, welcome back."`, flat grid cards) |
| `/wallet` | `app/(app)/wallet/page.tsx` | Wallet create, deposit, CSV & S3 upload; missing canonical `/dashboard/wallets` path |
| `/transactions` | `app/(app)/transactions/page.tsx` | Filterable table + right Sheet drawer; missing `/dashboard/transactions` path |
| `/transfers` | `app/(app)/transfers/page.tsx` | 5-step wizard + saga timeline; missing `/dashboard/transfers` path |
| `/currencies` | `app/(app)/currencies/page.tsx` | FX quotes + conversions (real endpoints `/v1/fx/*`) |
| `/payment-links` | `app/(app)/payment-links/page.tsx` | Demo preview link creator; missing `/dashboard/payment-links` path |
| `/checkout/[id]` | `app/(app)/checkout/[id]/page.tsx` | Renders **inside** `(app)` sidebar shell instead of distraction-free checkout chrome |
| `/subscriptions` | `app/(app)/subscriptions/page.tsx` | Demo table; missing `/dashboard/subscriptions` path |
| `/routing` | `app/(app)/routing/page.tsx` | Demo smart routing preview |
| `/escrow` | `app/(app)/escrow/page.tsx` | Demo milestone escrow preview |
| `/splits` | `app/(app)/splits/page.tsx` | Demo beneficiary split preview |
| `/approvals` | `app/(app)/approvals/page.tsx` | Demo multi-level approval queue preview |
| `/risk` | `app/(app)/risk/page.tsx` | Risk velocity metrics + review queue; mutates `mockStore` in-place during demo verdict |
| `/disputes` | `app/(app)/disputes/page.tsx` | Live S3 evidence upload (`/v1/assets`) + demo dispute cases; missing `/dashboard/disputes` |
| `/reconciliation` | `app/(app)/reconciliation/page.tsx` | Demo `job_runs` log & CSV export; missing `/dashboard/reconciliation` |
| `/merchants` | `app/(app)/merchants/page.tsx` | Live S3 KYB upload + demo merchant list; missing `/dashboard/merchants` |
| `/reports` | `app/(app)/reports/page.tsx` | Live `/v1/wallets/{id}/statement.csv` + chart |
| `/developers` | `app/(app)/developers/page.tsx` | Currently inside `(app)`, causing route conflict with Phase 5 public `/developers`; missing `/dashboard/developers/{api-keys,webhooks,events}` |
| `/webhooks` | `app/(app)/webhooks/page.tsx` | Live `/v1/webhooks/*` management; missing `/dashboard/developers/webhooks` |
| `/notifications` | `app/(app)/notifications/page.tsx` | Demo inbox matching async NATS notification categories |
| `/settings` | `app/(app)/settings/page.tsx` | Single tabbed page; missing `/dashboard/settings/{profile,security,notifications,team,billing}` sub-routes |
| `/admin` | `app/(app)/admin/page.tsx` | Role-gated governance preview |
| *(missing)* | — | `/dashboard/customers`, `/dashboard/invoices`, `/dashboard/developers/events`, `/dashboard/developers/api-keys`, `/dashboard/settings/team`, `/dashboard/settings/billing` |

---

## 2. Existing Component Inventory (`web/components/` & `web/features/`)

- **UI Primitives (`components/ui/`)**: `badge.tsx`, `button.tsx`, `card.tsx`, `dialog.tsx`, `input.tsx`, `overlays.tsx` (`DropdownMenu`, `Popover`, `Tabs`, `Tooltip`), `primitives.tsx` (`Separator`, `Skeleton`), `select.tsx`, `sheet.tsx`.
- **Dashboard (`components/dashboard/`)**: `AppHeader.tsx` (+ `CommandPalette`), `AppSidebar.tsx`, `BalanceCard.tsx`, `CurrencyAmount.tsx`, `DemoModeBadge.tsx`, `PageHeader.tsx`, `StatCard.tsx`, `StateCards.tsx`, `StatusBadge.tsx`, `ActionButtons.tsx`.
- **Forms / Tables / Charts**: `AuthSplitFrame.tsx`, `FinancialInputs.tsx`, `DataTable.tsx`, `TransactionTable.tsx`, `ChartPrimitives.tsx`.
- **Marketing / 3D / Motion**: `MarketingNavbar.tsx`, `MarketingFooter.tsx`, `LandingSections.tsx`, `PaynestHeroScene.tsx`, `LenisProvider.tsx`, `MotionPrimitives.tsx`.
- **Feature Views (`features/`)**: `DashboardView.tsx`, `WalletView.tsx`, `TransactionsView.tsx`, `TransfersView.tsx`, `CurrenciesView.tsx`, `ReportsView.tsx`, `RiskView.tsx`, `WebhooksView.tsx`.

---

## 3. Current Visual Problems

1. **Overuse of Gradient Cards & Glowing Borders:** Multiple components (`BalanceCard`, `FeatureComingSoon`, hero cards) layer violet/blue linear gradients, `blur-2xl` decorative orbs, and `#4F8CFF` glow borders, producing an overly "neon template" feel instead of disciplined Polar/Payload dark minimalism.
2. **Hardcoded Hex Scattering:** ~30+ components hardcode `#070B18`, `#0C1224`, `#111A30`, `#4F8CFF`, `#815BFF`, `#43D9F5` instead of semantic CSS variables, making cohesive visual tuning fragile.
3. **Hero 3D Concept:** `PaynestHeroScene.tsx` currently uses a wireframe icosahedron sphere + 2 torus rings—too close to the generic rotating-sphere cliché rejected in Phase 5.
4. **Heavy `FeatureComingSoon` Banners:** Loud violet gradient callouts distract from the financial table hierarchy on module screens.
5. **Hosted Checkout Chrome Leak:** `/checkout/[id]` renders inside the authenticated dashboard sidebar instead of a clean distraction-free checkout layout.
6. **Weak Documentation & Pricing Interactivity:** `/docs` is one short flat table without section tree or right TOC; `/pricing` lacks interactive billing toggle, feature comparison table, or FAQ accordion.

---

## 4. Missing UI States

- Several chart containers in `DashboardView.tsx` and `ReportsView.tsx` render directly without dedicated empty-data fallback states when `series.length === 0`.
- `AppSidebar` lacks a workspace/environment selector (`WorkspaceSwitcher`) and collapsible nav sections.
- `Settings` lacks dedicated team member preview, billing usage, and persistent route-backed settings sub-navigation.
- `RiskView.tsx` applies demo verdict updates directly to `mockStore.riskItems` in place (same mutation pattern fixed in `repositories/index.ts`, needs immutable update through repository).
- Several secondary module pages (`/customers`, `/invoices`, `/subscriptions`, `/disputes`) need dedicated clickable master-detail row drawers.

---

## 5. Inconsistent Design Patterns

- Flat routes (`/wallet`, `/transactions`) vs Phase 5 `/dashboard/*` command-center structure need clean alignment without breaking existing bookmarks/E2E URLs.
- Mix of `rounded-2xl` cards, `rounded-xl` buttons, and inline hardcoded rgba borders across `AppHeader`, `Card`, `DataTable`, and `Sheet`.
- `FeatureComingSoon` banner tone varies between pages instead of one quiet, honest inline backend-boundary indicator.
- `/developers` in `(app)` conflicts semantically with Phase 5's public `/developers` marketing page vs `/dashboard/developers` console.

---

## 6. Animation Opportunities

- Replace the generic sphere in `PaynestHeroScene.tsx` with a signature Paynest **3D Financial Topology**: layered glass ledger planes, glowing Bezier transfer arcs, animated settlement pulse packets, and balanced parallax that respects `prefers-reduced-motion` cleanly.
- Add scroll-linked active state highlighting, smooth tabbed interactive dashboard showcase on `/` and `/product`, magnetic subtle hover lift on primary CTAs, crisp `150ms–200ms` Drawer/Modal entrances, and Ghost-inspired clickable row hover polish.

---

## 7. Accessibility Problems

- Skip-to-main-content link is absent in `(marketing)` and `(app)` layouts.
- Status badges in some tables could carry clearer screen-reader descriptions and accessible contrasted text (`#6F7F9E` muted text on `#0C1224` falls slightly close to WCAG AA minimum ~4.2:1; shifting muted text slightly brighter e.g. `#7E8CA6` / `#A0AABD` and contrast borders improves legibility).
- Table rows using `onClick={() => onSelect(row)}` rely on a `<tr>` click without proper semantic primary button/action focus pattern (`RowPrimaryAction`).

---

## 8. Responsive Design Issues

- Standalone `/checkout/[id]` inherits the full sidebar wrapper rather than minimalist single-focus mobile/desktop framing.
- `TransactionsView` `FilterBar` and `WalletView` header action buttons can crowd slightly at narrow tablet widths (`640px–768px`).
- Mobile navigation lacks a clean quick-action bottom bar or ergonomic grouped mobile sheet inside `/dashboard`.

---

## 9. Components That Should Be Preserved

- **`lib/formatters/money.ts`**: Zero-float `BigInt` minor-unit parser and formatters (`USD`, `INR`, `EUR`, `GBP`, `JPY`, `KWD`).
- **`lib/validation/schemas.ts`**: Strict Zod validation matching Go backend caps and currency exponents.
- **`app/api/auth/*` & `app/api/gateway/[...path]`**: Verified BFF cookie + CORS proxy handling (`HttpOnly` EdDSA JWT + rotating refresh token).
- **`lib/api/client.ts` & `lib/repositories/index.ts`**: Typed repository abstraction cleanly toggling `NEXT_PUBLIC_DATA_MODE=mock|api` with immutable demo state handling (plus moving Risk demo verdict into `riskRepository`).
- **`hooks/useSession.ts` & `stores/uiStore.ts`**: Session query hook & UI preference store (extend cleanly with active workspace selection & settings prefs).
- **`mocks/seed/*` & `mocks/handlers/mockStore.ts`**: Deterministic seeded financial datasets and idempotency simulation.
- **`components/PaynestLogo.tsx`**: Geometric `P` vector mark (refined to use new design system tokens while retaining instant brand recognition).

---

## 10. Components Requiring Redesign

- **`styles/tokens.css` & `app/globals.css`**: Refactor onto a clean Tier-1/Tier-2 obsidian design system (`#080B12` background, `#0D1220` surface, `#121A29` elevated, `#635BFF` primary indigo, `#27C5FF` cyan accent, subtle hairlines & glass tokens).
- **`components/ui/*`**: Sharpen radii (`rounded-xl` cards / `rounded-lg` inputs), introduce high-contrast accessible form controls (`forms.css` discipline), container-aware right Drawer, and `RowSurface` clickable tables.
- **`components/three/PaynestHeroScene.tsx`**: Replace generic sphere with custom 3D Layered Ledger Cards + Bezier Payment Flow Matrix + ambient particle field.
- **`components/marketing/*` & public pages**: Rewrite original copy and rebuild `/`, `/product`, `/features`, `/pricing`, `/about`, `/developers`, `/contact`, `/docs`, `/security`.
- **`components/dashboard/*` & feature views**: Add `WorkspaceSwitcher`, grouped navigation (`OVERVIEW`, `MONEY`, `CUSTOMERS`, `BILLING`, `OPERATIONS`, `DEVELOPERS`, `PREFERENCES`), updated `"Good morning, welcome back."` Dashboard with empty states & charts, calm backend-boundary notice bar, and all canonical `/dashboard/*` modules (`/customers`, `/invoices`, `/developers/*`, `/settings/*`, plus preserved flat route aliases).
- **`app/(app)/checkout/[id]/page.tsx`**: Move into its own distraction-free `(checkout)` route group cleanly separated from the Admin sidebar.
