# Milestone 4 Routing & Administration API Reference

All routes are exposed through the **API Gateway** (`:8080`) using Paynest's existing **`/v1/...`** prefix convention (`Authorization: Bearer <Ed25519_JWT>`). Machine-readable OpenAPI 3.1 contract: [`api/openapi-milestone4.yaml`](../../api/openapi-milestone4.yaml). Interactive request collection: [`api/routing.http`](../../api/routing.http).

---

## 1. Provider Discovery, Health & Operations

| Method & Path | Role Required | Description |
|---|---|---|
| `GET /v1/providers` | `admin` or `reviewer` | List all registered providers with capabilities, circuit state, and live metrics |
| `GET /v1/providers/{id}` | `admin` or `reviewer` | Provider detail (`id` = UUID or `provider_code`) + recent circuit events + DB snapshots |
| `GET /v1/providers/{id}/health` | `admin` or `reviewer` | Live circuit breaker state and current rolling metrics |
| `GET /v1/providers/{id}/metrics` | `admin` or `reviewer` | Live `5m`/`15m`/`1h` windows plus persisted `5m`..`7d` snapshots |
| `GET /v1/providers/{id}/attempts` | `admin` or `reviewer` | Filterable attempt history (`?status=&from=&to=&limit=`) |
| `GET /v1/providers/{id}/fee-schedules` | `admin` or `reviewer` | List configured fee schedule versions |
| `POST /v1/providers/{id}/enable` | `admin` | Enable provider in DB & registry (`audit_log` recorded) |
| `POST /v1/providers/{id}/disable` | `admin` | Disable provider in DB & registry (`audit_log` recorded) |
| `PUT /v1/providers/{id}/capabilities` | `admin` | Update currencies, methods, regions, limits, RPM capacity (`audit_log` recorded) |
| `PUT /v1/providers/{id}/circuit-breaker` | `admin` | Configure circuit thresholds within anti-flapping bounds (`2..100` failures, `>=5s` windows) |
| `POST /v1/providers/{id}/circuit-breaker/reset` | `admin` | Manually reset circuit to `CLOSED` (`circuit_breaker_events` + `audit_log` recorded) |
| `POST /v1/providers/{id}/fee-schedules` | `admin` | Create active versioned fee schedule (`percentage_bps`, `fixed_fee`) |
| `POST /v1/providers/{id}/accounts` | `admin` | Upsert merchant provider sub-account binding (never returns `config_secret_ref`) |

---

## 2. Routing Policies & Analytics

| Method & Path | Authorization & Isolation | Description |
|---|---|---|
| `POST /v1/routing/policies` | `admin` (all scopes) or merchant (own `merchant*` scopes when enabled) | Create versioned routing policy |
| `GET /v1/routing/policies` | `admin`/`reviewer` see all; merchants isolated to own `merchant_id` | List policies (`?scope=&active=&merchant_id=&limit=`) |
| `GET /v1/routing/policies/{id}` | Owner merchant or `admin`/`reviewer` | Get policy details |
| `PATCH /v1/routing/policies/{id}` | Owner merchant or `admin` | Update policy (`version + 1` + immutable `routing_policy_versions`) |
| `POST /v1/routing/policies/{id}/activate` | Owner merchant or `admin` | Activate policy (bumps version, atomically deactivates scope conflict) |
| `POST /v1/routing/policies/{id}/deactivate` | Owner merchant or `admin` | Deactivate policy (bumps version) |
| `GET /v1/routing/policies/{id}/versions` | Owner merchant or `admin`/`reviewer` | Immutable policy version history |
| `GET /v1/routing/policies/{id}/distribution` | Owner merchant or `admin`/`reviewer` | Compare actual routed share % vs configured `provider_weights` |
| `GET /v1/routing/analytics` | `admin`/`reviewer` (or merchant-scoped to caller) | Aggregated decision distribution, failover/no-eligible counts, provider summary |

---

## 3. Routing Decision Audit & Payment Trace

| Method & Path | Authorization & Isolation | Description |
|---|---|---|
| `GET /v1/routing/decisions` | `admin`/`reviewer` or merchant-scoped (`?provider=&strategy=&from=&to=&cursor=&limit=`) | Paginated immutable routing decisions (`403` on cross-tenant `?merchant_id=`) |
| `GET /v1/routing/decisions/{id}` | Owner merchant or `admin`/`reviewer` | Retrieve single decision snapshot & score breakdown |
| `GET /v1/payments/{id}/routing` | Owning merchant, customer, `admin`, or `reviewer` | View all routing decisions and provider attempts linked to payment `{id}` |
