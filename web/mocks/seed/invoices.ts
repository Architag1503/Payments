export interface SeedInvoice {
  id: string;
  invoiceNumber: string;
  customerId: string;
  customerName: string;
  customerEmail: string;
  currency: string;
  amountMinor: number;
  status: "paid" | "pending" | "overdue";
  issuedAt: string;
  dueDate: string;
  lineItems: { label: string; quantity: number; unitMinor: number }[];
}

export const SEED_INVOICES: SeedInvoice[] = [
  {
    id: "inv-2026-081",
    invoiceNumber: "PN-2026-0081",
    customerId: "cus-901",
    customerName: "Okafor Global Logistics Ltd",
    customerEmail: "treasury@okafor-logistics.example",
    currency: "USD",
    amountMinor: 250_000,
    status: "paid",
    issuedAt: "2026-12-15T09:00:00Z",
    dueDate: "2026-12-30T23:59:59Z",
    lineItems: [
      { label: "Enterprise Ledger Volume Tier", quantity: 1, unitMinor: 200_000 },
      { label: "Multi-Region Webhook Relay Add-on", quantity: 1, unitMinor: 50_000 },
    ],
  },
  {
    id: "inv-2026-082",
    invoiceNumber: "PN-2026-0082",
    customerId: "cus-902",
    customerName: "Nordic Freight Clearing AB",
    customerEmail: "finance@nordicfreight.example",
    currency: "EUR",
    amountMinor: 145_000,
    status: "pending",
    issuedAt: "2026-12-22T10:30:00Z",
    dueDate: "2027-01-06T23:59:59Z",
    lineItems: [
      { label: "Cross-Currency Settlement Window", quantity: 1, unitMinor: 145_000 },
    ],
  },
  {
    id: "inv-2026-083",
    invoiceNumber: "PN-2026-0083",
    customerId: "cus-904",
    customerName: "Thames Cloud Computing UK",
    customerEmail: "billing@thamescloud.example",
    currency: "GBP",
    amountMinor: 89_000,
    status: "overdue",
    issuedAt: "2026-12-01T08:00:00Z",
    dueDate: "2026-12-20T23:59:59Z",
    lineItems: [
      { label: "Dedicated Compliance Evidence Vault", quantity: 1, unitMinor: 89_000 },
    ],
  },
];
