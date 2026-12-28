import type { WebhookDelivery, WebhookEndpoint } from "@/types/paynest";

export const SEED_WEBHOOK_ENDPOINTS: WebhookEndpoint[] = [
  {
    id: "0195f600-0001-7000-8000-000000000001",
    user_id: "0195f100-0001-7000-8000-000000000001",
    url: "https://hooks.merchant.example/paynest/events",
    event_types: ["transfer.completed.v1", "transfer.failed.v1", "transfer.review_required.v1"],
    created_at: "2026-11-10T12:00:00Z",
    source: "demo",
  },
  {
    id: "0195f600-0002-7000-8000-000000000002",
    user_id: "0195f100-0001-7000-8000-000000000001",
    url: "https://risk-ops.internal.example/webhooks/alerts",
    event_types: ["transfer.review_required.v1"],
    created_at: "2026-12-01T09:30:00Z",
    source: "demo",
  },
];

export const SEED_WEBHOOK_DELIVERIES: WebhookDelivery[] = [
  {
    id: "0195f610-0001-7000-8000-000000000001",
    endpoint_id: "0195f600-0001-7000-8000-000000000001",
    event_id: "0195f620-0001-7000-8000-000000000001",
    event_type: "transfer.completed.v1",
    payload: JSON.stringify(
      {
        type: "transfer.completed.v1",
        data: { transfer_id: "0195f400-0001-7000-8000-000000000001", amount: 25000, currency: "USD" },
      },
      null,
      2,
    ),
    state: "succeeded",
    attempts: 1,
    next_attempt_at: "2026-12-28T06:10:03Z",
    last_status: 200,
    last_error: "",
    last_response_ms: 84,
    created_at: "2026-12-28T06:10:03Z",
  },
  {
    id: "0195f610-0002-7000-8000-000000000002",
    endpoint_id: "0195f600-0001-7000-8000-000000000001",
    event_id: "0195f620-0002-7000-8000-000000000002",
    event_type: "transfer.review_required.v1",
    payload: JSON.stringify(
      {
        type: "transfer.review_required.v1",
        data: { transfer_id: "0195f400-0002-7000-8000-000000000002", amount: 150000, currency: "USD" },
      },
      null,
      2,
    ),
    state: "failed",
    attempts: 4,
    next_attempt_at: "2026-12-28T09:15:02Z",
    last_status: 503,
    last_error: "upstream receiver returned 503 Service Unavailable",
    last_response_ms: 412,
    created_at: "2026-12-28T08:15:03Z",
  },
  {
    id: "0195f610-0003-7000-8000-000000000003",
    endpoint_id: "0195f600-0001-7000-8000-000000000001",
    event_id: "0195f620-0003-7000-8000-000000000003",
    event_type: "transfer.failed.v1",
    payload: JSON.stringify(
      {
        type: "transfer.failed.v1",
        data: { transfer_id: "0195f400-0003-7000-8000-000000000003", amount: 75000, currency: "USD" },
      },
      null,
      2,
    ),
    state: "pending",
    attempts: 2,
    next_attempt_at: "2026-12-28T10:05:00Z",
    last_status: 429,
    last_error: "rate limited by receiver; exponential backoff scheduled",
    last_response_ms: 195,
    created_at: "2026-12-26T16:12:02Z",
  },
];
