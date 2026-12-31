# Milestone 7 — Sandbox End-to-End Guide

## 1. Prerequisites

1. Start full local stack via Docker Compose:
   ```powershell
   cd A:\GolangProjects\Payments\payments
   docker compose up --build -d
   ```
2. Verify all services pass `/healthz` and `wallet` has migrated cleanly to version `18`.
3. Run the automated repeatable PowerShell walkthrough:
   ```powershell
   .\scripts\milestone7-demo.ps1
   ```

## 2. Covered Interactive Scenarios (Scenarios 1–10)

All scenarios use repeatable HTTP calls via API Gateway (`http://localhost:8080`) with zero production credentials:

- **Users provisioned in demo/sandbox**:
  - Merchant Owner (`merchant_owner`): enrolls team members, configures policies, initiates escrow/refund/split changes. Cannot approve own requests (`422 maker_checker_violation`).
  - Finance Checker (`finance_checker`): single-stage reviewer.
  - Finance Manager (`finance_manager`) + Senior Approver (`senior_approver`): two-level sequential approvers.
  - Platform Operations / Admin (`admin`, `reviewer`): runs `POST /v1/admin/approval-worker/tick`, `POST /v1/admin/escrow/reconcile`, and emergency overrides.
- **Step-by-step HTTP Reference**: See [api/approvals.http](file:///A:/GolangProjects/Payments/payments/api/approvals.http) for standalone REST payloads covering:
  1. Single-approval payment refund (`POST /v1/payments/{id}/refund` -> `202` -> `POST /approve` -> `worker tick` -> `EXECUTION_SUCCEEDED`).
  2. Two-level escrow release (`Stage 1` -> `IN_REVIEW` -> `Stage 2` -> `EXECUTION_QUEUED` -> `RELEASED`).
  3. Checker rejection (`POST /reject` -> permanent `REJECTED`, execution blocked).
  4. Membership revocation (`DELETE /v1/merchants/{m}/memberships/{u}` -> immediate `403`).
  5. Policy versioning (`PUT /v1/approval-policies/{id}` -> open requests keep v1 snapshot).
  6. Double-entry verification (`POST /v1/admin/escrow/reconcile` -> `discrepancies: []`).

## 3. Cleanup

- Reset local Docker volumes cleanly between fresh demonstrations:
  ```powershell
  docker compose down -v
  ```
