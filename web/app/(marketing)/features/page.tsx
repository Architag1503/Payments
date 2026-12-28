"use client";

import Link from "next/link";
import { useState } from "react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { ArrowRight, CheckCircle2, Code2, Cpu, Database, Globe, ShieldAlert, Wallet, Webhook } from "lucide-react";

const CATEGORIES = ["All", "Payments", "Money Movement", "Financial Operations", "Security", "Automation", "Developer Infrastructure"] as const;

const FEATURES = [
  {
    id: "wallet",
    category: "Money Movement",
    badge: "Backend Active",
    title: "Wallets & Integer Double-Entry Ledger",
    icon: Wallet,
    summary: "Balances compute dynamically from immutable debit/credit postings enforced by DEFERRABLE Postgres triggers.",
    bullets: [
      "Strict int64 integer minor units (never floating-point math)",
      "Sorted FOR UPDATE account row locks eliminating deadlocks",
      "Streaming CSV ledger statements (GET /v1/wallets/{id}/statement.csv)",
      "Private Neon Object Storage assets (/v1/assets)",
    ],
    href: "/dashboard/wallets",
  },
  {
    id: "transfers",
    category: "Money Movement",
    badge: "Backend Active",
    title: "Saga-Orchestrated Transfers & Compensation",
    icon: ArrowRight,
    summary: "Asynchronous sagas isolate wallet holds, evaluate velocity limits, and guarantee safe release compensation on rejection.",
    bullets: [
      "UUID Idempotency-Key deduplication with SHA-256 request verification",
      "Full state visibility: pending, in_review, funds_held, completed, compensating, failed, reversed",
      "Transactional outbox relay publishing events cleanly to NATS JetStream",
      "Non-blocking 202 Accepted orchestration with status polling",
    ],
    href: "/dashboard/transfers",
  },
  {
    id: "fx",
    category: "Financial Operations",
    badge: "Backend Active",
    title: "Multi-Currency FX Engine",
    icon: Globe,
    summary: "Fixed-point exchange quotes supporting zero, two, and three decimal currencies with deterministic expiry windows.",
    bullets: [
      "USD, EUR, GBP, JPY, KWD backend support (+ INR demo showcase)",
      "Configurable FX basis-point spread fee accounting",
      "Single-use expiring quote locking before execution",
      "Deterministic mock conversion fallback in demo workspaces",
    ],
    href: "/currencies",
  },
  {
    id: "risk",
    category: "Security",
    badge: "Internal mTLS + UI",
    title: "Velocity Fraud Screening & Manual Review",
    icon: ShieldAlert,
    summary: "Sliding-window Redis velocity thresholds pause elevated transfers into in_review holds pending human verification.",
    bullets: [
      "Configurable 10m transaction count & 24h cumulative caps",
      "Reviewer approval/rejection guarded over internal mTLS :9083",
      "Append-only PostgreSQL audit_log rows",
      "Automatic fund release when a held saga is declined",
    ],
    href: "/dashboard/risk",
  },
  {
    id: "webhooks",
    category: "Developer Infrastructure",
    badge: "Backend Active",
    title: "Signed Outbound Webhooks & Events",
    icon: Webhook,
    summary: "Standard Webhooks HMAC-SHA256 signatures, SSRF dialer validation, exponential retry scheduling, and replay controls.",
    bullets: [
      "Headers: Webhook-Id, Webhook-Timestamp, Webhook-Signature",
      "Constant-time validation & 5-minute replay tolerance",
      "Subscriptions: transfer.completed.v1, transfer.failed.v1, transfer.review_required.v1",
      "One-time whsec_ signing key revelation at endpoint creation",
    ],
    href: "/dashboard/developers/webhooks",
  },
  {
    id: "automation",
    category: "Automation",
    badge: "Internal Cron Worker",
    title: "Automated Ledger Reconciliation & Notifications",
    icon: Cpu,
    summary: "Leader-elected reconciliation verifies ledger balance invariants across accounts while NATS workers dispatch SMTP notifications.",
    bullets: [
      "Scheduled reconciliation job summaries persisted cleanly in Postgres",
      "Dedicated exception tracking & CSV run export",
      "Transactional outbox guarantees at-least-once event propagation",
      "Operator notification center inbox",
    ],
    href: "/dashboard/reconciliation",
  },
  {
    id: "links",
    category: "Payments",
    badge: "Preview + Assets Live",
    title: "Payment Links, Invoices, Subscriptions & Disputes",
    icon: Code2,
    summary: "Complete operational UI for collection workflows, recurring billing, escrow splits, and private dispute document storage.",
    bullets: [
      "Standalone dark hosted checkout workspace (/checkout/[id])",
      "Dispute evidence uploads straight to Neon S3 (disputes/{id}/)",
      "Customer directory & itemized invoice previews",
      "Explicitly badged demo workflows until external processor APIs connect",
    ],
    href: "/dashboard/payment-links",
  },
  {
    id: "isolation",
    category: "Financial Operations",
    badge: "Architecture Core",
    title: "Database-Per-Service Neon & Postgres Isolation",
    icon: Database,
    summary: "Auth, Wallet, Transfer, Notification, and Webhook services own isolated PostgreSQL databases with least-privilege runtime roles.",
    bullets: [
      "Pooled Neon connections for runtime scalability",
      "Direct Neon endpoints for golang-migrate advisory locks",
      "No shared mutable cross-service table writes",
      "Full Docker Compose & Kubernetes Helm readiness",
    ],
    href: "/dashboard/reconciliation",
  },
];

export default function FeaturesPage() {
  const [cat, setCat] = useState<(typeof CATEGORIES)[number]>("All");
  const visible = cat === "All" ? FEATURES : FEATURES.filter((f) => f.category === cat);

  return (
    <div className="mx-auto max-w-7xl px-4 py-16 sm:px-6 lg:px-8 lg:py-20">
      <div className="max-w-3xl space-y-3">
        <p className="font-mono text-[11px] uppercase tracking-[0.14em] text-[var(--pn-cyan)]">
          PLATFORM CAPABILITIES
        </p>
        <h1 className="text-4xl font-semibold tracking-[-0.03em] text-[var(--pn-text)] sm:text-5xl">
          Purpose-built financial modules backed by Go &amp; Neon.
        </h1>
        <p className="text-sm leading-relaxed text-[var(--pn-text-secondary)] sm:text-base">
          Explore every capability across payments, money movement, security, automation, and
          developer infrastructure—with honest markers showing live endpoints versus demo previews.
        </p>
      </div>

      {/* Interactive Category Filter */}
      <div className="mt-8 flex flex-wrap gap-2">
        {CATEGORIES.map((c) => (
          <Button
            key={c}
            type="button"
            size="sm"
            variant={cat === c ? "white" : "secondary"}
            onClick={() => setCat(c)}
            className="rounded-full"
          >
            {c}
          </Button>
        ))}
      </div>

      <div className="mt-10 grid gap-6 md:grid-cols-2">
        {visible.map((feat) => (
          <Card key={feat.id} id={feat.id} className="scroll-mt-24">
            <CardContent className="p-6 space-y-4">
              <div className="flex items-start justify-between gap-3">
                <div className="flex items-center gap-3">
                  <div className="flex h-10 w-10 items-center justify-center rounded-lg border border-[var(--pn-border-strong)] bg-[var(--pn-bg-secondary)] text-[var(--pn-primary)]">
                    <feat.icon className="h-4.5 w-4.5" />
                  </div>
                  <div>
                    <p className="font-mono text-[10px] uppercase tracking-wider text-[var(--pn-text-muted)]">
                      {feat.category}
                    </p>
                    <h2 className="text-base font-semibold text-[var(--pn-text)]">{feat.title}</h2>
                  </div>
                </div>
                <Badge variant={feat.badge.includes("Active") ? "success" : "outline"} className="text-[10px]">
                  {feat.badge}
                </Badge>
              </div>
              <p className="text-xs leading-relaxed text-[var(--pn-text-secondary)]">{feat.summary}</p>
              <ul className="space-y-2 border-t border-[var(--pn-border)] pt-3.5 text-xs text-[var(--pn-text)]">
                {feat.bullets.map((b) => (
                  <li key={b} className="flex items-start gap-2">
                    <CheckCircle2 className="mt-0.5 h-3.5 w-3.5 shrink-0 text-[var(--pn-success)]" />
                    <span>{b}</span>
                  </li>
                ))}
              </ul>
              <div className="pt-1">
                <Link href={feat.href} className="inline-flex items-center gap-1 text-xs font-medium text-[var(--pn-cyan)] hover:text-[var(--pn-text)]">
                  Inspect module <ArrowRight className="h-3.5 w-3.5" />
                </Link>
              </div>
            </CardContent>
          </Card>
        ))}
      </div>
    </div>
  );
}
