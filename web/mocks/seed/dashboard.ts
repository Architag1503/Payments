import type { DashboardMetrics } from "@/types/paynest";

export const SEED_DASHBOARD: DashboardMetrics = {
  // Normalized USD equivalent display figures for multi-currency overview (minor units / cents)
  totalBalanceMinor: 28035800,
  availableBalanceMinor: 26275800,
  heldBalanceMinor: 1760000,
  incomingMinor: 14820000,
  outgoingMinor: 7940000,
  successfulCount: 142,
  failedCount: 4,
  pendingCount: 7,
  volumeSeries: [
    { date: "Dec 22", volume: 18400, incoming: 12900, outgoing: 5500, successRate: 97.2 },
    { date: "Dec 23", volume: 22100, incoming: 14200, outgoing: 7900, successRate: 98.1 },
    { date: "Dec 24", volume: 19800, incoming: 11400, outgoing: 8400, successRate: 96.8 },
    { date: "Dec 25", volume: 26400, incoming: 17900, outgoing: 8500, successRate: 99.0 },
    { date: "Dec 26", volume: 31200, incoming: 20100, outgoing: 11100, successRate: 95.4 },
    { date: "Dec 27", volume: 34900, incoming: 24300, outgoing: 10600, successRate: 98.6 },
    { date: "Dec 28", volume: 38600, incoming: 27400, outgoing: 11200, successRate: 99.1 },
  ],
  statusDistribution: [
    { name: "Completed", value: 142, color: "#35d6a0" },
    { name: "Pending / Held", value: 7, color: "#f5b95b" },
    { name: "Failed / Reversed", value: 4, color: "#f16d83" },
  ],
  currencyDistribution: [
    { currency: "USD", share: 62, minor: 19875000, color: "#4f8cff" },
    { currency: "EUR", share: 21, minor: 6730800, color: "#815bff" },
    { currency: "INR", share: 11, minor: 45150000, color: "#43d9f5" },
    { currency: "GBP", share: 6, minor: 3190000, color: "#35d6a0" },
  ],
};
