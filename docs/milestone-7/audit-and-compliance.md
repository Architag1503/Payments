# Milestone 7 — Audit History & Compliance Record

## 1. Dual Audit Architecture

Every significant Milestone 7 state change commits two complementary immutable records inside the same database transaction as the business write:

1. **Domain-Structured Trail (`approval_audit_events`)**:
   - Captures `approval_request_id`, `merchant_id`, `actor_id`, `actor_role`, `actor_permissions[]`, `event_type`, `from_state`, `to_state`, `decision`, `policy_id`, `policy_version`, `request_digest`, `execution_ref`, `reason`, `correlation_id`, safely redacted `metadata`, and UTC `created_at`.
2. **Cross-Platform Audit Log (`wallet.audit_log`)**:
   - Appends high-risk governance actions (`approval.policy.*`, `approval.request.decided`, `approval.request.overridden`, `approval.execution.*`, `approval.integrity_mismatch`, `merchant.membership.*`, `merchant.suspended`) with `trace_id`, `request_id`, and mTLS peer (`audit.Record`).

---

## 2. Database-Enforced Immutability & Honest Security Framing

- Runtime database role `wallet_app` holds strictly `SELECT, INSERT` on `approval_audit_events`, `approval_decisions`, `approval_request_snapshots`, `approval_policy_versions`, and `approval_policy_stages` (`REVOKE UPDATE, DELETE`).
- **Operational Honesty**: Application-role `REVOKE UPDATE, DELETE` and cryptographic request digests (`digest_sha256` / `digest_hmac`) protect against application bugs, runtime privilege escalation, and parameter-swap attacks; **they do not prevent tampering by a privileged database administrator (`wallet_owner`/superuser) who possesses DBA credentials**. Production deployments should stream `approval_audit_events` to WORM/immutable external SIEM storage for regulatory non-repudiation.
