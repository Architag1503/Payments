# Milestone 6 — Repeatable Sandbox End-to-End Guide

This guide documents both the automated HTTP live-stack demonstration script ([milestone6-demo.ps1](file:///A:/GolangProjects/Payments/payments/scripts/milestone6-demo.ps1)), the HTTP collection ([escrow-split.http](file:///A:/GolangProjects/Payments/payments/api/escrow-split.http)), and how Scenarios 1–9 are reproduced deterministically.

---

## 1. Automated Live Stack Demo (`scripts/milestone6-demo.ps1`)
When running the 6-service Docker Compose stack (`docker compose up -d --build`):
```powershell
Set-Location A:\GolangProjects\Payments\payments
.\scripts\milestone6-demo.ps1
```
The script:
1. Registers merchant, customer, beneficiary, and ops admin accounts (`auth` service) and grants admin/reviewer RBAC roles.
2. Creates INR wallets and deposits INR 50,000.00 into the customer wallet.
3. Executes **Scenarios 1 & 2**: creates INR 10,000.00 escrow (`internal_ledger_hold`), pays via wallet (`HELD`), releases INR 4,000.00 (`PARTIALLY_RELEASED`), releases remaining INR 6,000.00 (`RELEASED`), and replays the second `Idempotency-Key` without double movement.
4. Executes **Scenario 3**: registers wallet Beneficiary A (50%), sandbox external Beneficiary B (30% on `sandbox_a`), and Merchant Share (20%), funds INR 10,000.00, releases with `dispatch_payouts=true`, and verifies 3 split allocations totaling INR 10,000.00.
5. Triggers `/v1/admin/escrow/worker-tick` and `/v1/admin/escrow/reconcile`, asserting `discrepancies.Count == 0`.

---

## 2. Reproducing All 9 Scenarios Automatedly (Zero Manual Steps)
Every scenario (1 through 9) — including failure-injection cases (`ScenarioFail`, `ScenarioAmbiguousTimeout`, expired lease crash simulation, 2-goroutine concurrent release race, duplicate webhooks, dispute freeze, and test-clock expiration) — runs deterministically via:
```powershell
Set-Location A:\GolangProjects\Payments\payments
go test -v -count=1 ./internal/escrow
```
See [integration_test.go](file:///A:/GolangProjects/Payments/payments/internal/escrow/integration_test.go) for exact assertions mapped to Scenarios 1–9:
- **Scenario 1 (Basic Escrow)**: `TestScenario1And2_BasicEscrowHoldIsolationPartialReleaseAndReplay`
- **Scenario 2 (Partial Release + Duplicate Protection)**: `TestScenario1And2_BasicEscrowHoldIsolationPartialReleaseAndReplay`
- **Scenario 3 (50/30/20 Split + Snapshots)**: `TestScenario3And4And5And6_SplitsSnapshotsPayoutFailureAndAmbiguousTimeout`
- **Scenario 4 (Fixed & Fee Allocation Validation)**: `TestScenario3And4And5And6_...` & `TestSplitEngine_*`
- **Scenario 5 (Payout Failure + Reversal)**: `TestScenario3And4And5And6_...`
- **Scenario 6 (Ambiguous Payout Timeout + Lookup First)**: `TestScenario3And4And5And6_...`
- **Scenario 7 (Duplicate Webhook Delivery + Delayed Capture)**: `TestScenario7And8And9_...`
- **Scenario 8 (Concurrent Release Race)**: `TestScenario7And8And9_...`
- **Scenario 9 (Refund, Dispute Restriction, RBAC & Expiry Clock)**: `TestScenario7And8And9_...`
