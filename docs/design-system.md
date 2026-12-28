# Paynest Design System Specification

> Central visual language blending Stripe-grade financial rigor, Apple visual polish, Polar's monochromatic dark clarity, Payload's hairline architectural grid discipline, and Ghost's editorial typography.

---

## 1. Visual Philosophy

**Direction:** Dark Obsidian Minimalism + Architectural Hairlines + Selective Glassmorphism + Purposeful 3D & Motion.

- **Readable first, decorative never:** Operations dashboards prioritize crisp figure legibility (`tabular-nums`), thin `1px` borders, and calm contrast. Glassmorphic translucency is reserved strictly for sticky navigation bars, command palettes, hero floating visuals, and floating overlays.
- **Honest financial states:** Live backend endpoints (`NEXT_PUBLIC_DATA_MODE=api`), seeded demo datasets (`DEMO DATA`), and internal/preview modules always carry clear status indicators without fabricated metrics or fake completed transactions.

---

## 2. Semantic Color & Surface Tokens (`web/styles/tokens.css`)

| Role | Token | Value | Usage |
|---|---|---|---|
| Canvas background | `--pn-bg` | `#080B12` | Root viewport canvas, page backdrops |
| Secondary surface | `--pn-bg-secondary` | `#0D1220` | Sidebar rail, subtle table headers, code blocks, inset trays |
| Elevated surface | `--pn-surface` | `#121A29` | Primary cards, charts, setting panels, modals |
| Higher elevation | `--pn-surface-elevated` | `#182235` | Dropdowns, popovers, selected nav items, hover cards |
| Glass surface | `--pn-glass` | `rgba(255, 255, 255, 0.045)` | Sticky headers, floating 3D UI overlays, command bar (`backdrop-blur-xl`) |
| Hairline border | `--pn-border` | `rgba(255, 255, 255, 0.09)` | Card outlines, architectural grid dividers, table rows |
| Strong control border | `--pn-border-strong` | `rgba(255, 255, 255, 0.18)` | Form inputs, secondary button edges, interactive focus boundaries |
| Primary brand accent | `--pn-primary` | `#635BFF` | Primary CTAs, active indigo rings, primary data bars |
| Primary hover | `--pn-primary-hover` | `#746DFF` | Button hover elevation |
| Secondary accent | `--pn-cyan` | `#27C5FF` | Monospace identifiers, payment flow lines, active cursors |
| Primary text | `--pn-text` | `#F5F7FC` | Headings, monetary balances, active nav links |
| Secondary text | `--pn-text-secondary` | `#A0AABD` | Descriptions, table sub-labels, subtitles |
| Muted text | `--pn-text-muted` | `#697589` / `#7C889E` | Eyebrows, section headers, timestamps (accessible AA contrast on `#080B12`) |
| Success | `--pn-success` | `#22C58B` | Settled ledger credits, active endpoints, passed checks |
| Warning | `--pn-warning` | `#F5B942` | In-review holds, expiring quotes, `DEMO DATA` markers |
| Danger | `--pn-danger` | `#F06472` | Failed transfers, validation errors, destructive confirms |

---

## 3. Typography Hierarchy

- **UI Sans:** `var(--font-geist-sans)` (`Geist Sans` + system fallbacks) for interface labels, headings, and editorial prose.
- **Technical Mono:** `var(--font-geist-mono)` (`Geist Mono`) paired with `font-variant-numeric: tabular-nums` for UUIDs, monetary figures, webhook payloads, timestamps, and CLI snippets.

| Scale Role | Classes / Sizing | Weight & Tracking | Usage |
|---|---|---|---|
| Display Hero | `text-4xl sm:text-5xl lg:text-[3.75rem] leading-[1.04]` | `600`, `-0.03em` | Landing hero (`Move money with clarity. Build with confidence.`) |
| Marketing Section H2 | `text-3xl sm:text-4xl leading-[1.12]` | `600`, `-0.025em` | Homepage & product section headers |
| App Page Title | `text-2xl sm:text-[1.75rem] leading-[1.2]` | `600`, `-0.02em` | Console titles (`Good morning, welcome back.`) |
| Card Title / Panel | `text-sm` to `text-base font-semibold` | `600`, `-0.01em` | KPI panels, chart headers, tables |
| Eyebrow / Overline | `text-[11px] font-mono uppercase tracking-[0.14em]` | `500`, `+0.14em` | Section labels & sidebar categories |
| Table / Form Body | `text-xs` (`12px`) to `text-sm` (`14px`) | `450–500` | Ledger rows, form labels, inspector metadata |

---

## 4. Spacing, Grid Rhythm & Surfaces

- **Spacing Rhythm:** Base `4px` (`0.25rem`) grid; generous marketing section vertical rhythm (`py-20 lg:py-28`); clean console outer gutters (`px-4 sm:px-6 lg:px-8 py-6`).
- **Architectural Grid (`paynest-arch-grid`):** Hairline `1px solid var(--pn-border)` vertical/horizontal cell boundaries with subtle `+` crosshair corner markers inspired by Payload CMS.
- **Radii Scale:**
  - Controls / inputs / badges: `8px` (`rounded-lg`) / `9999px` pills
  - Standard cards & panels: `12px` (`rounded-xl`)
  - Elevated feature / hero / modal frames: `16px` (`rounded-2xl`)
- **Form Discipline:** Standardized `36px` (`h-9`) default field height, crisp `var(--pn-border-strong)` borders, `#635BFF` subtle focus halo (`ring-2 ring-[#635BFF]/30`), and inline destructive validation markers.

---

## 5. Motion & 3D Budget

- **Durations & Curves (`tokens.css` & `MotionPrimitives.tsx`):**
  - `--pn-ease-standard`: `cubic-bezier(0.2, 0, 0, 1)`
  - `--pn-duration-fast`: `150ms` (hovers, dropdowns, badges, button press)
  - `--pn-duration-base`: `220ms` (modals, slide drawers, page fades, staggered KPI grids)
- **Hero 3D (`PaynestHeroScene.tsx`):** Dynamic client load (`ssr: false`), IntersectionObserver pause when offscreen, capped bloom, crisp wireframe/glass ledger geometry + streaming transaction pulses, SVG fallback (`PaynestHeroFallback`) for reduced motion or non-WebGL contexts. Never mounted inside dashboard routes.
- **Scroll Storytelling:** GSAP `ScrollTrigger` reveals below-the-fold marketing sections while keeping above-the-fold hero headings and CTAs immediately visible at `opacity: 1`; `LenisProvider` applied exclusively to `(marketing)`.
