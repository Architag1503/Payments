import type { Wallet } from "@/types/paynest";

export const SEED_WALLETS: Wallet[] = [
  {
    id: "0195f200-1000-7000-8000-000000000001",
    owner_id: "0195f100-0001-7000-8000-000000000001",
    currency: "USD",
    label: "Primary USD Treasury",
    availableMinor: 18425000, // $184,250.00
    heldMinor: 1450000,       // $14,500.00
    frozen: false,
    created_at: "2026-10-02T08:00:00Z",
    source: "demo",
  },
  {
    id: "0195f200-2000-7000-8000-000000000002",
    owner_id: "0195f100-0001-7000-8000-000000000001",
    currency: "INR",
    label: "India Operating INR (UI Demo)",
    availableMinor: 42650000, // ₹426,500.00
    heldMinor: 2500000,       // ₹25,000.00
    frozen: false,
    created_at: "2026-10-05T10:20:00Z",
    source: "demo",
  },
  {
    id: "0195f200-3000-7000-8000-000000000003",
    owner_id: "0195f100-0001-7000-8000-000000000001",
    currency: "EUR",
    label: "EU Settlement EUR",
    availableMinor: 6420800,  // €64,208.00
    heldMinor: 310000,        // €3,100.00
    frozen: false,
    created_at: "2026-10-09T11:45:00Z",
    source: "demo",
  },
  {
    id: "0195f200-4000-7000-8000-000000000004",
    owner_id: "0195f100-0001-7000-8000-000000000001",
    currency: "GBP",
    label: "UK Liquidity GBP",
    availableMinor: 3190000,  // £31,900.00
    heldMinor: 0,
    frozen: false,
    created_at: "2026-10-14T16:10:00Z",
    source: "demo",
  },
  {
    id: "0195f200-5000-7000-8000-000000000005",
    owner_id: "0195f100-0002-7000-8000-000000000002",
    currency: "USD",
    label: "Bob Okafor — Supplier USD",
    availableMinor: 2940000,
    heldMinor: 0,
    frozen: false,
    created_at: "2026-10-15T12:00:00Z",
    source: "demo",
  },
];
