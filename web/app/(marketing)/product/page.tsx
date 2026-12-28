import Link from "next/link";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import {
  ArrowRight,
  Building2,
  CreditCard,
  FileBarChart2,
  Globe,
  RefreshCw,
  ShieldCheck,
  Wallet,
} from "lucide-react";

const PRODUCT_MODULES = [
  {
    id: "wallet-management",
    category: "Core Custody",
    title: "Wallet & Double-Entry Accounting",
    icon: Wallet,
    summary:
      "Every wallet derives its available and reserved balances dynamically from immutable debit and credit rows enforced on PostgreSQL commit.",
    visualRows: [
      { left: "Available Liquidity", right: "$184,250.00", tone: "text-[var(--pn-success)]" },
      { left: "Escrow & Risk Holds", right: "$14,500.00", tone: "text-[var(--pn-warning)]" },
      { left: "Balance Invariant", right: "SUM(debit - credit) = 0", tone: "text-[var(--pn-cyan)]" },
    ],
    href: "/dashboard/wallets",
  },
  {
    id: "payment-processing",
    category: "Money Movement",
    title: "Saga-Orchestrated Transfers",
    icon: RefreshCw,
    summary:
      "Execute idempotent transfers across wallets with durable hold placement, velocity checks, capture confirmation, and automatic release compensation.",
    visualRows: [
      { left: "Step 01 • Gateway", right: "Idempotency Verified", tone: "text-[var(--pn-text)]" },
      { left: "Step 02 • Wallet gRPC", right: "Hold Committed", tone: "text-[var(--pn-cyan)]" },
      { left: "Step 03 • Capture", right: "Settled / Compensated", tone: "text-[var(--pn-success)]" },
    ],
    href: "/dashboard/transfers",
  },
  {
    id: "payment-links",
    category: "Billing & Collection",
    title: "Payment Links & Hosted Checkout",
    icon: CreditCard,
    summary:
      "Generate shareable checkout links with configurable expiration windows and isolated checkout surfaces designed for zero distraction.",
    visualRows: [
      { left: "Link Status", right: "Active Preview Flow", tone: "text-[var(--pn-cyan)]" },
      { left: "Checkout Isolation", right: "Standalone Layout Shell", tone: "text-[var(--pn-text)]" },
      { left: "External Card Rail", right: "Demo / Integration Ready", tone: "text-[var(--pn-warning)]" },
    ],
    href: "/dashboard/payment-links",
  },
  {
    id: "subscriptions-fx",
    category: "Treasury & Billing",
    title: "Subscriptions & Multi-Currency FX",
    icon: Globe,
    summary:
      "Price cross-currency conversions with fixed ten-billionth decimal precision (`USD`, `EUR`, `GBP`, `JPY`, `KWD`) and recurring plan schedules.",
    visualRows: [
      { left: "Quote Lock Window", right: "30s Atomic Expiration", tone: "text-[var(--pn-warning)]" },
      { left: "Fee Accounting", right: "Configurable bps Spread", tone: "text-[var(--pn-text)]" },
      { left: "Billing Cadence", right: "Monthly / Annual Preview", tone: "text-[var(--pn-text-secondary)]" },
    ],
    href: "/currencies",
  },
  {
    id: "merchant-ops",
    category: "Compliance & KYB",
    title: "Merchant Governance & Private Assets",
    icon: Building2,
    summary:
      "Manage merchant KYB records alongside private Neon Object Storage document uploads (`merchant-documents/{id}/`, `disputes/{id}/`, `receipts/{id}/`).",
    visualRows: [
      { left: "Storage Access", right: "Private Signed Backend", tone: "text-[var(--pn-success)]" },
      { left: "Max Asset Size", right: "<= 5 MiB Validated", tone: "text-[var(--pn-text)]" },
      { left: "Audit Trail", right: "PostgreSQL Asset Rows", tone: "text-[var(--pn-cyan)]" },
    ],
    href: "/dashboard/merchants",
  },
  {
    id: "financial-reporting",
    category: "Analytics & Finance",
    title: "Financial Reporting & Reconciliation",
    icon: FileBarChart2,
    summary:
      "Stream formula-safe CSV ledger statements directly from PostgreSQL and inspect leader-elected daily reconciliation checks.",
    visualRows: [
      { left: "CSV Streaming", right: "GET /v1/wallets/{id}/statement.csv", tone: "text-[var(--pn-cyan)]" },
      { left: "Reconcile Schedule", right: "Leader-Elected Worker", tone: "text-[var(--pn-text)]" },
      { left: "Risk Audit", right: "Append-Only Trail", tone: "text-[var(--pn-success)]" },
    ],
    href: "/reports",
  },
];

export default function ProductPage() {
  return (
    <div className="mx-auto max-w-7xl px-4 py-16 sm:px-6 lg:px-8 lg:py-20">
      <div className="max-w-3xl space-y-3">
        <p className="font-mono text-[11px] uppercase tracking-[0.14em] text-[var(--pn-cyan)]">
          PAYNEST PRODUCT SUITE
        </p>
        <h1 className="text-4xl font-semibold tracking-[-0.03em] text-[var(--pn-text)] sm:text-5xl">
          Every financial workflow connected under one architecture.
        </h1>
        <p className="text-sm leading-relaxed text-[var(--pn-text-secondary)] sm:text-base">
          Inspect how custody wallets, transfer sagas, multi-currency FX quotes, compliance evidence,
          and reporting fit together—paired cleanly with real Go backend boundaries.
        </p>
        <div className="flex flex-wrap gap-3 pt-2">
          <Button asChild variant="white">
            <Link href="/dashboard">
              Launch Command Center <ArrowRight className="h-4 w-4" />
            </Link>
          </Button>
          <Button asChild variant="secondary">
            <Link href="/developers">Developer Platform</Link>
          </Button>
        </div>
      </div>

      <div className="mt-14 grid gap-6 md:grid-cols-2">
        {PRODUCT_MODULES.map((mod) => (
          <Card key={mod.id} id={mod.id} className="flex flex-col justify-between overflow-hidden scroll-mt-24">
            <CardContent className="p-6 space-y-5">
              <div className="flex items-start justify-between gap-3">
                <div className="flex items-center gap-3">
                  <div className="flex h-10 w-10 items-center justify-center rounded-lg border border-[var(--pn-border-strong)] bg-[var(--pn-bg-secondary)] text-[var(--pn-primary)]">
                    <mod.icon className="h-5 w-5" />
                  </div>
                  <div>
                    <p className="font-mono text-[10px] uppercase tracking-wider text-[var(--pn-text-muted)]">
                      {mod.category}
                    </p>
                    <h2 className="text-base font-semibold text-[var(--pn-text)]">{mod.title}</h2>
                  </div>
                </div>
                <Badge variant="outline" className="text-[10px]">Verified Module</Badge>
              </div>

              <p className="text-xs leading-relaxed text-[var(--pn-text-secondary)]">{mod.summary}</p>

              <div className="divide-y divide-[var(--pn-border-subtle)] rounded-xl border border-[var(--pn-border)] bg-[var(--pn-bg-secondary)]">
                {mod.visualRows.map((row) => (
                  <div key={row.left} className="flex items-center justify-between gap-2 px-3.5 py-2.5 text-xs">
                    <span className="text-[var(--pn-text-secondary)]">{row.left}</span>
                    <span className={`font-mono font-medium ${row.tone}`}>{row.right}</span>
                  </div>
                ))}
              </div>

              <div className="flex items-center justify-between pt-1">
                <Link href={mod.href} className="inline-flex items-center gap-1.5 text-xs font-medium text-[var(--pn-cyan)] hover:text-[var(--pn-text)]">
                  Open in Console <ArrowRight className="h-3.5 w-3.5" />
                </Link>
                <span className="inline-flex items-center gap-1 font-mono text-[10px] text-[var(--pn-text-muted)]">
                  <ShieldCheck className="h-3.5 w-3.5 text-[var(--pn-success)]" /> Zero-float safe
                </span>
              </div>
            </CardContent>
          </Card>
        ))}
      </div>
    </div>
  );
}
