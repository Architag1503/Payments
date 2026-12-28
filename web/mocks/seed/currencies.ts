import type { FXQuote } from "@/types/paynest";

// Exact dev rates matching internal/fx/devrates.json (marked as DEMO DATA).
export const SEED_DEV_RATES: Record<string, string> = {
  "USD/EUR": "0.9215",
  "EUR/USD": "1.0852",
  "USD/GBP": "0.7893",
  "GBP/USD": "1.2669",
  "USD/JPY": "151.37",
  "JPY/USD": "0.0066063",
  "EUR/GBP": "0.8565",
  "GBP/EUR": "1.1675",
  "EUR/JPY": "164.26",
  "JPY/EUR": "0.0060879",
  "GBP/JPY": "191.78",
  "JPY/GBP": "0.0052143",
  // Demo INR reference rates (not priced in backend devrates.json yet)
  "USD/INR": "84.50",
  "INR/USD": "0.0118343",
};

export const SEED_FX_QUOTES: FXQuote[] = [
  {
    id: "0195f500-0001-7000-8000-000000000001",
    sell: { amount: 1000000, currency: "USD" },
    buy: { amount: 921500, currency: "EUR" },
    fee: { amount: 5000, currency: "USD" }, // 50 bps matching WALLET_FX_FEE_BPS
    rate: "0.9215",
    expires_at: "2026-12-27T14:21:00Z",
    transaction_id: "0195f300-0004-7000-8000-000000001091",
    source: "demo",
  },
  {
    id: "0195f500-0002-7000-8000-000000000002",
    sell: { amount: 500000, currency: "USD" },
    buy: { amount: 394650, currency: "GBP" },
    fee: { amount: 2500, currency: "USD" },
    rate: "0.7893",
    expires_at: "2026-12-25T15:00:00Z",
    transaction_id: "0195f300-0008-7000-8000-000000001088",
    source: "demo",
  },
];
