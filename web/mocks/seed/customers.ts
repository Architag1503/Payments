export interface SeedCustomer {
  id: string;
  name: string;
  email: string;
  company: string;
  country: string;
  currency: string;
  lifetimeVolumeMinor: number;
  status: "active" | "verified" | "pending";
  lastPaymentAt: string;
  walletId: string;
}

export const SEED_CUSTOMERS: SeedCustomer[] = [
  {
    id: "cus-901",
    name: "Bob Okafor",
    email: "treasury@okafor-logistics.example",
    company: "Okafor Global Logistics Ltd",
    country: "US",
    currency: "USD",
    lifetimeVolumeMinor: 12_450_000,
    status: "verified",
    lastPaymentAt: "2026-12-28T08:15:00Z",
    walletId: "0195f200-5000-7000-8000-000000000005",
  },
  {
    id: "cus-902",
    name: "Ananya Krishnan",
    email: "finance@nordicfreight.example",
    company: "Nordic Freight Clearing AB",
    country: "DE",
    currency: "EUR",
    lifetimeVolumeMinor: 6_840_500,
    status: "active",
    lastPaymentAt: "2026-12-27T14:20:00Z",
    walletId: "0195f200-3000-7000-8000-000000000003",
  },
  {
    id: "cus-903",
    name: "Vikram Deshmukh",
    email: "ap@arohacommerce.example",
    company: "Aroha Commerce Pvt Ltd",
    country: "IN",
    currency: "INR",
    lifetimeVolumeMinor: 42_500_000,
    status: "verified",
    lastPaymentAt: "2026-12-27T17:30:00Z",
    walletId: "0195f200-2000-7000-8000-000000000002",
  },
  {
    id: "cus-904",
    name: "Clara Hughes",
    email: "billing@thamescloud.example",
    company: "Thames Cloud Computing UK",
    country: "GB",
    currency: "GBP",
    lifetimeVolumeMinor: 3_190_000,
    status: "pending",
    lastPaymentAt: "2026-12-25T11:04:00Z",
    walletId: "0195f200-4000-7000-8000-000000000004",
  },
];
