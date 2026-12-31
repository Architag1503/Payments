# Milestone 7 — Approval Request State Machine & Lifecycle

## 1. Valid States
- `DRAFT` — Initial optional staging state before submission (policies activated on submit).
- `PENDING_APPROVAL` — Active approval workflow with zero approvals recorded yet.
- `IN_REVIEW` — At least one valid approval decision has been recorded while remaining stage approvals are still required.
- `APPROVED` — All required approval stages have satisfied policy quorum and separation rules. **Note: No funds have moved yet.**
- `REJECTED` — Rejected by an eligible checker or override; permanently blocks execution.
- `EXPIRED` — Approval window elapsed prior to completion; permanently blocks execution.
- `CANCELLED` — Cancelled cleanly by authorized maker/owner prior to approval/execution.
- `EXECUTION_QUEUED` — Durable `approval_execution_records` instruction enqueued atomically upon final approval.
- `EXECUTING` — Leased execution worker holds an active `fencing_token` and is invoking originating financial validation/execution.
- `EXECUTION_SUCCEEDED` — Originating financial service validated and committed the underlying operation.
- `EXECUTION_FAILED` — Originating financial service rejected execution cleanly at execution time (e.g., cancelled underlying target or insufficient held balance).
- `EXECUTION_REQUIRES_REVIEW` — Cryptographic digest mismatch, ambiguous provider outcome, or retry exhaustion requiring manual ops verification.

---

## 2. Explicit Transition Table (`CanBecome`)

| From | Allowed Next States |
|---|---|
| `DRAFT` | `PENDING_APPROVAL`, `CANCELLED` |
| `PENDING_APPROVAL` | `PENDING_APPROVAL` (same/re-eval), `IN_REVIEW`, `APPROVED`, `REJECTED`, `EXPIRED`, `CANCELLED`, `EXECUTION_REQUIRES_REVIEW` |
| `IN_REVIEW` | `IN_REVIEW`, `APPROVED`, `REJECTED`, `EXPIRED`, `CANCELLED`, `EXECUTION_REQUIRES_REVIEW` |
| `APPROVED` | `EXECUTION_QUEUED`, `EXPIRED`, `CANCELLED`, `EXECUTION_REQUIRES_REVIEW` |
| `EXECUTION_QUEUED` | `EXECUTING`, `EXECUTION_SUCCEEDED`, `EXECUTION_FAILED`, `EXECUTION_REQUIRES_REVIEW` |
| `EXECUTING` | `EXECUTION_QUEUED`, `EXECUTION_SUCCEEDED`, `EXECUTION_FAILED`, `EXECUTION_REQUIRES_REVIEW` |
| `EXECUTION_REQUIRES_REVIEW` | `EXECUTION_QUEUED`, `EXECUTION_SUCCEEDED`, `EXECUTION_FAILED`, `CANCELLED` |
| `REJECTED`, `EXPIRED`, `CANCELLED`, `EXECUTION_SUCCEEDED`, `EXECUTION_FAILED` | *(Terminal — no further transitions)* |

---

## 3. Core Validation Invariants
1. Decisions apply **only** to stages whose status is `ACTIVE`.
2. Any attempt to approve/reject a `REJECTED`, `EXPIRED`, `CANCELLED`, or `EXECUTION_*` request returns conflict/expired (`409` / `422`).
3. Requests past `expires_at` fail approval attempts immediately (`ErrApprovalExpired`) rather than relying solely on background sweeps.
4. `APPROVED` and `EXECUTION_SUCCEEDED` are strictly separate checkpoints tracked on different tables (`approval_requests` vs `approval_execution_records`).
