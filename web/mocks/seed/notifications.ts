import type { NotificationItem } from "@/types/paynest";

export const SEED_NOTIFICATIONS: NotificationItem[] = [
  {
    id: "ntf-01",
    category: "security",
    title: "High-value transfer flagged for review",
    body: "Transfer TRF-2026-4412 ($1,500.00 USD) held pending manual reviewer verdict.",
    read: false,
    created_at: "2026-12-28T08:15:03Z",
  },
  {
    id: "ntf-02",
    category: "transaction",
    title: "Treasury deposit settled",
    body: "$50,000.00 USD credited to Primary USD Treasury via idempotency key dep-9841-a1c2.",
    read: false,
    created_at: "2026-12-28T09:42:05Z",
  },
  {
    id: "ntf-03",
    category: "system",
    title: "Webhook delivery retry queued",
    body: "Delivery 0195f610-0002 failed with HTTP 503; exponential backoff active.",
    read: true,
    created_at: "2026-12-28T08:18:00Z",
  },
  {
    id: "ntf-04",
    category: "system",
    title: "Daily ledger reconciliation passed",
    body: "0 discrepancies across USD, EUR, GBP ledger accounts and outbox offsets.",
    read: true,
    created_at: "2026-12-28T02:00:14Z",
  },
];
