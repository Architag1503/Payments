"use client";

import dynamic from "next/dynamic";
import Link from "next/link";
import { useEffect, useRef, useState } from "react";
import gsap from "gsap";
import { ScrollTrigger } from "gsap/ScrollTrigger";
import { Button } from "@/components/ui/button";
import { Badge } from "@/components/ui/badge";
import { CopyButton } from "@/components/dashboard/ActionButtons";
import { StatusBadge } from "@/components/dashboard/StatusBadge";
import { PaynestHeroFallback } from "@/components/three/PaynestHeroScene";
import {
  Activity,
  ArrowRight,
  Building2,
  CheckCircle2,
  Code2,
  CreditCard,
  Database,
  Globe,
  KeyRound,
  Layers,
  Lock,
  RefreshCw,
  Shield,
  ShieldCheck,
  Terminal,
  Wallet,
  Webhook,
} from "lucide-react";

const LazyHeroCanvas = dynamic(
  () => import("@/components/three/PaynestHeroScene").then((m) => m.PaynestHeroCanvas),
  { ssr: false, loading: () => <PaynestHeroFallback /> },
);

const TRUST_SIGNALS = [
  {
    label: "Double-Entry Invariant",
    detail: "Constraint triggers validate sum(debit - credit) = 0 on every commit",
    icon: Database,
  },
  {
    label: "Zero Floating-Point Money",
    detail: "Strict int64 integer minor units across wallets, transfers & FX quotes",
    icon: Activity,
  },
  {
    label: "Edge Cryptographic Auth",
    detail: "Ed25519 15-minute access JWTs + rotating Argon2id sessions",
    icon: KeyRound,
  },
  {
    label: "Isolated Go Microservices",
    detail: "Dedicated Postgres databases, mTLS gRPC & transactional outbox",
    icon: ShieldCheck,
  },
];

const CORE_CAPABILITIES = [
  {
    id: "wallet",
    tag: "LEDGER CORE",
    title: "Wallets & Double-Entry Accounting",
    summary:
      "Multi-currency custody accounts computing live available and held balances directly from append-only ledger rows.",
    status: "Backend Active",
    icon: Wallet,
  },
  {
    id: "transfers",
    tag: "SAGA ENGINE",
    title: "Idempotent Money Movement",
    summary:
      "Durable transfer sagas place funds on hold, execute risk checks, and capture or compensate reliably under retries.",
    status: "Backend Active",
    icon: RefreshCw,
  },
  {
    id: "fx",
    tag: "TREASURY FX",
    title: "Fixed-Point Currency Conversion",
    summary:
      "Lock expiring cross-currency quotes (`USD`, `EUR`, `GBP`, `JPY`, `KWD`) with exact decimal rates and spread accounting.",
    status: "Backend Active",
    icon: Globe,
  },
  {
    id: "risk",
    tag: "RISK & VELOCITY",
    title: "Automated & Manual Review Controls",
    summary:
      "Sliding-window velocity rules pause suspicious transfers inside `in_review` holds until reviewer clearance.",
    status: "mTLS Ops + UI",
    icon: Shield,
  },
  {
    id: "webhooks",
    tag: "EVENT RELAY",
    title: "Signed Outbound Webhooks",
    summary:
      "Standard Webhooks HMAC-SHA256 delivery signatures (`Webhook-Signature`) with exponential backoff and dead-letter replay.",
    status: "Backend Active",
    icon: Webhook,
  },
  {
    id: "links",
    tag: "CHECKOUT STUDIO",
    title: "Payment Links, Invoices & Escrows",
    summary:
      "Clean operational interfaces for payment links, hosted checkout, recurring billing, and dispute evidence storage.",
    status: "Preview + Assets Live",
    icon: CreditCard,
  },
];

const SHOWCASE_TABS = [
  {
    key: "measure",
    title: "1. Vault & Hold Placement",
    subtitle: "Inspect live available vs. held treasury balances",
    endpoint: "POST /v1/wallets/{id}/deposits",
    heading: "Treasury Balances Synchronized at Commit",
    description:
      "Every deposit and transfer lock updates double-entry rows under sorted row-level locking, preventing race conditions and negative balances.",
    sampleRows: [
      { ref: "WAL-USD-PRIMARY", detail: "Operating Treasury (USD)", value: "$184,250.00", state: "verified" },
      { ref: "WAL-EUR-SETTLE", detail: "EU Settlement Pool (EUR)", value: "€64,208.00", state: "active" },
      { ref: "HOLD-TRF-4412", detail: "Reserved Escrow Hold", value: "$14,500.00", state: "funds_held" },
    ],
  },
  {
    key: "screen",
    title: "2. Transfer Saga & Risk Screening",
    subtitle: "Trace every hold, screening score, and review hold",
    endpoint: "POST /v1/transfers",
    heading: "Resilient Multi-Step Orchestration",
    description:
      "When a request arrives with an Idempotency-Key, Gateway deduplicates retries, Transfer orchestrates gRPC holds, and high-value requests pause safely for inspection.",
    sampleRows: [
      { ref: "TRF-9081", detail: "Bob Okafor Logistics (USD)", value: "$1,500.00", state: "in_review" },
      { ref: "TRF-9080", detail: "Nordic Freight Settlement", value: "$750.00", state: "completed" },
      { ref: "TRF-9078", detail: "Vendor Reversal Compensation", value: "$420.00", state: "reversed" },
    ],
  },
  {
    key: "convert",
    title: "3. Multi-Currency Quotes & Capture",
    subtitle: "Lock deterministic rates before conversion",
    endpoint: "POST /v1/fx/quotes",
    heading: "Ten-Billionth Fixed-Point Exchange Accuracy",
    description:
      "Quote locks expire deterministically (`30s`), compute integer minor-unit conversions without floating point rounding drift, and book basis-point fees cleanly.",
    sampleRows: [
      { ref: "FX-USD-EUR", detail: "Rate 0.9215 • 50 bps fee", value: "€9,215.00", state: "completed" },
      { ref: "FX-USD-JPY", detail: "Rate 152.4000 • Zero decimal", value: "¥152,400", state: "completed" },
      { ref: "FX-USD-KWD", detail: "Rate 0.3075 • 3 decimal places", value: "KWD 307.500", state: "active" },
    ],
  },
  {
    key: "notify",
    title: "4. Events, Webhooks & Audit",
    subtitle: "Verified delivery retries & evidence storage",
    endpoint: "POST /v1/webhooks/endpoints",
    heading: "Cryptographically Signed Delivery Telemetry",
    description:
      "Outbox triggers publish events to NATS JetStream, dispatches verify SSRF rules, sign payloads with HMAC-SHA256, and capture audit records cleanly.",
    sampleRows: [
      { ref: "DLV-7021", detail: "transfer.completed.v1 -> 200 OK (84ms)", value: "Attempt 1", state: "completed" },
      { ref: "DLV-7019", detail: "transfer.review_required.v1 -> Retry", value: "Attempt 2", state: "pending" },
      { ref: "AST-9841", detail: "payment-assets/receipts/STL-9841.pdf", value: "Private S3", state: "ready" },
    ],
  },
] as const;

const DEVELOPER_SNIPPETS = {
  transfer: {
    label: "POST /v1/transfers",
    description: "Submit an idempotent saga transfer through Gateway",
    code: `curl -X POST http://localhost:8080/v1/transfers \\
  -H "Authorization: Bearer <ACCESS_TOKEN>" \\
  -H "Idempotency-Key: 0195f400-8d3a-7b12-9e1a-22c4a9d81001" \\
  -H "Content-Type: application/json" \\
  -d '{
    "from": "0195f200-1000-7000-8000-000000000001",
    "to":   "0195f200-5000-7000-8000-000000000005",
    "amount": 1500,
    "currency": "USD"
  }'`,
  },
  fx: {
    label: "POST /v1/fx/quotes",
    description: "Lock a single-use currency quote across supported corridors",
    code: `curl -X POST http://localhost:8080/v1/fx/quotes \\
  -H "Authorization: Bearer <ACCESS_TOKEN>" \\
  -H "Content-Type: application/json" \\
  -d '{
    "from": "USD",
    "to": "EUR",
    "sell_amount": 10000
  }'`,
  },
  webhook: {
    label: "Verify Webhook HMAC",
    description: "Validate Standard Webhooks HMAC-SHA256 signatures in Node.js",
    code: `// Headers: Webhook-Id, Webhook-Timestamp, Webhook-Signature
const payload = \`\${id}.\${timestamp}.\${rawBody}\`;
const expected = "v1," + crypto
  .createHmac("sha256", Buffer.from(secret.replace("whsec_", ""), "base64"))
  .update(payload)
  .digest("base64");`,
  },
  assets: {
    label: "POST /v1/assets",
    description: "Attach private receipt or dispute documents into Neon Object Storage",
    code: `curl -X POST http://localhost:8080/v1/assets \\
  -H "Authorization: Bearer <ACCESS_TOKEN>" \\
  -F "category=receipts" \\
  -F "resource_id=STL-2026-9841" \\
  -F "file=@./receipt.pdf"`,
  },
} as const;

const INFRA_FLOW = [
  { step: "01", title: "Initiate", desc: "Bearer JWT + Idempotency-Key validated at Gateway edge" },
  { step: "02", title: "Hold", desc: "Double-entry funds locked cleanly inside Wallet service" },
  { step: "03", title: "Screen", desc: "Velocity checks & review rules inspect risk signals" },
  { step: "04", title: "Settle", desc: "Atomic capture or safe compensating release on decline" },
  { step: "05", title: "Notify", desc: "Outbox publishes NATS events & signed HMAC webhooks" },
];

export function LandingSections() {
  const scopeRef = useRef<HTMLDivElement>(null);
  const [activeTab, setActiveTab] = useState<(typeof SHOWCASE_TABS)[number]["key"]>("measure");
  const [activeSnippet, setActiveSnippet] = useState<keyof typeof DEVELOPER_SNIPPETS>("transfer");

  useEffect(() => {
    const reduced = window.matchMedia("(prefers-reduced-motion: reduce)").matches;
    if (reduced || !scopeRef.current) return;

    gsap.registerPlugin(ScrollTrigger);
    const ctx = gsap.context(() => {
      gsap.fromTo(
        ".pn-hero-reveal",
        { y: 12 },
        { y: 0, duration: 0.35, stagger: 0.05, ease: "power2.out", clearProps: "transform" },
      );

      gsap.from(".pn-grid-item", {
        scrollTrigger: { trigger: ".pn-arch-cards", start: "top 82%", once: true },
        y: 16,
        opacity: 0,
        duration: 0.4,
        stagger: 0.06,
        ease: "power2.out",
      });
    }, scopeRef);

    return () => ctx.revert();
  }, []);

  const currentTab = SHOWCASE_TABS.find((t) => t.key === activeTab) ?? SHOWCASE_TABS[0];
  const currentSnippet = DEVELOPER_SNIPPETS[activeSnippet];

  return (
    <div ref={scopeRef} className="overflow-hidden">
      {/* 1. HERO SECTION */}
      <section className="relative paynest-arch-grid border-b border-[var(--pn-border)] py-16 sm:py-22 lg:py-26">
        <div className="mx-auto grid max-w-7xl items-center gap-12 px-4 sm:px-6 lg:grid-cols-12 lg:px-8">
          <div className="space-y-6 lg:col-span-6">
            <div className="pn-hero-reveal inline-flex items-center gap-2 rounded-full border border-[var(--pn-border-strong)] bg-[var(--pn-glass)] px-3 py-1 backdrop-blur-md">
              <span className="h-1.5 w-1.5 rounded-full bg-[var(--pn-cyan)]" />
              <span className="font-mono text-[11px] uppercase tracking-[0.12em] text-[var(--pn-text-secondary)]">
                Built for businesses that move at the speed of ideas
              </span>
            </div>

            <h1 className="pn-hero-reveal text-4xl font-semibold tracking-[-0.03em] text-[var(--pn-text)] sm:text-5xl lg:text-[3.65rem] lg:leading-[1.04]">
              Move money with clarity.
              <span className="mt-1 block text-[var(--pn-text-secondary)]">
                Build with confidence.
              </span>
            </h1>

            <p className="pn-hero-reveal max-w-xl text-base leading-relaxed text-[var(--pn-text-secondary)]">
              One intelligent financial platform to manage payments, move money, understand
              transactions, and build better financial experiences.
            </p>

            <div className="pn-hero-reveal flex flex-wrap items-center gap-3 pt-1">
              <Button asChild variant="white" size="lg" className="rounded-full px-6">
                <Link href="/register">
                  Get started <ArrowRight className="h-4 w-4" />
                </Link>
              </Button>
              <Button asChild variant="secondary" size="lg" className="rounded-full px-6">
                <Link href="/dashboard">Explore the platform</Link>
              </Button>
            </div>

            <div className="pn-hero-reveal flex flex-wrap items-center gap-x-6 gap-y-2 pt-3 text-xs text-[var(--pn-text-muted)]">
              <span className="inline-flex items-center gap-1.5">
                <CheckCircle2 className="h-3.5 w-3.5 text-[var(--pn-success)]" /> Double-entry Go ledgers
              </span>
              <span className="inline-flex items-center gap-1.5">
                <CheckCircle2 className="h-3.5 w-3.5 text-[var(--pn-cyan)]" /> Neon Postgres + Private S3
              </span>
              <span className="inline-flex items-center gap-1.5">
                <CheckCircle2 className="h-3.5 w-3.5 text-[var(--pn-primary)]" /> Full Demo + Live API modes
              </span>
            </div>
          </div>

          <div className="lg:col-span-6">
            <LazyHeroCanvas />
          </div>
        </div>
      </section>

      {/* 2. TRUST & ARCHITECTURE STRIP */}
      <section className="border-b border-[var(--pn-border)] bg-[var(--pn-bg-secondary)]/65">
        <div className="mx-auto grid max-w-7xl grid-cols-1 divide-y divide-[var(--pn-border)] sm:grid-cols-2 sm:divide-y-0 sm:divide-x lg:grid-cols-4">
          {TRUST_SIGNALS.map((item) => (
            <div key={item.label} className="flex items-start gap-3.5 px-6 py-7">
              <div className="flex h-9 w-9 shrink-0 items-center justify-center rounded-lg border border-[var(--pn-border-strong)] bg-[var(--pn-surface)] text-[var(--pn-cyan)]">
                <item.icon className="h-4 w-4" />
              </div>
              <div>
                <p className="text-xs font-semibold tracking-tight text-[var(--pn-text)]">{item.label}</p>
                <p className="mt-1 text-xs leading-relaxed text-[var(--pn-text-secondary)]">{item.detail}</p>
              </div>
            </div>
          ))}
        </div>
      </section>

      {/* 3. CORE PRODUCT CAPABILITIES — ARCHITECTURAL GRID */}
      <section className="border-b border-[var(--pn-border)] py-20 lg:py-24">
        <div className="mx-auto max-w-7xl px-4 sm:px-6 lg:px-8">
          <div className="mb-12 max-w-2xl space-y-3">
            <p className="font-mono text-[11px] uppercase tracking-[0.14em] text-[var(--pn-cyan)]">
              CORE CAPABILITIES
            </p>
            <h2 className="text-3xl font-semibold tracking-[-0.025em] text-[var(--pn-text)] sm:text-4xl">
              One platform.{" "}
              <span className="text-[var(--pn-text-secondary)]">Better financial control.</span>
            </h2>
            <p className="text-sm leading-relaxed text-[var(--pn-text-secondary)]">
              Bring payment operations, transaction visibility, and financial workflows into one
              connected experience—backed directly by verified Go microservices.
            </p>
          </div>

          <div className="pn-arch-cards grid grid-cols-1 border border-[var(--pn-border)] bg-[var(--pn-border)] gap-px md:grid-cols-2 lg:grid-cols-3">
            {CORE_CAPABILITIES.map((cap) => (
              <div
                key={cap.id}
                className="pn-grid-item group relative flex flex-col justify-between bg-[var(--pn-bg)] p-7 transition-colors duration-150 hover:bg-[var(--pn-bg-secondary)]"
              >
                {/* Payload-style subtle intersection crosshairs */}
                <span className="pointer-events-none absolute right-2 top-2 font-mono text-[10px] text-[var(--pn-text-muted)]/40" aria-hidden="true">
                  +
                </span>
                <div>
                  <div className="flex items-center justify-between gap-2">
                    <span className="font-mono text-[10px] tracking-[0.12em] text-[var(--pn-text-muted)]">
                      {cap.tag}
                    </span>
                    <Badge variant={cap.status.includes("Active") ? "success" : "outline"} className="text-[10px]">
                      {cap.status}
                    </Badge>
                  </div>
                  <div className="mt-5 flex h-10 w-10 items-center justify-center rounded-lg border border-[var(--pn-border-strong)] bg-[var(--pn-surface)] text-[var(--pn-primary)] transition-colors group-hover:border-[var(--pn-primary)]/50">
                    <cap.icon className="h-4 w-4" />
                  </div>
                  <h3 className="mt-4 text-base font-semibold tracking-tight text-[var(--pn-text)]">
                    {cap.title}
                  </h3>
                  <p className="mt-2 text-xs leading-relaxed text-[var(--pn-text-secondary)]">
                    {cap.summary}
                  </p>
                </div>
                <Link
                  href={`/features#${cap.id}`}
                  className="mt-6 inline-flex items-center gap-1.5 text-xs font-medium text-[var(--pn-cyan)] transition-colors hover:text-[var(--pn-text)]"
                >
                  Inspect capability <ArrowRight className="h-3.5 w-3.5" />
                </Link>
              </div>
            ))}
          </div>
        </div>
      </section>

      {/* 4. INTERACTIVE PAYMENT INFRASTRUCTURE SHOWCASE (Polar-inspired tabbed workflow) */}
      <section className="border-b border-[var(--pn-border)] bg-[var(--pn-bg-secondary)]/45 py-20 lg:py-24">
        <div className="mx-auto max-w-7xl px-4 sm:px-6 lg:px-8">
          <div className="mb-10 flex flex-col justify-between gap-4 md:flex-row md:items-end">
            <div className="max-w-2xl space-y-2.5">
              <p className="font-mono text-[11px] uppercase tracking-[0.14em] text-[var(--pn-primary)]">
                INFRASTRUCTURE SHOWCASE
              </p>
              <h2 className="text-3xl font-semibold tracking-[-0.025em] text-[var(--pn-text)] sm:text-4xl">
                Every transaction has a story.
              </h2>
              <p className="text-sm text-[var(--pn-text-secondary)]">
                Follow the movement of money with transparent transaction histories, clear statuses,
                and detailed financial records.
              </p>
            </div>
            <Button asChild variant="outline" size="sm">
              <Link href="/product">View full product tour</Link>
            </Button>
          </div>

          <div className="grid gap-6 lg:grid-cols-12">
            {/* Left vertical workflow tabs */}
            <div className="space-y-2 lg:col-span-5" role="tablist" aria-label="Infrastructure stages">
              {SHOWCASE_TABS.map((tab) => {
                const selected = tab.key === activeTab;
                return (
                  <button
                    key={tab.key}
                    type="button"
                    role="tab"
                    aria-selected={selected}
                    onClick={() => setActiveTab(tab.key)}
                    className={`w-full rounded-xl border p-4 text-left transition-all duration-150 cursor-pointer ${
                      selected
                        ? "border-[var(--pn-primary)]/60 bg-[var(--pn-surface)] shadow-[var(--pn-shadow-surface)]"
                        : "border-[var(--pn-border)] bg-transparent hover:border-[var(--pn-border-strong)] hover:bg-[var(--pn-surface)]/50"
                    }`}
                  >
                    <div className="flex items-center justify-between gap-2">
                      <span className="text-sm font-semibold text-[var(--pn-text)]">{tab.title}</span>
                      <span className="font-mono text-[10px] text-[var(--pn-cyan)]">{tab.endpoint.split(" ")[0]}</span>
                    </div>
                    <p className="mt-1 text-xs text-[var(--pn-text-secondary)]">{tab.subtitle}</p>
                  </button>
                );
              })}
            </div>

            {/* Right interactive preview panel */}
            <div className="lg:col-span-7">
              <div className="h-full rounded-2xl border border-[var(--pn-border-strong)] bg-[var(--pn-surface)] p-6 shadow-[var(--pn-shadow-overlay)]">
                <div className="flex flex-wrap items-center justify-between gap-3 border-b border-[var(--pn-border)] pb-4">
                  <div>
                    <p className="font-mono text-[11px] text-[var(--pn-cyan)]">{currentTab.endpoint}</p>
                    <h3 className="mt-1 text-lg font-semibold text-[var(--pn-text)]">{currentTab.heading}</h3>
                  </div>
                  <Badge variant="outline">Interactive Preview</Badge>
                </div>
                <p className="mt-3 text-xs leading-relaxed text-[var(--pn-text-secondary)]">
                  {currentTab.description}
                </p>

                <div className="mt-5 divide-y divide-[var(--pn-border-subtle)] rounded-xl border border-[var(--pn-border)] bg-[var(--pn-bg-secondary)]">
                  {currentTab.sampleRows.map((row) => (
                    <div key={row.ref} className="flex flex-wrap items-center justify-between gap-3 px-4 py-3 text-xs">
                      <div>
                        <p className="font-mono font-semibold text-[var(--pn-text)]">{row.ref}</p>
                        <p className="text-[var(--pn-text-secondary)]">{row.detail}</p>
                      </div>
                      <div className="flex items-center gap-3">
                        <span className="font-mono tabular-money font-semibold text-[var(--pn-text)]">{row.value}</span>
                        <StatusBadge status={row.state} />
                      </div>
                    </div>
                  ))}
                </div>
              </div>
            </div>
          </div>

          {/* 5-Stage Lifecycle Pipeline */}
          <div className="mt-10 grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-5">
            {INFRA_FLOW.map((item) => (
              <div
                key={item.step}
                className="rounded-xl border border-[var(--pn-border)] bg-[var(--pn-bg)] p-4"
              >
                <span className="font-mono text-[11px] font-semibold text-[var(--pn-cyan)]">{item.step}</span>
                <h4 className="mt-1 text-sm font-semibold text-[var(--pn-text)]">{item.title}</h4>
                <p className="mt-1 text-xs leading-relaxed text-[var(--pn-text-secondary)]">{item.desc}</p>
              </div>
            ))}
          </div>
        </div>
      </section>

      {/* 5 & 6. WALLET VISIBILITY + EXECUTIVE COMMAND PREVIEW */}
      <section className="border-b border-[var(--pn-border)] py-20 lg:py-24">
        <div className="mx-auto grid max-w-7xl items-center gap-10 px-4 sm:px-6 lg:grid-cols-12 lg:px-8">
          <div className="space-y-5 lg:col-span-5">
            <p className="font-mono text-[11px] uppercase tracking-[0.14em] text-[var(--pn-success)]">
              TREASURY &amp; VISIBILITY
            </p>
            <h2 className="text-3xl font-semibold tracking-[-0.025em] text-[var(--pn-text)] sm:text-4xl">
              Your money, organized across every corridor.
            </h2>
            <p className="text-sm leading-relaxed text-[var(--pn-text-secondary)]">
              Track available vs. held liquidity across currencies, stream CSV statements directly from
              PostgreSQL ledger postings, and investigate flagged transfers without leaving your workspace.
            </p>
            <ul className="space-y-2.5 text-xs text-[var(--pn-text)]">
              <li className="flex items-center gap-2">
                <CheckCircle2 className="h-4 w-4 text-[var(--pn-success)]" /> Formula-safe streaming CSV ledger statements
              </li>
              <li className="flex items-center gap-2">
                <CheckCircle2 className="h-4 w-4 text-[var(--pn-success)]" /> Dedicated available vs. held reserve visibility
              </li>
              <li className="flex items-center gap-2">
                <CheckCircle2 className="h-4 w-4 text-[var(--pn-success)]" /> Role-aware reviewer and governance views
              </li>
            </ul>
            <Button asChild size="default" className="mt-2">
              <Link href="/dashboard/wallets">Open Wallet Command View</Link>
            </Button>
          </div>

          <div className="lg:col-span-7">
            <div className="rounded-2xl border border-[var(--pn-border-strong)] bg-[var(--pn-bg-secondary)] p-5 shadow-[var(--pn-shadow-overlay)]">
              <div className="flex items-center justify-between border-b border-[var(--pn-border)] pb-3.5">
                <div className="flex items-center gap-2">
                  <span className="h-2.5 w-2.5 rounded-full bg-[#F06472]/70" />
                  <span className="h-2.5 w-2.5 rounded-full bg-[#F5B942]/70" />
                  <span className="h-2.5 w-2.5 rounded-full bg-[#22C58B]/70" />
                  <span className="ml-2 font-mono text-[11px] text-[var(--pn-text-muted)]">
                    paynest.console / command-center
                  </span>
                </div>
                <Badge variant="warning" className="text-[10px]">DEMO PREVIEW DATA</Badge>
              </div>
              <div className="mt-4 grid grid-cols-1 gap-3 sm:grid-cols-3">
                {[
                  { label: "Total Custody", value: "$280,358.00", sub: "Multi-currency equiv" },
                  { label: "Available", value: "$262,758.00", sub: "Ready for settlement" },
                  { label: "Held / Review", value: "$17,600.00", sub: "Escrow & risk holds" },
                ].map((k) => (
                  <div key={k.label} className="rounded-xl border border-[var(--pn-border)] bg-[var(--pn-surface)] p-4">
                    <p className="text-[11px] text-[var(--pn-text-muted)]">{k.label}</p>
                    <p className="mt-1 font-mono tabular-money text-lg font-semibold text-[var(--pn-text)]">{k.value}</p>
                    <p className="mt-0.5 text-[11px] text-[var(--pn-text-secondary)]">{k.sub}</p>
                  </div>
                ))}
              </div>
            </div>
          </div>
        </div>
      </section>

      {/* 7. DEVELOPER PLATFORM */}
      <section className="border-b border-[var(--pn-border)] bg-[var(--pn-bg-secondary)]/45 py-20 lg:py-24">
        <div className="mx-auto max-w-7xl px-4 sm:px-6 lg:px-8">
          <div className="grid items-start gap-10 lg:grid-cols-12">
            <div className="space-y-4 lg:col-span-5">
              <p className="font-mono text-[11px] uppercase tracking-[0.14em] text-[var(--pn-cyan)]">
                DEVELOPER EXPERIENCE
              </p>
              <h2 className="text-3xl font-semibold tracking-[-0.025em] text-[var(--pn-text)] sm:text-4xl">
                Infrastructure built for builders.
              </h2>
              <p className="text-sm leading-relaxed text-[var(--pn-text-secondary)]">
                Connect your products to reliable financial workflows with structured REST contracts,
                SHA-256 idempotency guarantees, and signed webhooks verified with zero magic globals.
              </p>
              <div className="flex flex-wrap gap-2.5 pt-2">
                <Button asChild>
                  <Link href="/developers">Explore Developer Portal</Link>
                </Button>
                <Button asChild variant="secondary">
                  <Link href="/docs">Read API Docs</Link>
                </Button>
              </div>
            </div>

            <div className="lg:col-span-7">
              <div className="overflow-hidden rounded-2xl border border-[var(--pn-border-strong)] bg-[var(--pn-bg)] shadow-[var(--pn-shadow-overlay)]">
                <div className="flex flex-wrap items-center justify-between gap-2 border-b border-[var(--pn-border)] bg-[var(--pn-bg-secondary)] px-4 py-2.5">
                  <div className="flex flex-wrap gap-1.5">
                    {(Object.keys(DEVELOPER_SNIPPETS) as Array<keyof typeof DEVELOPER_SNIPPETS>).map((key) => (
                      <button
                        key={key}
                        type="button"
                        onClick={() => setActiveSnippet(key)}
                        className={`rounded-md px-2.5 py-1 font-mono text-[11px] transition-colors cursor-pointer ${
                          activeSnippet === key
                            ? "bg-[var(--pn-surface-elevated)] text-[var(--pn-text)]"
                            : "text-[var(--pn-text-muted)] hover:text-[var(--pn-text)]"
                        }`}
                      >
                        {DEVELOPER_SNIPPETS[key].label}
                      </button>
                    ))}
                  </div>
                  <CopyButton value={currentSnippet.code} label="Copy snippet" />
                </div>
                <div className="p-5">
                  <div className="mb-3 flex items-center gap-2 text-xs text-[var(--pn-text-secondary)]">
                    <Terminal className="h-3.5 w-3.5 text-[var(--pn-cyan)]" />
                    <span>{currentSnippet.description}</span>
                  </div>
                  <pre className="overflow-x-auto rounded-lg border border-[var(--pn-border-subtle)] bg-[var(--pn-bg-secondary)] p-4 font-mono text-xs leading-relaxed text-[#E2E8F8]">
                    <code>{currentSnippet.code}</code>
                  </pre>
                </div>
              </div>
            </div>
          </div>
        </div>
      </section>

      {/* 8. SECURITY & USE CASES */}
      <section className="border-b border-[var(--pn-border)] py-20 lg:py-24">
        <div className="mx-auto max-w-7xl px-4 sm:px-6 lg:px-8">
          <div className="grid gap-10 lg:grid-cols-12">
            <div className="space-y-4 lg:col-span-6">
              <p className="font-mono text-[11px] uppercase tracking-[0.14em] text-[var(--pn-primary)]">
                SECURITY &amp; RELIABILITY
              </p>
              <h2 className="text-3xl font-semibold tracking-[-0.025em] text-[var(--pn-text)]">
                Every financial interaction deserves clarity, control, and accountability.
              </h2>
              <p className="text-sm leading-relaxed text-[var(--pn-text-secondary)]">
                Built around verifiable backend controls—never exaggerated compliance claims. Inspect
                exact authentication, database isolation, and transport rules cleanly.
              </p>
              <div className="grid grid-cols-1 gap-2.5 pt-2 sm:grid-cols-2">
                {[
                  "EdDSA (Ed25519) short-lived JWTs",
                  "Argon2id credential hashing",
                  "Per-service PostgreSQL databases",
                  "Least-privilege DB roles (`_app` / `_owner`)",
                  "mTLS between internal Go services",
                  "Server-only HttpOnly BFF session cookies",
                  "SSRF-protected outbound webhook dialer",
                  "Private S3 object vault (`payment-assets`)",
                ].map((item) => (
                  <div key={item} className="flex items-start gap-2 rounded-lg border border-[var(--pn-border)] bg-[var(--pn-surface)] px-3 py-2.5 text-xs text-[var(--pn-text)]">
                    <Lock className="mt-0.5 h-3.5 w-3.5 shrink-0 text-[var(--pn-cyan)]" />
                    <span>{item}</span>
                  </div>
                ))}
              </div>
            </div>

            <div className="space-y-4 lg:col-span-6">
              <p className="font-mono text-[11px] uppercase tracking-[0.14em] text-[var(--pn-cyan)]">
                USE CASES
              </p>
              <div className="grid gap-3">
                {[
                  {
                    icon: Building2,
                    title: "Global Multi-Currency Marketplaces",
                    desc: "Hold buyer funds in segregated custody wallets, quote real-time FX spreads, and disburse payouts cleanly.",
                  },
                  {
                    icon: Layers,
                    title: "Treasury & Financial Operations Teams",
                    desc: "Monitor reconciliation jobs, audit blocked risk holds, export CSV ledgers, and verify webhook deliveries.",
                  },
                  {
                    icon: Code2,
                    title: "Platform Engineering Organizations",
                    desc: "Deploy Go microservices locally via Docker Compose or production-scale on Neon Serverless Postgres and Kubernetes.",
                  },
                ].map((uc) => (
                  <div key={uc.title} className="flex gap-4 rounded-xl border border-[var(--pn-border)] bg-[var(--pn-surface)] p-5">
                    <div className="flex h-10 w-10 shrink-0 items-center justify-center rounded-lg border border-[var(--pn-border-strong)] bg-[var(--pn-bg-secondary)] text-[var(--pn-primary)]">
                      <uc.icon className="h-4 w-4" />
                    </div>
                    <div>
                      <h3 className="text-sm font-semibold text-[var(--pn-text)]">{uc.title}</h3>
                      <p className="mt-1 text-xs leading-relaxed text-[var(--pn-text-secondary)]">{uc.desc}</p>
                    </div>
                  </div>
                ))}
              </div>
            </div>
          </div>
        </div>
      </section>

      {/* 9. DEPLOYMENT COMPARISON + FINAL CTA */}
      <section className="py-20 lg:py-24">
        <div className="mx-auto max-w-5xl px-4 text-center sm:px-6 lg:px-8">
          <div className="rounded-2xl border border-[var(--pn-border-strong)] bg-[var(--pn-surface)] px-6 py-14 shadow-[var(--pn-shadow-overlay)] sm:px-12">
            <p className="font-mono text-[11px] uppercase tracking-[0.14em] text-[var(--pn-cyan)]">
              MONEY MOVES BETTER WITH PAYNEST
            </p>
            <h2 className="mt-3 text-3xl font-semibold tracking-[-0.025em] text-[var(--pn-text)] sm:text-4xl">
              Financial infrastructure for everything you&apos;re building.
            </h2>
            <p className="mx-auto mt-3 max-w-2xl text-sm text-[var(--pn-text-secondary)]">
              Start in self-contained deterministic demo mode today, or connect your running Go Gateway
              over BFF cookies when ready.
            </p>
            <div className="mt-7 flex flex-wrap justify-center gap-3">
              <Button asChild variant="white" size="lg" className="rounded-full px-7">
                <Link href="/register">
                  Create workspace <ArrowRight className="h-4 w-4" />
                </Link>
              </Button>
              <Button asChild variant="secondary" size="lg" className="rounded-full px-7">
                <Link href="/docs">Explore API docs</Link>
              </Button>
            </div>
          </div>
        </div>
      </section>
    </div>
  );
}
