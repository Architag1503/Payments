# Milestone 7 — Maker-Checker & Separation-of-Duties Controls

## 1. Enforced Server-Side Invariants

Every approval vote (`approve`, `reject`, or `override`) passes seven server-side checks inside the locked transaction (`approval_requests FOR UPDATE`):

1. **Authenticated Human Principal Required**: Caller identity (`approver_id`) is derived strictly from `authn.UserID(ctx)` after Ed25519 JWT signature/issuer/audience verification. Client body fields like `approver_id` or `roles` are rejected/ignored. Service accounts (`service_account` role or mTLS `/internal/*`) are explicitly blocked (`ErrServiceAccountForbidden`).
2. **Merchant Tenant Isolation & Status**: Caller must hold an `active` row in `merchant_memberships` for `req.MerchantID`, and `merchant_controls.status` must not be `'suspended'`. Cross-merchant lookups return `404 Not Found`.
3. **Live Revocation Check**: Permissions (`required_permissions`, `allowed_roles`, and `excluded_roles`) are queried from Postgres (`merchant_memberships`) inside the decision transaction — never trusted from cached 15-minute JWT role arrays.
4. **Maker-Checker Separation (`require_maker_checker`)**: If enabled on the policy version, `approver_id == req.InitiatedBy` is strictly rejected (`ErrMakerCannotApprove`).
5. **No Duplicate Stage Voting & Multi-Slot Isolation**:
   - `UNIQUE (stage_id, approver_id)` in `approval_decisions` guarantees a user can never vote twice on the same stage even under concurrent requests.
   - When `allow_multi_slot_same_approver = false`, any existing `APPROVE` decision by `approver_id` on another stage of `approval_request_id` blocks voting (`ErrDuplicateApproverAcrossStages`).
6. **Beneficiary Self-Approval Block (`block_beneficiary_approver`)**: When `recipient_user_id != nil` (e.g., recipient wallet owner on `wallet.transfer`, beneficiary owner on `payout.initiate`), `approver_id == *recipient_user_id` is blocked (`ErrBeneficiarySelfApproval`).
7. **Policy Creator Separation (`block_policy_creator_approval`)**: For `policy.activate`, a user cannot approve activation of a policy version they authored (`policyVersion.CreatedBy == approver_id`).
8. **Delegation Safety**: If `delegated_from` is used, `approval_delegations` must be `active`, within `[starts_at, expires_at]`, match `operation_type`, belong to `merchant_id`, **and still obeys all maker-checker invariants** (neither `delegator_id == initiated_by` nor `delegate_id == initiated_by` may bypass maker-checker!).
9. **Authorized Override**: `POST /v1/admin/approval-requests/{id}/override` requires platform JWT role `admin` **AND** server permission `approval.admin.override`, writes mandatory `reason`, records both `approval_audit_events` (`admin.override`) and `wallet.audit_log`, and cannot override integrity-tampered requests without re-validation.
