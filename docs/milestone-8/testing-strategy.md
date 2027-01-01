# Milestone 8 — Testing Strategy & Automated Coverage

## 1. Unit Tests (`internal/dispute/unit_test.go`, `gateway`, `webhook`, `notification`)
- `TestDisputeStateMachineTransitions`: All valid and invalid transitions, external outcome provenance restrictions (`ErrProviderOutcomeRequired`), internal vs external reopen checks, expired late-submission guard.
- `TestReasonClassificationAndPriority`: 12 normalized reasons, anti-spoofing on internal provider codes, high-value threshold escalation.
- `TestSensitiveCardDataRejection`: Blocks raw PANs, CVVs, IBANs, and provider keys (`ErrCredentialsRejected`).
- `TestProviderCapabilitiesAndSandboxDisputes`: Explicit capability enforcement across `sandbox_a`, `sandbox_b`, and `sandbox_c`, HMAC webhook signature verification & dispute field parsing.
- `TestClamAVAndUnavailableScanner`: Verifies `skipped_unavailable` honesty and local TCP ClamAV `INSTREAM` clean/infected responses.
- Gateway proxy tests (`TestMilestone8DisputeRoutesAuthAndProxy`), webhook event catalog (`TestEscrowWebhookEventTypesRegistered`), and notification formatting (`TestComposePaymentEvents`).

## 2. Integration, Security, Concurrency & Failure-Injection Tests (`internal/dispute/integration_test.go`)
Runs against real PostgreSQL 17 and Redis via Testcontainers (`-race`), validating `wallet.Store.Reconcile()` after every test case:
1. `TestScenario1InternalDisputeWorkflowAndReopen`: Customer payment dispute creation, idempotency replay/conflict, reviewer assignment, visibility-filtered internal vs merchant notes, internal resolution, controlled reopen.
2. `TestScenario2And3ChargebackEvidenceAndWonSeparation`: Signed chargeback webhook ingestion, ledger withhold & fee postings, PDF validation & draft replacement (`v1` -> `v2`), short-lived download access logging, package SHA-256 assembly, provider submission, post-submission evidence lock, `WON` -> `RETURN_PENDING` separation, and `funds_returned` ledger settlement.
3. `TestScenario4LostNoDoubleDebitAndReversal`: Chargeback loss consumed from prior `dispute_withheld` (zero double-debit), duplicate & out-of-order late webhook protection, and balanced compensating reversal.
4. `TestScenario5And6ApprovalGatingRefundDuplicateAndEscrowRestriction`: M7 maker-checker gating on discretionary refund, existing-refund duplicate guard, escrow restriction blocking premature release and unlocking on internal resolution.
5. `TestScenario7And8AmbiguousTimeoutConcurrencyDeadlinesAndReconciliation`: Ambiguous timeout -> `UNKNOWN` -> `GetDispute` pre-retry lookup -> `SUBMITTED` without duplicate provider calls, malware/executable rejection, cross-tenant & `read_only_auditor` RBAC enforcement, deterministic clock deadline warning/expiry, and provider reconciliation discrepancy creation/resolution.
6. `TestConcurrencyPackageSubmissionAndRefundRaces`: 5-goroutine concurrent package submit race and 4-goroutine concurrent refund race ensuring strictly 1 winner and 0 ledger anomalies.
