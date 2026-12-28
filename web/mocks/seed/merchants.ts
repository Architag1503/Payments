export interface SeedMerchant {
  id: string;
  name: string;
  country: string;
  defaultCurrency: string;
  kybStatus: "verified" | "pending_review" | "action_required";
  monthlyVolumeMinor: number;
  created_at: string;
}

export const SEED_MERCHANTS: SeedMerchant[] = [
  {
    id: "mrc-0195f700-01",
    name: "Apex Cloud Commerce Pvt Ltd",
    country: "IN",
    defaultCurrency: "INR",
    kybStatus: "verified",
    monthlyVolumeMinor: 84200000,
    created_at: "2026-09-14T10:00:00Z",
  },
  {
    id: "mrc-0195f700-02",
    name: "Northstar Logistics Inc.",
    country: "US",
    defaultCurrency: "USD",
    kybStatus: "verified",
    monthlyVolumeMinor: 19240000,
    created_at: "2026-10-03T15:30:00Z",
  },
  {
    id: "mrc-0195f700-03",
    name: "Veridian Mobility GmbH",
    country: "DE",
    defaultCurrency: "EUR",
    kybStatus: "pending_review",
    monthlyVolumeMinor: 6150000,
    created_at: "2026-12-11T08:45:00Z",
  },
];

export interface SeedPaymentLink {
  id: string;
  title: string;
  customer: string;
  amountMinor: number;
  currency: string;
  status: "active" | "paid" | "expired" | "canceled";
  expires_at: string;
  created_at: string;
}

export const SEED_PAYMENT_LINKS: SeedPaymentLink[] = [
  {
    id: "lnk-9284-a1",
    title: "Enterprise API Infrastructure — Q1 Retainer",
    customer: "Apex Cloud Commerce",
    amountMinor: 250000,
    currency: "USD",
    status: "active",
    expires_at: "2027-01-15T23:59:59Z",
    created_at: "2026-12-27T11:00:00Z",
  },
  {
    id: "lnk-9283-b4",
    title: "Annual Compliance Advisory Fee",
    customer: "Veridian Mobility GmbH",
    amountMinor: 125000,
    currency: "EUR",
    status: "paid",
    expires_at: "2027-01-05T23:59:59Z",
    created_at: "2026-12-24T09:15:00Z",
  },
  {
    id: "lnk-9281-c9",
    title: "Mumbai Fulfillment Settlement",
    customer: "Kiran Retail Group",
    amountMinor: 499900,
    currency: "INR",
    status: "active",
    expires_at: "2027-01-10T23:59:59Z",
    created_at: "2026-12-26T14:20:00Z",
  },
];

export const SEED_SUBSCRIPTIONS = [
  { id: "sub-01", plan: "Paynest Scale", customer: "Apex Cloud Commerce", billing: "Monthly", amountMinor: 49900, currency: "USD", nextBilling: "2027-01-01", status: "active" as const },
  { id: "sub-02", plan: "Treasury Ledger Pro", customer: "Northstar Logistics", billing: "Annual", amountMinor: 399000, currency: "USD", nextBilling: "2027-10-03", status: "active" as const },
  { id: "sub-03", plan: "Multi-Currency FX", customer: "Veridian Mobility", billing: "Monthly", amountMinor: 19900, currency: "EUR", nextBilling: "2027-01-11", status: "paused" as const },
];

export const SEED_ROUTING_RULES = [
  { id: "rt-1", name: "High-value USD Domestic Corridor", condition: "currency == USD && amount >= 100000", primary: "Internal Saga Hold -> Capture", fallback: "Manual Review Queue (:9083)", priority: 1, successRate: 99.4, enabled: true },
  { id: "rt-2", name: "Multi-Currency Quote Execution", condition: "from != to", primary: "Wallet FX Quote (devrates / provider)", fallback: "Reject if quote expired", priority: 2, successRate: 99.8, enabled: true },
  { id: "rt-3", name: "High-velocity Safeguard", condition: "transfers_10m > 5", primary: "Hold + Transfer Review Required", fallback: "Compensating release", priority: 3, successRate: 100, enabled: true },
];

export const SEED_ESCROWS = [
  { id: "esc-01", title: "Freight Container Release #409", buyer: "Northstar Logistics", beneficiary: "Bob Okafor — Supplier", amountMinor: 42000, currency: "USD", state: "held" as const, updatedAt: "2026-12-28T09:50:01Z" },
  { id: "esc-02", title: "Cross-border Milestone #12", buyer: "Veridian Mobility", beneficiary: "EuroHub Customs", amountMinor: 310000, currency: "EUR", state: "held" as const, updatedAt: "2026-12-27T18:10:00Z" },
  { id: "esc-03", title: "Completed Hardware Batch", buyer: "Apex Cloud Commerce", beneficiary: "Shenzhen Components", amountMinor: 185000, currency: "USD", state: "captured" as const, updatedAt: "2026-12-23T12:00:00Z" },
];

export const SEED_SPLITS = [
  { id: "spl-01", rule: "Marketplace Escrow 85/12/3", beneficiaries: [{ name: "Merchant Wallet", bps: 8500 }, { name: "Platform Take Rate", bps: 1200 }, { name: "Reserve Pool", bps: 300 }], status: "active" as const },
  { id: "spl-02", rule: "FX Fee Allocation", beneficiaries: [{ name: "Settlement Account", bps: 9950 }, { name: "fx_fees System Account", bps: 50 }], status: "active" as const },
];

export const SEED_APPROVALS = [
  { id: "apr-01", subject: "Transfer TRF-2026-4412 ($1,500.00)", requester: "Transfer Orchestrator", level: "Level 1 — Risk Reviewer", status: "pending" as const, requestedAt: "2026-12-28T08:15:02Z" },
  { id: "apr-02", subject: "Merchant KYB Activation — Veridian Mobility", requester: "Compliance Ops", level: "Level 2 — Ops Admin", status: "pending" as const, requestedAt: "2026-12-27T16:40:00Z" },
  { id: "apr-03", subject: "Reconciliation Exception Closeout", requester: "Ledger Reconcile Job", level: "Finance Lead", status: "approved" as const, requestedAt: "2026-12-25T02:05:00Z" },
];

export const SEED_DISPUTES = [
  { id: "dsp-2026-019", reference: "TRF-2026-4399", counterParty: "Kiran Retail Group", amountMinor: 89000, currency: "USD", reason: "Duplicate invoice claim", status: "evidence_submitted" as const, openedAt: "2026-12-24T10:15:00Z" },
  { id: "dsp-2026-014", reference: "STL-2026-9710", counterParty: "Northstar Logistics", amountMinor: 42000, currency: "USD", reason: "Partial shipment shortfall", status: "under_review" as const, openedAt: "2026-12-21T14:30:00Z" },
];

export const SEED_RECONCILIATION = [
  { id: "job-94", ranAt: "2026-12-28T02:00:12Z", status: "succeeded" as const, matchedAccounts: 24, discrepancies: 0, deltaMinor: 0, currency: "USD" },
  { id: "job-93", ranAt: "2026-12-27T02:00:14Z", status: "succeeded" as const, matchedAccounts: 24, discrepancies: 0, deltaMinor: 0, currency: "USD" },
  { id: "job-92", ranAt: "2026-12-26T02:00:19Z", status: "exception" as const, matchedAccounts: 23, discrepancies: 1, deltaMinor: 2500, currency: "USD" },
];
