# Milestone 7 — RBAC, Permissions & Tenant Membership Model

## 1. Existing RBAC Reuse & Extension Strategy
- `auth` service ([internal/auth](file:///A:/GolangProjects/Payments/payments/internal/auth/service.go)) continues owning global authentication (`users`, `refresh_tokens`, Ed25519 JWT signing, and global platform roles `'reviewer' | 'admin'`).
- Existing `auth.users` rows receive **zero automatic approval permissions**.
- Tenant-scoped approval permissions reside in `merchant_memberships` (`wallet` DB migration `000018`), evaluated live on every request so role/permission revocations take effect immediately without waiting for JWT expiration.

---

## 2. Granular Approval Permissions

| Permission | Description |
|---|---|
| `approval.policy.read` | View merchant approval policies and version history |
| `approval.policy.create` | Draft new approval policies |
| `approval.policy.update` | Create new policy versions |
| `approval.policy.activate` | Activate or deactivate approval policy versions |
| `approval.request.create` | Submit or trigger approval-gated financial operations |
| `approval.request.read` | Inspect approval requests, stage state, and execution status |
| `approval.request.cancel` | Cancel eligible pending requests prior to execution |
| `approval.request.approve` | Cast approval decisions on eligible active stages |
| `approval.request.reject` | Reject pending approval requests with mandatory reason |
| `approval.request.escalate` | Escalate overdue active stages to escalation roles |
| `approval.audit.read` | Query immutable `approval_audit_events` & metrics |
| `approval.admin.override` | Perform emergency administrative override (`admin` JWT role also required) |

---

## 3. Standard Role Templates (No Auto-Privilege Escalation)

| Role (`role_name`) | Default Permission Set |
|---|---|
| `merchant_owner` | `policy.{read,create,update,activate}`, `request.{create,read,cancel}`, `audit.read` *(omits `approve`/`reject` by default to uphold policy-admin separation)* |
| `finance_maker` | `request.{create,read,cancel}` |
| `finance_checker` | `request.{read,approve,reject}` |
| `finance_manager` | `policy.read`, `request.{create,read,approve,reject,escalate}` |
| `senior_approver` | `request.{read,approve,reject,escalate}`, `audit.read` |
| `compliance_reviewer` | `policy.read`, `request.{read,approve,reject}`, `audit.read` |
| `platform_admin` | `policy.read`, `request.{read,escalate}`, `audit.read`, `admin.override` |
| `read_only_auditor` | `policy.read`, `request.read`, `audit.read` |

Self-granting `approval.request.approve` or `approval.admin.override` (`user_id == caller_id`) via membership endpoints is forbidden server-side unless performed by a separate authorized platform `admin`.
