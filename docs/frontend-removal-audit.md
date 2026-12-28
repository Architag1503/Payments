# Frontend Removal Audit (`Architag1503/Payments`)

Complete pre-removal audit performed at Git commit `aacad0a385ee78ca37a3e7caffda9bf3da3d9e27` (backed up locally on branch `backup/pre-frontend-removal` before any destructive deletion).

---

## 1. Safe Git Checkpoint

- **Pre-removal `HEAD`:** `aacad0a385ee78ca37a3e7caffda9bf3da3d9e27` (`main`)
- **Backup branch created:** `backup/pre-frontend-removal` -> `aacad0a385ee78ca37a3e7caffda9bf3da3d9e27`
- **Rule honored:** Existing branches and history remain untouched; changes will only be committed locally without force-push or remote push unless explicitly approved.

---

## 2. Files & Directories Identified as Frontend-Specific (To Remove)

### A. Entire `web/` Next.js Application (`159` tracked source/config/test files + local build artifacts)
- `web/app/` — App Router marketing (`(marketing)/`), auth (`(auth)/`), standalone checkout (`(checkout)/`), authenticated command center (`(app)/`), Next.js BFF proxy routes (`api/auth/*`, `api/gateway/[...path]`), `globals.css`, `layout.tsx`, `icon.tsx`.
- `web/components/` — Core UI primitives (`ui/`), layout chrome (`MarketingNavbar`, `MarketingFooter`, `AppSidebar`, `AppHeader`), charts, tables, forms, motion wrappers (`MotionPrimitives`, `LenisProvider`), `PaynestLogo`, and Three.js hero (`PaynestHeroScene`).
- `web/features/` — Domain client views (`auth`, `customers`, `dashboard`, `fx`, `invoices`, `reports`, `risk`, `settings`, `transactions`, `transfers`, `wallet`, `webhooks`).
- `web/hooks/`, `web/providers/`, `web/stores/` — React Query hooks, session hook (`useSession`), Zustand `uiStore`.
- `web/lib/`, `web/types/` — Frontend API wrapper, BFF cookie helpers, Zod schemas, minor-unit formatters, CSS module declaration, TS interfaces.
- `web/mocks/` — Deterministic demo datasets and in-memory `MockPaynestStore`.
- `web/styles/` — CSS design tokens (`tokens.css`).
- `web/tests/` — Vitest unit/component suites and Playwright E2E specs.
- Frontend tooling/configs & generated outputs: `web/package.json`, `web/package-lock.json`, `web/tsconfig.json`, `web/next.config.ts`, `web/postcss.config.mjs`, `web/eslint.config.mjs`, `web/vitest.config.ts`, `web/playwright.config.ts`, `web/.env.example`, `web/.gitignore`, `web/node_modules/`, `web/.next/`, `web/test-results/`, `web/next-env.d.ts`, `web/tsconfig.tsbuildinfo`.

### B. Frontend-Only Documentation & README Section
- `docs/design-reference-audit.md` — Polar, Payload, and Ghost UI research notes
- `docs/paynest-ui-audit.md` — Pre-redesign `web/` UI inventory & gap analysis
- `docs/design-system.md` — Obsidian UI token specification
- `docs/ui-component-inventory.md` — `web/components/` inventory
- `docs/ui-redesign-implementation.md` — Frontend redesign report
- `README.md` lines 287–318 (`## Paynest Web Frontend (web/)`) — Frontend quickstart and Next.js notes appended to root documentation

---

## 3. Backend, Database, Infrastructure & Shared Artifacts (Strictly Preserve)

### A. Go Services & Shared Backend Packages (`192` `.go` files across `cmd/`, `internal/`, `db/`, plus generated `gen/`)
- **Microservice Entry Points (`cmd/` — 10 commands):** `cmd/gateway`, `cmd/auth`, `cmd/wallet`, `cmd/transfer`, `cmd/notification`, `cmd/webhook`, plus internal/ops tools (`cmd/chaos`, `cmd/devca`, `cmd/eventlog`, `cmd/webhook-receiver`).
- **Core Business Logic (`internal/`):** `auth`, `fx`, `gateway`, `notification`, `platform` (`postgres`, `storage`, `httpx`, `mtls`, `idempotency`, `outbox`, `metrics`, `otel`, etc.), `testkit`, `transfer`, `wallet`, `webhook`.
- **Contracts (`proto/`, `gen/`, `buf.yaml`, `buf.gen.yaml`, `sqlc.yaml`):** All gRPC `.proto` definitions, generated Go protobuf stubs, and sqlc config.
- **Root Go Configs (`go.mod`, `go.sum`, `staticcheck.conf`, `Makefile`, `Dockerfile`, `.dockerignore`):** Preserved completely (note `.dockerignore` already excluded `web/` via `*` allowlist!).

### B. PostgreSQL Schemas, Migrations & Neon Configuration (`55` `.sql` files in `db/`)
- `db/auth/`, `db/wallet/`, `db/transfer/`, `db/notification/`, `db/webhook/`, `db/migrations.go`
- `neon.ts` (`@neon/config/v1` config provisioning `payment-assets` private bucket — backend object storage config, **NOT** frontend)
- `.neon/` local Neon CLI state (gitignored)
- Note on root `.gitignore`: `node_modules/` on line 42 stays useful for `.neon` / future frontend installs cleanly.

### C. DevOps, CI, API Specs & Environment Files
- `docker-compose.yml`, `docker-compose.override.yml` — Preserved intact (port `3000` in `docker-compose.yml` is **Grafana**, not frontend!).
- `deploy/` — `helm/payments/*`, `kind/*`, `postgres/*`, `prometheus/*`, `grafana/*`, `chaos/*`.
- `.github/workflows/ci.yml` — Pure Go workflow (`go vet`, `staticcheck`, `go mod verify`, `govulncheck`, `buf lint`, `make test`, `make test-race`, Docker builds, k6 `loadtest`); contains zero frontend steps.
- `api/` (`gateway.http`, `transfers.http`, `fx.http`, `risk.http`, `reports.http`, `webhooks.http`) — HTTP REST test files for the Go Gateway.
- `.env` and `.env.example` — Audited key names safely; contain strictly Go/Neon/Redis/NATS/S3 variables (`GATEWAY_CORS_ORIGINS=http://localhost:5173` was already present prior to `web/` and supports any external frontend).
- Existing backend/architecture docs (`docs/00-Project-Overview.md`–`docs/16-Troubleshooting.md`, `docs/episodes/*`, `docs/neon-setup.md`).

---

## 4. Shared Dependencies & Coupling Assessment

- **Runtime/Compile Coupling:** **Zero.** The Go workspace (`go.mod`, `Dockerfile`, `docker-compose.yml`, `Makefile`, `deploy/helm/payments/`, `.github/workflows/ci.yml`) has no Go or build dependency on `web/`, Node.js, or Next.js.
- **Communication Direction:** Only `web/app/api/auth/*` and `web/app/api/gateway/[...path]/route.ts` consumed `http://localhost:8080`. Removing `web/` leaves all Go Gateway HTTP routes (`auth`, `wallets`, `transfers`, `fx`, `assets`, `webhooks`) unaffected.
- **Potential Risks Checked:**
  1. Active file handles if a dev server remained running (`task-1284` already canceled before audit; will verify removal completes cleanly).
  2. Accidentally leaving partial `web/` artifacts or UI-specific docs behind (`docs/design-*.md`, `docs/paynest-ui-audit.md`, `docs/ui-*.md`).
  3. Accidentally stripping non-frontend docs from `README.md` (`docs/neon-setup.md`, `docs/00-*` links).

---

## 5. Exact Deletion & Cleanup Plan

1. Delete the entire `web/` directory (`Remove-Item -Recurse -Force web`) including all Next.js routes, React components, Tailwind/PostCSS styles, frontend dependencies (`package.json`, `package-lock.json`, `node_modules`), and frontend test configs.
2. Delete the 5 UI-specific docs in `docs/` (`design-reference-audit.md`, `paynest-ui-audit.md`, `design-system.md`, `ui-component-inventory.md`, `ui-redesign-implementation.md`).
3. Edit [`README.md`](../README.md) to remove only the `## Paynest Web Frontend (web/)` section while keeping the backend & Neon setup documentation intact.
4. Keep `.env`, `.env.example`, `neon.ts`, `.gitignore`, `docker-compose.yml`, `deploy/`, `api/`, `cmd/`, `internal/`, `db/`, `proto/`, `gen/`, and `.github/workflows/ci.yml` untouched.
5. Run backend validation (`go fmt`, `go vet`, `go test -short`, `go build`, `docker compose config`, migration check, route/health check) and document results in [`frontend-removal-report.md`](frontend-removal-report.md).
