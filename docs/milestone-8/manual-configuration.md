# Milestone 8 — Manual Configuration & Production Readiness Checklist

## 1. Environment Variables (`.env.example` — Placeholders Only)
| Variable | Default / Placeholder | Purpose |
|---|---|---|
| `WALLET_DISPUTE_WORKER_EVERY` | `15s` (Compose `10s`) | Sweep cadence for durable deadlines & fenced evidence submissions |
| `WALLET_DISPUTE_LEASE_TTL` | `30s` | Worker lease timeout before stuck submissions transition to `UNKNOWN` recovery |
| `DISPUTE_HIGH_VALUE_THRESHOLD_MINOR` | `10000000` | Minor-unit threshold triggering priority escalation during classification |
| `DISPUTE_CLAMAV_ADDR` | empty (`skipped_unavailable`) | Optional ClamAV `clamd` TCP `host:port` for real malware scanning |
| `STORAGE_BUCKET` / `AWS_*` | `payment-assets` | Private object storage for dispute evidence versions |
| `STORAGE_URL_TTL` | `5m` | Short-lived signed evidence download/upload URL TTL |

## 2. Production Readiness & Compliance Sign-Off Checklist (Human / Legal Required)
- [ ] **Provider Dispute APIs & Webhooks**: Obtain live merchant/partner dispute & representment scopes from PSP; never rely on sandbox defaults in production.
- [ ] **Reason Code & Deadline Tables**: Replace/populate `dispute_reason_mappings` per live provider and acquirer; do not assume one universal deadline across networks.
- [ ] **Malware Scanning**: Deploy ClamAV or approved scanning sidecar and configure `DISPUTE_CLAMAV_ADDR` prior to accepting untrusted uploads in production.
- [ ] **Custody, Reserve & Dispute Fee Terms**: Confirm legal reserve/holdback authority, dispute fee recovery terms, and chargeback liability allocation in merchant agreements.
- [ ] **Data Retention & Privacy**: Legal/DPO approval on evidence retention durations and deletion holds across jurisdictions (no automated PCI/regulatory compliance claimed from technical controls alone).
