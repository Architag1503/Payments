# Paynest UI Component Inventory

Canonical catalog of reusable UI primitives, shell structures, financial building blocks, and motion/3D abstractions in [`web/components/`](file:///A:/GolangProjects/Payments/payments/web/components).

---

## 1. Core UI Primitives (`web/components/ui/`)

| Component | Source File | Purpose & Design System Pattern |
|---|---|---|
| `Button` (`buttonVariants`) | `components/ui/button.tsx` | Accessible button with `default` (`#635BFF` top rim highlight), `white` (high-contrast pill CTA), `secondary`, `outline`, `ghost`, `destructive`, and `cyan` variants |
| `Card`, `CardHeader`, `CardTitle`, `CardDescription`, `CardContent`, `CardFooter` | `components/ui/card.tsx` | Crisp `rounded-xl` surface anchored on `--pn-surface` (`#121A29`) and `1px` `--pn-border` |
| `Badge` | `components/ui/badge.tsx` | Non-wrapping (`whitespace-nowrap shrink-0`) semantic status pill (`default`, `secondary`, `cyan`, `success`, `warning`, `danger`, `outline`) |
| `Input`, `Textarea`, `Label` | `components/ui/input.tsx` | High-contrast accessible form controls (`h-9`, `--pn-border-strong`, `aria-invalid` danger ring, optional `requiredMark` asterisk) |
| `Select` (`SelectTrigger`, `SelectContent`, `SelectItem`) | `components/ui/select.tsx` | Radix Select styled with elevated overlay tokens |
| `Dialog` (`DialogContent`, `DialogHeader`, etc.) | `components/ui/dialog.tsx` | Centered modal overlay (`duration-150` fade/zoom + accessible close focus ring) |
| `Sheet` (`SheetContent`, `SheetHeader`, etc.) | `components/ui/sheet.tsx` | Container-queried (`@container/drawer`) right/left slide-over inspection drawer |
| `Tabs`, `Popover`, `DropdownMenu`, `Tooltip` | `components/ui/overlays.tsx` | Interactive overlay primitives with smooth open/close transitions |
| `Skeleton`, `Separator` | `components/ui/primitives.tsx` | Loading shimmer placeholders and `1px` horizontal hairline dividers |

---

## 2. Dashboard Shell & Navigation (`web/components/dashboard/`)

| Component | Source File | Purpose |
|---|---|---|
| `AppSidebar` (`NAV_GROUPS`, `WorkspaceSwitcher`) | `components/dashboard/AppSidebar.tsx` | Collapsible sticky sidebar organized into `Overview`, `Money`, `Customers`, `Billing`, `Operations`, `Developers`, and `Preferences`; dynamically gates admin links by active role; includes workspace switcher |
| `AppHeader` & `CommandPalette` | `components/dashboard/AppHeader.tsx` | Responsive zero-overflow mobile/desktop topbar with `Ctrl+K` navigation palette, notifications popover, date range filter, and user menu |
| `PageHeader` & `Breadcrumbs` | `components/dashboard/PageHeader.tsx` | Consistent console page title, breadcrumb trail, live/demo badge, and right-aligned action slots |
| `DemoModeBadge` | `components/dashboard/DemoModeBadge.tsx` | Clear `DEMO DATA` vs `LIVE GATEWAY` mode indicator |
| `StatCard` | `components/dashboard/StatCard.tsx` | KPI display card with `tabular-money` formatting, period hints, trend badge, and hairline footer |
| `BalanceCard` | `components/dashboard/BalanceCard.tsx` | Multi-currency custody balance breakdown (Total, Available, Held) with deep link into `/dashboard/wallets` |
| `StatusBadge` (`TransactionStatus`) | `components/dashboard/StatusBadge.tsx` | Unified semantic status indicator supporting all Go transfer, risk, billing, dispute, and webhook states |
| `CurrencyAmount` | `components/dashboard/CurrencyAmount.tsx` | Integer minor-unit monetary display formatted safely without floats |
| `EmptyState`, `ErrorState`, `LoadingSkeleton`, `FeatureComingSoon`, `ConfirmDialog`, `ActivityTimeline`, `PaymentResult` | `components/dashboard/StateCards.tsx` | Standardized feedback, confirmation, quiet backend-boundary notices, and lifecycle timeline states |
| `CopyButton`, `ExportButton` | `components/dashboard/ActionButtons.tsx` | Clipboard feedback controls and CSV download triggers |

---

## 3. Forms, Charts, Tables, Marketing & 3D (`web/components/`)

| Component | Source File | Purpose |
|---|---|---|
| `DataTable` & `TransactionTable` | `components/tables/DataTable.tsx`, `TransactionTable.tsx` | Keyboard-accessible sortable/paginated TanStack Table with clickable row triggers & independent row action buttons |
| `ChartCard` & `ChartTooltip` | `components/charts/ChartPrimitives.tsx` | Recharts wrapper with empty-data fallback state and obsidian tabular tooltip |
| `CurrencySelector`, `AmountInput`, `SearchInput`, `DateRangePicker`, `FilterBar` | `components/forms/FinancialInputs.tsx` | Decimal minor-unit validated monetary controls and uniform filter bars |
| `AuthSplitFrame` | `components/forms/AuthSplitFrame.tsx` | Split-screen obsidian auth shell framing login, registration, onboarding, and password status pages |
| `PaynestLogo` | `components/PaynestLogo.tsx` | Custom geometric vector `P` emblem & Paynest wordmark |
| `MarketingNavbar`, `MarketingFooter`, `LandingSections` | `components/marketing/*.tsx` | Public marketing navigation, 12-section landing experience with interactive tabbed infrastructure showcase & developer code tabs |
| `PaynestHeroCanvas`, `PaynestHeroFallback` | `components/three/PaynestHeroScene.tsx` | Dynamic React Three Fiber layered 3D financial topology (`frameloop` paused when offscreen + Bloom + reduced-motion SVG fallback) |
| `PageFade`, `Reveal`, `StaggerGrid`, `StaggerItem`, `HoverGlowCard`, `ScrollProgress`, `LenisProvider` | `components/motion/*.tsx` | Harmonized motion curves (`cubic-bezier(0.2, 0, 0, 1)`), subtle hover elevation, and smooth scroll on marketing routes |
