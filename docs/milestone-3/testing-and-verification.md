# Milestone 3: Testing & Verification Record

All validations below were executed directly against real Go toolchains, ephemeral Docker Testcontainers (PostgreSQL 17, Redis 8, NATS 2.11), live Docker Compose microservices, and live **Neon PostgreSQL** (`production` branch `br-cool-fire-bo310kna`) + **Neon Object Storage** (`payment-assets`).

---

## 1. Static Checks & Unit Tests
- `go fmt ./...` -> clean (0 formatting diffs)
- `go vet ./...` -> exit `0`
- `go build ./...` -> exit `0`
- `buf lint` -> exit `0`
- `helm lint deploy/helm/payments --set image.tag=dev` -> `1 chart(s) linted, 0 chart(s) failed` (`helm=0`)
- `helm template payments deploy/helm/payments -f deploy/helm/payments/values-kind.yaml --set image.tag=dev` -> exit `0`
- `docker compose config --quiet` -> exit `0`
- `go test -short -count=1 ./...` -> all 18 test packages passed cleanly (`internal/fx`, `internal/provider/sandbox`, `internal/checkout`, `internal/webhook`, `internal/webhook/signature`, `internal/wallet`, `internal/gateway`, `internal/notification`, `internal/auth`, `internal/transfer`, `internal/transfer/risk`, `internal/platform/*`, `internal/neone2e`).

---

## 2. Full Integration & Race Detector Suites (Real Postgres 17 / Redis 8 / NATS)
Sequential full-container integration run (`go test -p 1 -v -count=1`):
- `internal/provider/sandbox` (`TestSandboxDeterministicScenariosAndWebhookVerification`) -> **PASS** (`2.898s`)
- `internal/checkout` (`TestPaymentLinkINRAndAtomicWalletCheckout`, `TestWalletCheckoutConcurrencyAndFailureSafety`, `TestSandboxProviderLifecycleCallbacksAndExpiration`) -> **PASS** (`6.123s`)
- `internal/webhook` (`TestProviderWebhookSecurityDedupRetryAndDLQ`, `TestWorker`) -> **PASS** (`4.751s`)
- `internal/webhook/signature` (`TestVerify`) -> **PASS** (`2.107s`)
- `internal/gateway` (`TestFromRPC`, `TestMilestone3GatewayRoutesAndSecurityHeaders`, `TestProxy`, `TestLimiter`, `TestLimiterIsAtomic`) -> **PASS** (`1.910s`)
- `internal/notification` (`TestComposePaymentEvents`, `TestCachedUsers`, `TestNotifyOnce`, `TestConsume`) -> **PASS** (`5.957s`)
- `internal/wallet` (including ledger invariants, holds, FX, assets, `TestReconcileFindsTampering`, `TestBooksBalanceUnderLoad`) -> **PASS** (`8.206s`)
- `internal/auth`, `internal/transfer`, `internal/transfer/risk`, `internal/platform/{config,health,httpx,idempotency,jobs,mtls,outbox,postgres,storage}` -> **PASS** (`2m14s` total)

Race detector run (`CGO_ENABLED=1 go test -p 1 -race -count=1` using UCRT64 64-bit GCC):
- `internal/fx` -> **PASS** (`2.386s`)
- `internal/provider/sandbox` -> **PASS** (`3.105s`)
- `internal/checkout` -> **PASS** (`12.707s`)
- `internal/webhook` -> **PASS** (`13.550s`)
- `internal/webhook/signature` -> **PASS** (`2.864s`)
- `internal/notification` -> **PASS** (`15.226s`)
- `internal/gateway` -> **PASS** (`9.502s`)

---

## 3. Dual-Database Migration & Neon Verification
- Local Docker Postgres migrations (`DATABASE_PROVIDER=local go run ./cmd/<svc> -migrate`):
  - `wallet`: `schema_version=13`
  - `webhook`: `schema_version=2`
- Neon PostgreSQL migrations (`go run ./cmd/<svc> -migrate` over direct unpooled `*_MIGRATION_DATABASE_URL`):
  - `wallet`: `schema_version=13`
  - `webhook`: `schema_version=2`
- Live Neon E2E (`NEON_E2E=1 go test -v -count=1 ./internal/neone2e -run TestNeonIntegration`): **PASS** (`58.182s`)
  - Verified all 5 databases over TLS 1.3 (`wallet` v13, `auth` v3, `transfer` v5, `notification` v1, `webhook` v2)
  - Verified `wallet_app` cannot `UPDATE` or `DELETE` `entries`, `transactions`, `payment_state_events`, or `provider_attempts` (`SQLSTATE 42501`), and cannot connect to `auth` (`SQLSTATE 42501`)
  - Verified 9 new system accounts (`INR` settlement/holds/fx/fx_fees + 5 `provider_clearing` currencies) & all 6 Milestone 3 tables
  - Verified `jobs.Elector` advisory locks over direct connection + full Neon S3 `payment-assets` upload/download/presign/delete cycle.

---

## 4. Live 6-Service Docker Compose End-to-End Walkthrough
Running full built stack (`auth`, `wallet`, `transfer`, `notification`, `webhook`, `gateway`, `postgres`, `nats`, `redis`, `mailpit`):
1. Registered & logged in Merchant and Customer (`INR` wallets opened; Customer deposited `5000.00 INR` / `500000` minor units).
2. Merchant registered signed webhook endpoint on `webhook` service subscribing to `wallet.payment.succeeded.v1`.
3. Merchant created `INR 2,500.00` Payment Link (`250000` minor units).
4. Opened Checkout Session and retrieved `GET /checkout/{session_token}` HTML (`200 OK`, displaying `2500.00 INR`, script-free CSP).
5. Executed Paynest Wallet checkout (`POST /v1/checkout/sessions/{id}/pay`): settled atomically (`status: SUCCEEDED`, `internal_transaction_id` linked).
6. Executed `sandbox_upi` checkout (`scenario: pending` -> `202 Accepted`, `PENDING`), then delivered HMAC-SHA256 signed provider webhook to `POST /v1/webhooks/providers/sandbox` -> processed asynchronously via `webhook` `ProviderWorker` -> NATS RPC `wallet.internal.provider_events.v1` -> settled `SUCCEEDED`.
7. Verified live balances (`customer = 250000 INR`, `merchant = 500000 INR`), live SQL `GET /v1/analytics/payments` breakdown (`total_payments: 2, succeeded_count: 2, succeeded_volume: 500000`), signed outbound merchant webhook delivery (`2/2` received & signature-verified), Mailpit email capture (`2` payment receipt emails), and `job_runs` (`reconcile`: `checks=8, discrepancies=[]`; `checkout-expire`: `succeeded`; `trial_balance`: `INR=0, USD=0, EUR=0`).
