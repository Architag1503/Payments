# Milestone 6 — API Reference

All endpoints are routed through the API Gateway (`http://localhost:8080`) behind Ed25519 JWT authentication (`Authorization: Bearer <token>`), per-user rate limiting, tenant ownership checks, and `Idempotency-Key` enforcement for financial mutations. Full schema specification: [openapi-milestone6.yaml](file:///A:/GolangProjects/Payments/payments/api/openapi-milestone6.yaml). Interactive HTTP collection: [escrow-split.http](file:///A:/GolangProjects/Payments/payments/api/escrow-split.http).

---

## 1. Wallet Balance Breakdown
- `GET /v1/wallets/{id}/balance` — existing endpoint extended with `available_balance`, `held_balance`, `pending_payout_balance`, `total_balance` (`balance` continues to return spendable `available_balance`).
- `GET /v1/wallets/{id}/escrow-balance` — detailed breakdown separating `transfer_holds_balance` and `escrow_held_balance`.

---

## 2. Beneficiaries & Split Configurations

| Method & Path | Description | Auth / Validation |
|---|---|---|
| `POST /v1/beneficiaries` | Register wallet or tokenized provider beneficiary | Owner scoped; rejects PAN/CVV/IBAN/IFSC/secret patterns (`422`); checks provider `SupportsPayouts` (`422`) |
| `GET /v1/beneficiaries` | List merchant beneficiaries (`status`, `currency`, `limit`) | Owner scoped |
| `GET /v1/beneficiaries/{id}` | Retrieve beneficiary detail | Owner or `admin`/`reviewer` |
| `PATCH /v1/beneficiaries/{id}/status` | Update `active`/`inactive` or `kyc_status` | Owner or Ops (`verified` restricted in production) |
| `POST /v1/beneficiaries/{id}/deactivate` | Deactivate beneficiary | Owner or Ops |
| `GET /v1/beneficiaries/{id}/settlements` | List payouts for a beneficiary | Owner or Ops |
| `POST /v1/split-configs` | Create split config + immutable `v1` snapshot | Owner scoped; validates rules via rational `math/big` |
| `GET /v1/split-configs` | List merchant split configs (`active`, `currency`, `limit`) | Owner scoped |
| `GET /v1/split-configs/{id}` | Retrieve split config & immutable version history | Owner or Ops |
| `PUT /v1/split-configs/{id}` (also `PATCH`) | Create new immutable version (`v+1`); pinned escrows unaffected | Owner scoped |
| `POST /v1/split-configs/{id}/preview` | Deterministic minor-unit split preview (`gross_amount`, `version`) | Owner or Ops |
| `POST /v1/payment-links/{id}/split-config` | Attach active split configuration to payment link | Owner scoped; currency must match |
| `GET /v1/payments/{id}/allocations` | Retrieve immutable allocation snapshots for a payment | Merchant/Customer owner or Ops |

---

## 3. Escrow Arrangements & Lifecycle

| Method & Path | Description | Idempotency / RBAC |
|---|---|---|
| `POST /v1/escrows` | Create escrow arrangement (`internal_ledger_hold` or `provider_auth_hold`, `auto_hold`, `expires_at`) | Requires `Idempotency-Key` |
| `GET /v1/escrows` | Cursor-paginated list (`status`, `currency`, `view=merchant\|customer\|all`, `cursor`, `limit`) | `view=all` requires Ops |
| `GET /v1/escrows/{id}` | Full detail: arrangement, holds, releases, refunds, allocations, payouts, history | Merchant, Customer, or Ops |
| `POST /v1/escrows/{id}/pay` | Pay escrow via `paynest_wallet` or smart-routed provider checkout / delayed auth | Requires `Idempotency-Key` |
| `POST /v1/escrows/{id}/capture` | Capture full or partial delayed authorization & settle into escrow ledger | Requires `Idempotency-Key`; checks capability |
| `POST /v1/escrows/{id}/confirm-funding` | Confirm funding from a verified settled payment (`payment_id`) | Requires `Idempotency-Key` |
| `POST /v1/escrows/{id}/hold` | Place eligible `FUNDED` balance or merchant wallet funds on ledger hold | Requires `Idempotency-Key` |
| `POST /v1/escrows/{id}/release` | Release full or partial held amount, compute immutable allocations, queue payouts (`dispatch_payouts`) | Requires `Idempotency-Key`; Merchant/Admin only |
| `POST /v1/escrows/{id}/refund` | Refund full or partial un-released funds back to payer wallet or PSP | Requires `Idempotency-Key`; Merchant/Admin only |
| `POST /v1/escrows/{id}/cancel` | Cancel unfunded escrow (voids uncaptured provider auth if active) | Merchant/Admin |
| `POST /v1/escrows/{id}/dispute` | Restrict active escrow into `DISPUTED` state (blocks releases/refunds) | Merchant, Customer, or Ops |
| `POST /v1/escrows/{id}/resolve-dispute` | Resolve dispute (`resume`, `release`, `refund`) | Requires `Idempotency-Key` + `admin` or `reviewer` role (`403` otherwise) |
| `GET /v1/escrows/{id}/history` | Retrieve holds and state transition events | Owner, Customer, or Ops |
| `GET /v1/escrows/{id}/releases` | Retrieve release records & split allocation snapshots | Owner, Customer, or Ops |
| `GET /v1/escrows/{id}/refunds` | Retrieve refund attempts & settlement statuses | Owner, Customer, or Ops |

---

## 4. Beneficiary Payouts & Operations

| Method & Path | Description | Auth |
|---|---|---|
| `GET /v1/payouts` | Filter payouts (`escrow_id`, `beneficiary_id`, `status`, `limit`) | Merchant scoped or Ops |
| `GET /v1/payouts/{id}` | Retrieve payout instruction and append-only `payout_attempts` | Owner or Ops |
| `POST /v1/payouts/{id}/retry` | Safe retry (runs `LookupPayoutStatus` first if `UNKNOWN`/`PENDING`/`REQUIRES_RECONCILIATION`) | Owner or Ops |
| `GET /v1/escrow/summary` | Merchant escrow & payout summary (`currency`) | Authenticated Merchant |
| `GET /v1/admin/escrow/summary` | Platform summary | `admin` or `reviewer` |
| `POST /v1/admin/escrow/reconcile` | Trigger full wallet + escrow + split + payout double-entry reconciliation | `admin` or `reviewer` |
| `POST /v1/admin/escrow/worker-tick` | Run one durable expiration, lease recovery, and payout dispatch sweep | `admin` or `reviewer` |
