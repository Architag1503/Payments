# Milestone 8 — Database Design & Migrations (`db/wallet/migrations/000019_disputes_chargebacks.up.sql`)

## 1. Schema Extensions
- **System Ledger Accounts** (`accounts`): `dispute_withheld` (credit), `chargeback_loss` (credit), `dispute_fee_expense` (credit), `dispute_recovered` (debit) across `EUR`, `GBP`, `INR`, `JPY`, `USD`.
- **Provider Capabilities** (`providers`): Added 11 boolean flags (`supports_dispute_notifications`, `supports_dispute_retrieval`, `supports_dispute_status_lookup`, `supports_evidence_submission`, `supports_evidence_file_uploads`, `supports_evidence_submission_updates`, `supports_dispute_withdrawal`, `supports_dispute_outcome_events`, `supports_dispute_fee_info`, `supports_dispute_reconciliation`, `allows_late_evidence_submission`).
- **Approval Policies** (`approval_policies`): Extended `operation_type` CHECK constraint to include `dispute.submit_evidence`, `dispute.withdraw`, `dispute.financial_adjustment`, and `dispute.discretionary_refund`.

## 2. New Tables (15 Tables)
1. `dispute_reason_mappings`: Normalized reason vocabulary & sandbox code mappings (`UNIQUE (provider_code, provider_reason_code)`).
2. `disputes`: Core lifecycle state, category, outcome/source, separated `financial_status`, foreign keys to payments/refunds/links/sessions/subscriptions/invoices/cycles/escrows/releases/refunds/splits/payouts, `primary_deadline_at`, `version` optimistic lock, `UNIQUE (provider_code, provider_dispute_ref)`, `UNIQUE (merchant_id, idempotency_key)`.
3. `dispute_references`: Immutable transaction snapshots (`UNIQUE (dispute_id, entity_type, entity_id)`).
4. `dispute_history`: Append-only timeline audit stream.
5. `dispute_assignments`: Reviewer assignments (`UNIQUE (dispute_id) WHERE active = true`).
6. `dispute_evidence`: Evidence item header with draft version tracking and `locked` flag post-submission.
7. `dispute_evidence_versions`: Append-only SHA-256 checksummed private S3 object references and malware scan status (`UNIQUE (evidence_id, version)`).
8. `dispute_evidence_access_log`: Append-only log of uploads, replacements, metadata views, presign requests, downloads, and deletion requests.
9. `dispute_submission_packages`: Immutable manifests with `manifest_sha256` (`UNIQUE (dispute_id, package_version)`).
10. `dispute_submissions`: Fenced leased external submissions (`UNIQUE (idempotency_key)`, `UNIQUE (package_id)`).
11. `dispute_deadlines`: Durable warning/escalation/expiry schedules with partial index on active rows.
12. `dispute_provider_events`: Provider webhook deduplication (`UNIQUE (provider_code, provider_event_id)`).
13. `dispute_financial_adjustments`: Ledger posting links (`ledger_tx_id`, `refund_id`, `reverses_adjustment_id`, `UNIQUE (idempotency_key)`, `CHECK (status <> 'POSTED' OR ledger_tx_id IS NOT NULL OR refund_id IS NOT NULL)`).
14. `dispute_notes`: Append-only `internal_only` and `merchant_visible` notes.
15. `dispute_reconciliation_records`: Provider-vs-internal discrepancy exceptions with resolution audit.

## 3. Least-Privilege Enforcement (`wallet_app`)
`UPDATE` and `DELETE` are explicitly revoked from `wallet_app` on append-only tables: `dispute_references`, `dispute_history`, `dispute_evidence_versions`, `dispute_evidence_access_log`, and `dispute_notes`.
