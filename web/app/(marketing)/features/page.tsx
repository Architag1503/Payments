import Link from "next/link";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { ArrowRight, CheckCircle2, Database, FileText, Globe, ShieldAlert, Wallet, Webhook } from "lucide-react";

const FEATURE_BLOCKS = [
  {
    id: "wallet",
    badge: "Backend Integrated",
    title: "Smart Wallet & Integer Double-Entry Ledger",
    icon: Wallet,
    summary: "Every balance is derived dynamically from append-only debit/credit entries enforced by DEFERRABLE Postgres triggers.",
    bullets: [
      "Integer minor units (int64) — never floating-point",
      "Sorted account row locking (FOR UPDATE) preventing deadlocks",
      "Streaming CSV statements via GET /v1/wallets/{id}/statement.csv",
      "Private payment assets via Neon Object Storage (/v1/assets)",
    ],
    href: "/wallet",
  },
  {
    id: "transfers",
    badge: "Backend Integrated",
    title: "Saga-Orchestrated Transfers & Compensation",
    icon: ArrowRight,
    summary: "Durable multi-step transfer sagas isolate hold placement, risk screening, and ledger capture with automatic release compensation.",
    bullets: [
      "Idempotency-Key deduplication with SHA-256 request fingerprinting",
      "States: pending, in_review, funds_held, completed, compensating, failed, reversed",
      "Outbox relay publishing events to NATS JetStream",
      "202 Accepted async execution with GET /v1/transfers/{id} polling",
    ],
    href: "/transfers",
  },
  {
    id: "fx",
    badge: "Backend Integrated",
    title: "Multi-Currency FX Engine",
    icon: Globe,
    summary: "Fixed-point ten-billionth exchange rates with asymmetric banker rounding and expiring quote locks.",
    bullets: [
      "Supported currencies: USD, EUR, GBP, JPY, KWD (+ INR UI demo)",
      "Configurable FX basis-point revenue fee ledger posting",
      "Single-use quote locking (POST /v1/fx/quotes -> /v1/fx/conversions)",
      "Countdown expiration visibility before execution",
    ],
    href: "/currencies",
  },
  {
    id: "risk",
    badge: "Internal Service + UI",
    title: "Fraud Screening & Velocity Limits",
    icon: ShieldAlert,
    summary: "Redis sliding-window velocity scoring and threshold-based manual review holds safeguard money movement.",
    bullets: [
      "Configurable 10m transaction velocity & 24h amount limits",
      "Manual approval/rejection over internal mTLS :9083 (reviewer role)",
      "Write-only immutable audit_log trail in PostgreSQL",
      "Automatic compensation release when a review declines",
    ],
    href: "/risk",
  },
  {
    id: "analytics",
    badge: "Backend Integrated (Webhooks)",
    title: "Signed Webhooks & Reporting",
    icon: Webhook,
    summary: "Standard Webhooks HMAC-SHA256 signatures, SSRF-safe outbound dialer, exponential retries, and manual replay.",
    bullets: [
      "Headers: Webhook-Id, Webhook-Timestamp, Webhook-Signature (v1,...)",
      "Constant-time verification with 5-minute replay tolerance",
      "Event subscriptions: transfer.completed.v1, transfer.failed.v1, transfer.review_required.v1",
      "CSV reconciliation & daily wallet balance integrity",
    ],
    href: "/webhooks",
  },
  {
    id: "links",
    badge: "Preview / Demo Module",
    title: "Payment Links, Subscriptions, Escrow & Routing UI",
    icon: FileText,
    summary: "Clean product modules prepared for upcoming Gateway extensions — transparently badged as DEMO DATA until live routes exist.",
    bullets: [
      "Shareable payment links and standalone dark hosted checkout",
      "Escrow milestone holding & marketplace split rules preview",
      "Multi-level operational approvals workspace",
      "Dispute evidence uploads wired to Neon private asset categories",
    ],
    href: "/payment-links",
  },
];

export default function FeaturesPage() {
  return (
    <div className="mx-auto max-w-7xl px-4 py-16 sm:px-6 lg:px-8">
      <div className="max-w-3xl space-y-3">
        <Badge variant="cyan">PLATFORM CAPABILITIES</Badge>
        <h1 className="text-4xl font-semibold tracking-tight text-[#F5F7FF]">
          Purpose-built financial modules backed by Go &amp; Neon.
        </h1>
        <p className="text-base text-[#9AA8C4]">
          Every module clearly distinguishes live Go Gateway endpoints from upcoming product previews.
        </p>
      </div>

      <div className="mt-12 grid gap-6 md:grid-cols-2">
        {FEATURE_BLOCKS.map((item) => (
          <Card key={item.id} id={item.id} className="scroll-mt-24">
            <CardContent className="flex h-full flex-col justify-between p-6">
              <div>
                <div className="mb-4 flex items-center justify-between gap-2">
                  <div className="flex h-10 w-10 items-center justify-center rounded-xl border border-[#4F8CFF]/25 bg-[#4F8CFF]/10 text-[#43D9F5]">
                    <item.icon className="h-5 w-5" />
                  </div>
                  <Badge variant={item.badge.includes("Preview") ? "warning" : "success"}>
                    {item.badge}
                  </Badge>
                </div>
                <h2 className="text-xl font-semibold text-[#F5F7FF]">{item.title}</h2>
                <p className="mt-2 text-sm text-[#9AA8C4]">{item.summary}</p>
                <ul className="mt-4 space-y-2">
                  {item.bullets.map((b) => (
                    <li key={b} className="flex items-start gap-2 text-xs text-[#E2E8F8]">
                      <CheckCircle2 className="mt-0.5 h-3.5 w-3.5 shrink-0 text-[#35D6A0]" />
                      <span>{b}</span>
                    </li>
                  ))}
                </ul>
              </div>
              <div className="mt-6 pt-3 border-t border-slate-400/10">
                <Button asChild size="sm" variant="secondary">
                  <Link href={item.href}>
                    Open module <ArrowRight className="h-3.5 w-3.5" />
                  </Link>
                </Button>
              </div>
            </CardContent>
          </Card>
        ))}
      </div>

      <Card className="mt-12 border-[#4F8CFF]/25 bg-[#0C1224]">
        <CardContent className="flex flex-col justify-between gap-4 p-6 sm:flex-row sm:items-center">
          <div className="flex items-start gap-3">
            <Database className="mt-1 h-5 w-5 text-[#4F8CFF]" />
            <div>
              <h3 className="text-base font-semibold text-[#F5F7FF]">Preserving Backend Truth</h3>
              <p className="text-xs text-[#9AA8C4]">
                Switch between offline demo seeds and your local Go API Gateway anytime via NEXT_PUBLIC_DATA_MODE.
              </p>
            </div>
          </div>
          <Button asChild>
            <Link href="/dashboard">Launch Console</Link>
          </Button>
        </CardContent>
      </Card>
    </div>
  );
}
