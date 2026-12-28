"use client";

import dynamic from "next/dynamic";
import Link from "next/link";
import { useEffect, useRef, useState } from "react";
import gsap from "gsap";
import { ScrollTrigger } from "gsap/ScrollTrigger";
import { Button } from "@/components/ui/button";
import { Badge } from "@/components/ui/badge";
import { Card, CardContent } from "@/components/ui/card";
import { CopyButton } from "@/components/dashboard/ActionButtons";
import { StatusBadge } from "@/components/dashboard/StatusBadge";
import { PaynestHeroFallback } from "@/components/three/PaynestHeroScene";
import {
  Activity,
  ArrowRight,
  CheckCircle2,
  Code2,
  CreditCard,
  Database,
  Globe,
  KeyRound,
  Lock,
  Network,
  RefreshCw,
  Shield,
  ShieldCheck,
  TrendingUp,
  Wallet,
  Webhook,
} from "lucide-react";

const LazyHeroCanvas = dynamic(
  () => import("@/components/three/PaynestHeroScene").then((m) => m.PaynestHeroCanvas),
  { ssr: false, loading: () => <PaynestHeroFallback /> },
);

const HIGHLIGHTS = [
  { label: "Ledger Precision", detail: "Strict int64 double-entry + DEFERRABLE balance triggers", icon: Database },
  { label: "Edge Auth", detail: "Ed25519 JWT signing + Argon2id + rotating refresh families", icon: KeyRound },
  { label: "Transfer Sagas", detail: "Hold -> Screen -> Capture/Release with automatic compensation", icon: RefreshCw },
  { label: "Service Isolation", detail: "Six Go microservices with mTLS & per-service Postgres DBs", icon: ShieldCheck },
];

const CAPABILITIES = [
  {
    id: "wallet",
    title: "Smart Wallet & Ledger",
    status: "Backend Integrated",
    description:
      "Multi-currency wallets backed by immutable double-entry ledger tables, idempotent deposits, and streaming CSV statements.",
    icon: Wallet,
    accent: "text-[#4F8CFF] bg-[#4F8CFF]/15 border-[#4F8CFF]/30",
  },
  {
    id: "transfers",
    title: "Saga-Orchestrated Transfers",
    status: "Backend Integrated",
    description:
      "Asynchronous idempotent transfers coordinating wallet holds, velocity risk screening, manual review holds, and safe reversals.",
    icon: ArrowRight,
    accent: "text-[#43D9F5] bg-[#43D9F5]/15 border-[#43D9F5]/30",
  },
  {
    id: "links",
    title: "Payment Links & Checkout",
    status: "Preview Module",
    description:
      "Clean link generation, hosted checkout flows, and receipt views ready to connect once public checkout endpoints are wired.",
    icon: CreditCard,
    accent: "text-[#815BFF] bg-[#815BFF]/15 border-[#815BFF]/30",
  },
  {
    id: "fx",
    title: "Multi-Currency FX Engine",
    status: "Backend Integrated",
    description:
      "Exact ten-billionths decimal quotes (`USD`, `EUR`, `GBP`, `JPY`, `KWD`), expiring quote countdowns, and basis-point fee accounting.",
    icon: Globe,
    accent: "text-[#35D6A0] bg-[#35D6A0]/15 border-[#35D6A0]/30",
  },
  {
    id: "risk",
    title: "Fraud & Velocity Protection",
    status: "Backend Active",
    description:
      "Sliding-window Redis velocity screening, threshold-triggered manual review holds, and immutable `audit_log` tracking.",
    icon: Shield,
    accent: "text-[#F5B95B] bg-[#F5B95B]/15 border-[#F5B95B]/30",
  },
  {
    id: "analytics",
    title: "Financial Analytics & Webhooks",
    status: "Hybrid / Real Webhooks",
    description:
      "Treasury telemetry, signed HMAC-SHA256 outbound webhooks (`Webhook-Signature`), delivery logs, and dead-letter replay.",
    icon: TrendingUp,
    accent: "text-[#4F8CFF] bg-[#4F8CFF]/15 border-[#4F8CFF]/30",
  },
];

const FLOW_STEPS = [
  { key: "initiate", title: "Initiate Payment", service: "Gateway :8080", desc: "Client submits POST /v1/transfers with Idempotency-Key and Bearer EdDSA JWT." },
  { key: "auth", title: "Authenticate", service: "Auth Edge", desc: "Gateway verifies Ed25519 signature, enforces rate limits, and forwards caller identity." },
  { key: "validate", title: "Validate", service: "Transfer Handler", desc: "Checks UUID format, positive minor-unit amount, currency code, and idempotency fingerprint." },
  { key: "process", title: "Process", service: "Wallet gRPC mTLS", desc: "Saga places a durable ledger hold and invokes velocity + threshold risk screening." },
  { key: "settle", title: "Settle", service: "Double-Entry DB", desc: "Captures held funds (or compensates on failure) under DEFERRABLE balanced transaction checks." },
  { key: "notify", title: "Notify", service: "Outbox & Webhook", desc: "Transactional outbox relays NATS JetStream events to Notification SMTP & HMAC Webhooks." },
];

const SECURITY_TRUST = [
  "EdDSA (Ed25519) JWT authentication & rotating refresh tokens",
  "Argon2id password hashing",
  "Role-based access control (`reviewer` internal scope)",
  "SHA-256 request-fingerprinted Idempotency-Key enforcement",
  "Append-only double-entry ledger with constraint triggers",
  "Mutual TLS (`internal/platform/mtls`) between internal services",
  "Standard Webhooks HMAC-SHA256 delivery signatures",
  "Private Neon Object Storage (`payment-assets`) via signed backend",
  "Saga hold / capture / release compensation guarantees",
  "OpenTelemetry tracing, Prometheus metrics, and audit trails",
];

const CODE_SNIPPETS: Record<string, { label: string; title: string; code: string }> = {
  transfer: {
    label: "POST /v1/transfers",
    title: "Create an idempotent saga transfer via Gateway",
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
    title: "Lock an expiring exchange quote with exact integer math",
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
    label: "HMAC Webhook Verify",
    title: "Verify Standard Webhooks HMAC-SHA256 signature header",
    code: `// Headers: Webhook-Id, Webhook-Timestamp, Webhook-Signature
const signedContent = \`\${id}.\${timestamp}.\${rawBody}\`;
const expected = "v1," + crypto
  .createHmac("sha256", Buffer.from(secret.replace("whsec_", ""), "base64"))
  .update(signedContent)
  .digest("base64");`,
  },
};

export function LandingSections() {
  const scopeRef = useRef<HTMLDivElement>(null);
  const [activeFlow, setActiveFlow] = useState(0);
  const [activeSnippet, setActiveSnippet] = useState<"transfer" | "fx" | "webhook">("transfer");

  useEffect(() => {
    const reduced = window.matchMedia("(prefers-reduced-motion: reduce)").matches;
    if (reduced || !scopeRef.current) return;

    gsap.registerPlugin(ScrollTrigger);
    const ctx = gsap.context(() => {
      gsap.fromTo(
        ".pn-hero-stagger",
        { y: 10 },
        {
          y: 0,
          duration: 0.38,
          stagger: 0.05,
          ease: "power2.out",
          clearProps: "transform",
        },
      );

      gsap.from(".pn-reveal-card", {
        scrollTrigger: {
          trigger: ".pn-capabilities-grid",
          start: "top 82%",
          once: true,
        },
        y: 24,
        opacity: 0,
        duration: 0.65,
        stagger: 0.08,
        ease: "power2.out",
      });

      gsap.from(".pn-flow-node", {
        scrollTrigger: {
          trigger: ".pn-flow-section",
          start: "top 80%",
          once: true,
        },
        scale: 0.94,
        opacity: 0,
        duration: 0.55,
        stagger: 0.07,
        ease: "power2.out",
      });
    }, scopeRef);

    return () => ctx.revert();
  }, []);

  return (
    <div ref={scopeRef} className="overflow-hidden">
      {/* SECTION 2: HERO */}
      <section className="relative paynest-grid-bg border-b border-slate-400/[0.12] py-16 sm:py-24">
        <div className="mx-auto grid max-w-7xl items-center gap-12 px-4 sm:px-6 lg:grid-cols-12 lg:px-8">
          <div className="space-y-6 lg:col-span-6">
            <div className="pn-hero-stagger">
              <Badge variant="cyan" className="px-3 py-1 font-mono text-[11px] tracking-widest">
                THE NEXT GENERATION OF PAYMENT INFRASTRUCTURE
              </Badge>
            </div>

            <h1 className="pn-hero-stagger text-4xl font-semibold tracking-tight text-[#F5F7FF] sm:text-5xl lg:text-6xl lg:leading-[1.06]">
              Move Money.
              <span className="block bg-gradient-to-r from-[#43D9F5] via-[#4F8CFF] to-[#815BFF] bg-clip-text text-transparent">
                Build Momentum.
              </span>
            </h1>

            <p className="pn-hero-stagger max-w-xl text-base leading-relaxed text-[#9AA8C4] sm:text-lg">
              One intelligent platform for modern payments, secure money movement, double-entry
              ledger operations, and real-time financial control.
            </p>

            <div className="pn-hero-stagger flex flex-wrap items-center gap-3.5 pt-2">
              <Button asChild size="lg">
                <Link href="/signup">
                  Get Started <ArrowRight className="h-4 w-4" />
                </Link>
              </Button>
              <Button asChild variant="secondary" size="lg">
                <Link href="/dashboard">Explore Platform</Link>
              </Button>
            </div>

            <div className="pn-hero-stagger flex flex-wrap items-center gap-6 pt-3 text-xs text-[#9AA8C4]">
              <span className="inline-flex items-center gap-1.5">
                <CheckCircle2 className="h-4 w-4 text-[#35D6A0]" /> Go Microservices + Gateway
              </span>
              <span className="inline-flex items-center gap-1.5">
                <CheckCircle2 className="h-4 w-4 text-[#43D9F5]" /> Neon Postgres + Private S3
              </span>
              <span className="inline-flex items-center gap-1.5">
                <CheckCircle2 className="h-4 w-4 text-[#815BFF]" /> Zero Floating-Point Money
              </span>
            </div>
          </div>

          <div className="lg:col-span-6">
            <LazyHeroCanvas />
          </div>
        </div>
      </section>

      {/* SECTION 3: PLATFORM HIGHLIGHTS STRIP */}
      <section className="border-b border-slate-400/[0.12] bg-[#0C1224]/70 py-10">
        <div className="mx-auto grid max-w-7xl grid-cols-1 gap-6 px-4 sm:grid-cols-2 sm:px-6 lg:grid-cols-4 lg:px-8">
          {HIGHLIGHTS.map((item) => (
            <div key={item.label} className="flex items-start gap-3">
              <div className="flex h-10 w-10 shrink-0 items-center justify-center rounded-xl border border-[#4F8CFF]/25 bg-[#4F8CFF]/10 text-[#4F8CFF]">
                <item.icon className="h-4 w-4" />
              </div>
              <div>
                <p className="text-sm font-semibold text-[#F5F7FF]">{item.label}</p>
                <p className="mt-0.5 text-xs leading-relaxed text-[#9AA8C4]">{item.detail}</p>
              </div>
            </div>
          ))}
        </div>
      </section>

      {/* SECTION 4: PRODUCT OVERVIEW — CUSTOM INTERACTIVE MOCKUP */}
      <section className="py-20 sm:py-24">
        <div className="mx-auto max-w-7xl px-4 sm:px-6 lg:px-8">
          <div className="mb-10 max-w-2xl space-y-2">
            <Badge variant="default">PRODUCT OVERVIEW</Badge>
            <h2 className="text-3xl font-semibold tracking-tight text-[#F5F7FF] sm:text-4xl">
              Built as a financial command center, not another template.
            </h2>
            <p className="text-sm leading-relaxed text-[#9AA8C4]">
              Inspect multi-currency balances, idempotent transfer sagas, risk queues, and signed
              webhooks inside one cohesive dark command interface.
            </p>
          </div>

          <div className="paynest-glass group rounded-3xl p-5 sm:p-8 transition-transform duration-300 hover:-translate-y-1">
            <div className="mb-6 flex flex-wrap items-center justify-between gap-4 border-b border-slate-400/15 pb-4">
              <div className="flex items-center gap-3">
                <div className="flex gap-1.5">
                  <span className="h-2.5 w-2.5 rounded-full bg-[#F16D83]/70" />
                  <span className="h-2.5 w-2.5 rounded-full bg-[#F5B95B]/70" />
                  <span className="h-2.5 w-2.5 rounded-full bg-[#35D6A0]/70" />
                </div>
                <span className="font-mono text-xs text-[#9AA8C4]">paynest.app / dashboard</span>
              </div>
              <Badge variant="warning" className="font-mono text-[10px]">
                SAMPLE TELEMETRY PREVIEW
              </Badge>
            </div>

            <div className="grid gap-5 lg:grid-cols-12">
              <div className="space-y-4 lg:col-span-4">
                <div className="rounded-2xl border border-slate-400/15 bg-[#0C1224] p-5">
                  <p className="text-xs text-[#9AA8C4]">Primary USD Treasury Balance</p>
                  <p className="mt-1 font-mono text-3xl font-semibold text-[#F5F7FF]">$198,750.00</p>
                  <div className="mt-3 flex items-center justify-between text-xs text-[#9AA8C4]">
                    <span>Available: <span className="font-mono text-[#35D6A0]">$184,250.00</span></span>
                    <span>Held: <span className="font-mono text-[#F5B95B]">$14,500.00</span></span>
                  </div>
                </div>
                <div className="rounded-2xl border border-slate-400/15 bg-[#0C1224] p-5">
                  <div className="flex items-center justify-between">
                    <p className="text-xs font-medium text-[#9AA8C4]">Payment Flow Signal</p>
                    <Activity className="h-4 w-4 text-[#43D9F5]" />
                  </div>
                  <div className="mt-4 flex items-end gap-2 h-24">
                    {[38, 54, 46, 68, 72, 62, 86, 78, 92, 84, 96].map((h, i) => (
                      <div
                        key={i}
                        className="flex-1 rounded-t-md bg-gradient-to-t from-[#4F8CFF]/40 to-[#43D9F5]"
                        style={{ height: `${h}%` }}
                      />
                    ))}
                  </div>
                </div>
              </div>

              <div className="rounded-2xl border border-slate-400/15 bg-[#0C1224] p-5 lg:col-span-8">
                <div className="mb-4 flex items-center justify-between">
                  <div>
                    <p className="text-sm font-semibold text-[#F5F7FF]">Recent Ledger &amp; Saga Activity</p>
                    <p className="text-xs text-[#6F7F9E]">Balanced debit/credit records &amp; hold transitions</p>
                  </div>
                  <Button asChild size="sm" variant="secondary">
                    <Link href="/dashboard">Launch Live Demo</Link>
                  </Button>
                </div>
                <div className="divide-y divide-slate-400/10">
                  {[
                    { id: "STL-2026-9841", desc: "Treasury settlement deposit", amt: "+$50,000.00 USD", status: "completed" },
                    { id: "TRF-2026-4412", desc: "Transfer to Bob Okafor Supplier", amt: "-$1,500.00 USD", status: "in_review" },
                    { id: "FX-8840-EUR", desc: "FX quote USD -> EUR @ 0.9215", amt: "+€9,215.00 EUR", status: "completed" },
                    { id: "TRF-2026-4407", desc: "Compensated hold release", amt: "+$750.00 USD", status: "reversed" },
                  ].map((tx) => (
                    <div key={tx.id} className="flex flex-wrap items-center justify-between gap-3 py-3 text-xs">
                      <div>
                        <p className="font-mono text-[#43D9F5]">{tx.id}</p>
                        <p className="text-[#9AA8C4]">{tx.desc}</p>
                      </div>
                      <div className="flex items-center gap-3">
                        <span className="font-mono font-semibold text-[#F5F7FF]">{tx.amt}</span>
                        <StatusBadge status={tx.status} />
                      </div>
                    </div>
                  ))}
                </div>
              </div>
            </div>
          </div>
        </div>
      </section>

      {/* SECTION 5: CORE CAPABILITIES */}
      <section className="border-y border-slate-400/[0.12] bg-[#0C1224]/50 py-20 sm:py-24">
        <div className="mx-auto max-w-7xl px-4 sm:px-6 lg:px-8">
          <div className="mb-12 max-w-2xl space-y-2">
            <Badge variant="secondary">CORE CAPABILITIES</Badge>
            <h2 className="text-3xl font-semibold tracking-tight text-[#F5F7FF] sm:text-4xl">
              Every primitive your financial stack needs.
            </h2>
            <p className="text-sm text-[#9AA8C4]">
              Verified Go microservices for wallets, transfers, FX, risk, and webhooks — paired
              with preview workflows for upcoming product extensions.
            </p>
          </div>

          <div className="pn-capabilities-grid grid gap-5 sm:grid-cols-2 lg:grid-cols-3">
            {CAPABILITIES.map((cap) => (
              <Card key={cap.id} className="pn-reveal-card transition-all duration-200 hover:-translate-y-1 hover:border-[#4F8CFF]/40">
                <CardContent className="flex h-full flex-col justify-between p-6">
                  <div>
                    <div className="mb-4 flex items-center justify-between gap-2">
                      <div className={`flex h-10 w-10 items-center justify-center rounded-xl border ${cap.accent}`}>
                        <cap.icon className="h-5 w-5" />
                      </div>
                      <Badge variant="outline" className="font-mono text-[10px]">
                        {cap.status}
                      </Badge>
                    </div>
                    <h3 className="text-lg font-semibold text-[#F5F7FF]">{cap.title}</h3>
                    <p className="mt-2 text-xs leading-relaxed text-[#9AA8C4]">{cap.description}</p>
                  </div>
                  <Link
                    href={`/features#${cap.id}`}
                    className="mt-5 inline-flex items-center gap-1 text-xs font-medium text-[#4F8CFF] hover:text-[#43D9F5]"
                  >
                    Explore capability <ArrowRight className="h-3.5 w-3.5" />
                  </Link>
                </CardContent>
              </Card>
            ))}
          </div>
        </div>
      </section>

      {/* SECTION 6: ANIMATED PAYMENT FLOW */}
      <section className="pn-flow-section py-20 sm:py-24">
        <div className="mx-auto max-w-7xl px-4 sm:px-6 lg:px-8">
          <div className="mb-10 max-w-2xl space-y-2">
            <Badge variant="cyan">END-TO-END ORCHESTRATION</Badge>
            <h2 className="text-3xl font-semibold tracking-tight text-[#F5F7FF] sm:text-4xl">
              Deterministic execution from API edge to ledger settlement.
            </h2>
            <p className="text-sm text-[#9AA8C4]">
              Select any stage in the Paynest sequence to inspect how internal Go services coordinate each request.
            </p>
          </div>

          <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-6">
            {FLOW_STEPS.map((step, i) => {
              const active = i === activeFlow;
              return (
                <button
                  key={step.key}
                  type="button"
                  onClick={() => setActiveFlow(i)}
                  className={`pn-flow-node relative rounded-2xl border p-4 text-left transition-all cursor-pointer ${
                    active
                      ? "border-[#43D9F5] bg-[#17223B] shadow-[0_0_24px_-8px_rgba(67,217,245,0.65)]"
                      : "border-slate-400/15 bg-[#111A30] hover:border-[#4F8CFF]/45"
                  }`}
                >
                  <span className="font-mono text-[10px] text-[#43D9F5]">0{i + 1}</span>
                  <p className="mt-1 text-sm font-semibold text-[#F5F7FF]">{step.title}</p>
                  <p className="mt-0.5 text-[11px] text-[#9AA8C4]">{step.service}</p>
                </button>
              );
            })}
          </div>

          <Card className="mt-5 border-[#4F8CFF]/25 bg-[#0C1224]">
            <CardContent className="flex flex-col justify-between gap-4 p-6 sm:flex-row sm:items-center">
              <div className="space-y-1">
                <div className="flex items-center gap-2">
                  <Network className="h-4 w-4 text-[#43D9F5]" />
                  <span className="font-mono text-xs uppercase text-[#43D9F5]">
                    {FLOW_STEPS[activeFlow].service}
                  </span>
                </div>
                <p className="text-base font-semibold text-[#F5F7FF]">{FLOW_STEPS[activeFlow].title}</p>
                <p className="text-sm text-[#9AA8C4]">{FLOW_STEPS[activeFlow].desc}</p>
              </div>
              <Button asChild variant="secondary" size="sm">
                <Link href="/transfers">Inspect Transfer Saga UI</Link>
              </Button>
            </CardContent>
          </Card>
        </div>
      </section>

      {/* SECTION 7: SECURITY & RELIABILITY */}
      <section className="border-y border-slate-400/[0.12] bg-[#0C1224]/70 py-20 sm:py-24">
        <div className="mx-auto grid max-w-7xl gap-10 px-4 sm:px-6 lg:grid-cols-12 lg:px-8">
          <div className="space-y-4 lg:col-span-5">
            <Badge variant="success">SECURITY BY ARCHITECTURE</Badge>
            <h2 className="text-3xl font-semibold tracking-tight text-[#F5F7FF] sm:text-4xl">
              Zero-trust primitives enforced inside the backend.
            </h2>
            <p className="text-sm leading-relaxed text-[#9AA8C4]">
              Every security guarantee highlights real cryptographic and database controls active in
              the Payments Go codebase — never marketing hype or unverified compliance claims.
            </p>
            <Button asChild variant="outline">
              <Link href="/security">
                Read Security Architecture <ArrowRight className="h-4 w-4" />
              </Link>
            </Button>
          </div>

          <div className="grid gap-3 sm:grid-cols-2 lg:col-span-7">
            {SECURITY_TRUST.map((item) => (
              <div
                key={item}
                className="flex items-start gap-2.5 rounded-xl border border-slate-400/[0.13] bg-[#111A30] p-3.5 text-xs text-[#E2E8F8]"
              >
                <Lock className="mt-0.5 h-3.5 w-3.5 shrink-0 text-[#35D6A0]" />
                <span>{item}</span>
              </div>
            ))}
          </div>
        </div>
      </section>

      {/* SECTION 8: DEVELOPER EXPERIENCE */}
      <section className="py-20 sm:py-24">
        <div className="mx-auto grid max-w-7xl items-center gap-10 px-4 sm:px-6 lg:grid-cols-12 lg:px-8">
          <div className="space-y-4 lg:col-span-5">
            <Badge variant="default">DEVELOPER EXPERIENCE</Badge>
            <h2 className="text-3xl font-semibold tracking-tight text-[#F5F7FF] sm:text-4xl">
              Clean JSON contracts, predictable errors, and signed webhooks.
            </h2>
            <p className="text-sm leading-relaxed text-[#9AA8C4]">
              One Gateway edge (`http://localhost:8080`) with strict request IDs, idempotency
              replay headers, and constant-time Standard Webhooks verification.
            </p>
            <div className="flex flex-wrap gap-3 pt-1">
              <Button asChild>
                <Link href="/developers">
                  <Code2 className="h-4 w-4" /> Open Developer Portal
                </Link>
              </Button>
              <Button asChild variant="secondary">
                <Link href="/webhooks">
                  <Webhook className="h-4 w-4" /> Webhook Inspector
                </Link>
              </Button>
            </div>
          </div>

          <div className="lg:col-span-7">
            <Card className="border-slate-400/20 bg-[#0C1224]">
              <div className="flex flex-wrap items-center justify-between gap-2 border-b border-slate-400/15 px-4 py-3">
                <div className="flex flex-wrap gap-1.5">
                  {(Object.keys(CODE_SNIPPETS) as Array<keyof typeof CODE_SNIPPETS>).map((key) => (
                    <button
                      key={key}
                      type="button"
                      onClick={() => setActiveSnippet(key as "transfer" | "fx" | "webhook")}
                      className={`rounded-lg px-2.5 py-1 font-mono text-xs transition-colors cursor-pointer ${
                        activeSnippet === key
                          ? "bg-[#17223B] text-[#43D9F5]"
                          : "text-[#9AA8C4] hover:text-[#F5F7FF]"
                      }`}
                    >
                      {CODE_SNIPPETS[key].label}
                    </button>
                  ))}
                </div>
                <CopyButton value={CODE_SNIPPETS[activeSnippet].code} label="Copy snippet" />
              </div>
              <CardContent className="p-5">
                <p className="mb-3 text-xs text-[#9AA8C4]">{CODE_SNIPPETS[activeSnippet].title}</p>
                <pre className="overflow-x-auto rounded-xl border border-slate-400/10 bg-[#070B18] p-4 font-mono text-xs leading-relaxed text-[#E2E8F8]">
                  <code>{CODE_SNIPPETS[activeSnippet].code}</code>
                </pre>
              </CardContent>
            </Card>
          </div>
        </div>
      </section>

      {/* SECTION 9: FINAL CTA */}
      <section className="py-20">
        <div className="mx-auto max-w-5xl px-4 sm:px-6 lg:px-8">
          <div className="relative overflow-hidden rounded-3xl border border-[#4F8CFF]/30 bg-gradient-to-br from-[#16254A] via-[#111A30] to-[#1D1847] px-6 py-14 text-center shadow-2xl sm:px-12">
            <div
              className="pointer-events-none absolute -top-20 left-1/2 h-48 w-96 -translate-x-1/2 rounded-full bg-[#4F8CFF]/25 blur-3xl"
              aria-hidden="true"
            />
            <h2 className="relative text-3xl font-semibold tracking-tight text-[#F5F7FF] sm:text-4xl">
              Your financial infrastructure starts here.
            </h2>
            <p className="relative mx-auto mt-3 max-w-xl text-sm text-[#C2CCE0]">
              Explore Paynest immediately in deterministic demo mode or connect directly to your
              running Go API Gateway.
            </p>
            <div className="relative mt-7 flex flex-wrap justify-center gap-3.5">
              <Button asChild size="lg">
                <Link href="/signup">
                  Create Account <ArrowRight className="h-4 w-4" />
                </Link>
              </Button>
              <Button asChild variant="secondary" size="lg">
                <Link href="/docs">Explore Documentation</Link>
              </Button>
            </div>
          </div>
        </div>
      </section>
    </div>
  );
}
