"use client";

import Link from "next/link";
import { useState } from "react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { CheckCircle2, ChevronDown, Minus } from "lucide-react";

const PLANS = [
  {
    name: "Starter",
    tagline: "Configurable Open Architecture",
    monthly: "Self-Hosted ($0)",
    annual: "Self-Hosted ($0)",
    badge: "MIT Local / Demo",
    description: "Run all six Go microservices locally via Docker Compose or explore Paynest in deterministic mock mode.",
    features: [
      "Deterministic DEMO DATA operational console",
      "6 Go services + local Postgres containers",
      "Gateway BFF proxy & TypeScript API contracts",
      "Standard Webhooks HMAC signing harness",
    ],
    cta: "Get started",
    href: "/register",
    featured: false,
  },
  {
    name: "Growth",
    tagline: "Serverless Neon + Object Vault",
    monthly: "Configurable Tier",
    annual: "Configurable Tier",
    badge: "Recommended Topology",
    description: "Built for teams orchestrating isolated per-service Neon Postgres databases and private S3 payment assets.",
    features: [
      "5 isolated Neon Postgres databases (_app / _owner)",
      "Private Neon Object Storage (payment-assets)",
      "Multi-currency FX quotes & basis-point ledger fees",
      "Leader-elected ledger reconciliation worker",
    ],
    cta: "Explore Console",
    href: "/dashboard",
    featured: true,
  },
  {
    name: "Scale",
    tagline: "Enterprise Kubernetes Operations",
    monthly: "Custom Architecture",
    annual: "Custom Architecture",
    badge: "Zero-Trust Control",
    description: "Multi-replica Helm deployment with pre-upgrade DB migration hooks, mTLS rotation, and full observability.",
    features: [
      "Helm + Kind / Kubernetes network policy isolation",
      "Internal reviewer risk & audit console (:9083)",
      "OpenTelemetry + Jaeger + Prometheus telemetry",
      "Configurable velocity & threshold review policies",
    ],
    cta: "Contact team",
    href: "/contact",
    featured: false,
  },
];

const COMPARISON = [
  { cap: "Double-entry ledger & CSV exports", starter: true, growth: true, scale: true },
  { cap: "Idempotent transfers & saga holds", starter: true, growth: true, scale: true },
  { cap: "Neon pooled + direct migration DSNs", starter: false, growth: true, scale: true },
  { cap: "Private Object Storage (/v1/assets)", starter: false, growth: true, scale: true },
  { cap: "Dedicated Kubernetes mTLS CA & HPA", starter: false, growth: false, scale: true },
  { cap: "Internal reviewer compliance APIs", starter: false, growth: true, scale: true },
];

const FAQS = [
  {
    q: "Are there fabricated percentage transaction fees or hidden margins?",
    a: "No. Paynest is payment infrastructure software backed by MIT-licensed Go services. Any commercial fee tiers here are configurable templates without invented per-swipe percentages.",
  },
  {
    q: "How does Demo Mode differ from Live Gateway Mode?",
    a: "When NEXT_PUBLIC_DATA_MODE=mock, deterministic seed datasets let you test UI workflows safely (badged DEMO DATA). Setting NEXT_PUBLIC_DATA_MODE=api proxies real authenticated requests via BFF HttpOnly cookies to the Go Gateway.",
  },
  {
    q: "Why does Paynest separate pooled and direct database URLs?",
    a: "Runtime Go services connect through Neon pooled endpoints for horizontal scalability, while golang-migrate executes advisory locks and concurrent indexes over direct unpooled Neon endpoints.",
  },
];

export default function PricingPage() {
  const [billing, setBilling] = useState<"monthly" | "annual">("annual");
  const [openFaq, setOpenFaq] = useState<number | null>(0);

  return (
    <div className="mx-auto max-w-7xl space-y-16 px-4 py-16 sm:px-6 lg:px-8 lg:py-20">
      <div className="mx-auto max-w-2xl space-y-4 text-center">
        <p className="font-mono text-[11px] uppercase tracking-[0.14em] text-[var(--pn-cyan)]">
          DEPLOYMENT &amp; PACKAGING MODELS
        </p>
        <h1 className="text-4xl font-semibold tracking-[-0.03em] text-[var(--pn-text)] sm:text-5xl">
          Transparent infrastructure plans built to scale cleanly.
        </h1>
        <p className="text-sm text-[var(--pn-text-secondary)]">
          Configurable architecture tiers illustrating local sandbox, Neon cloud, and enterprise Kubernetes deployments.
        </p>

        {/* Billing period toggle */}
        <div className="inline-flex items-center rounded-full border border-[var(--pn-border-strong)] bg-[var(--pn-bg-secondary)] p-1 text-xs">
          <button
            type="button"
            onClick={() => setBilling("monthly")}
            className={`rounded-full px-4 py-1.5 font-medium transition-colors cursor-pointer ${
              billing === "monthly" ? "bg-[var(--pn-surface-elevated)] text-[var(--pn-text)]" : "text-[var(--pn-text-secondary)]"
            }`}
          >
            Monthly billing view
          </button>
          <button
            type="button"
            onClick={() => setBilling("annual")}
            className={`rounded-full px-4 py-1.5 font-medium transition-colors cursor-pointer ${
              billing === "annual" ? "bg-[var(--pn-surface-elevated)] text-[var(--pn-text)]" : "text-[var(--pn-text-secondary)]"
            }`}
          >
            Annual planning
          </button>
        </div>
      </div>

      {/* Tiers grid */}
      <div className="grid gap-px border border-[var(--pn-border)] bg-[var(--pn-border)] lg:grid-cols-3">
        {PLANS.map((tier) => (
          <Card
            key={tier.name}
            className={`rounded-none border-0 shadow-none ${
              tier.featured ? "bg-[var(--pn-surface)]" : "bg-[var(--pn-bg)]"
            }`}
          >
            <CardContent className="flex h-full flex-col justify-between p-8">
              <div>
                <div className="flex items-center justify-between gap-2">
                  <h2 className="text-lg font-semibold text-[var(--pn-text)]">{tier.name}</h2>
                  <Badge variant={tier.featured ? "cyan" : "outline"}>{tier.badge}</Badge>
                </div>
                <p className="mt-1 font-mono text-[11px] text-[var(--pn-text-muted)]">{tier.tagline}</p>
                <div className="mt-5 text-2xl font-semibold tracking-tight text-[var(--pn-text)]">
                  {billing === "annual" ? tier.annual : tier.monthly}
                </div>
                <p className="mt-2.5 text-xs leading-relaxed text-[var(--pn-text-secondary)]">{tier.description}</p>
                <ul className="mt-6 space-y-2.5 border-t border-[var(--pn-border)] pt-5">
                  {tier.features.map((f) => (
                    <li key={f} className="flex items-start gap-2 text-xs text-[var(--pn-text)]">
                      <CheckCircle2 className="mt-0.5 h-3.5 w-3.5 shrink-0 text-[var(--pn-success)]" />
                      <span>{f}</span>
                    </li>
                  ))}
                </ul>
              </div>
              <Button asChild variant={tier.featured ? "white" : "secondary"} className="mt-8 w-full rounded-full">
                <Link href={tier.href}>{tier.cta}</Link>
              </Button>
            </CardContent>
          </Card>
        ))}
      </div>

      {/* Ghost-inspired Comparison Matrix */}
      <div className="space-y-4">
        <h2 className="text-xl font-semibold tracking-tight text-[var(--pn-text)]">Capability Matrix</h2>
        <div className="overflow-x-auto rounded-xl border border-[var(--pn-border)] bg-[var(--pn-surface)]">
          <table className="w-full min-w-[600px] border-collapse text-left text-xs">
            <thead>
              <tr className="border-b border-[var(--pn-border)] bg-[var(--pn-bg-secondary)] text-[var(--pn-text-muted)]">
                <th className="px-5 py-3.5 font-semibold uppercase tracking-wider">Capability</th>
                <th className="px-5 py-3.5 text-center font-semibold uppercase tracking-wider">Starter</th>
                <th className="px-5 py-3.5 text-center font-semibold uppercase tracking-wider">Growth</th>
                <th className="px-5 py-3.5 text-center font-semibold uppercase tracking-wider">Scale</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-[var(--pn-border-subtle)]">
              {COMPARISON.map((row) => (
                <tr key={row.cap}>
                  <td className="px-5 py-3.5 font-medium text-[var(--pn-text)]">{row.cap}</td>
                  {[row.starter, row.growth, row.scale].map((yes, i) => (
                    <td key={i} className="px-5 py-3.5 text-center">
                      {yes ? (
                        <CheckCircle2 className="mx-auto h-4 w-4 text-[var(--pn-success)]" />
                      ) : (
                        <Minus className="mx-auto h-4 w-4 text-[var(--pn-text-muted)]" />
                      )}
                    </td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </div>

      {/* FAQ Accordion */}
      <div className="mx-auto max-w-3xl space-y-3">
        <h2 className="text-xl font-semibold tracking-tight text-[var(--pn-text)]">Frequently Asked Questions</h2>
        <div className="divide-y divide-[var(--pn-border)] rounded-xl border border-[var(--pn-border)] bg-[var(--pn-surface)]">
          {FAQS.map((item, idx) => {
            const isOpen = openFaq === idx;
            return (
              <div key={item.q} className="px-5 py-4">
                <button
                  type="button"
                  aria-expanded={isOpen}
                  onClick={() => setOpenFaq(isOpen ? null : idx)}
                  className="flex w-full items-center justify-between gap-4 text-left text-sm font-medium text-[var(--pn-text)] cursor-pointer"
                >
                  <span>{item.q}</span>
                  <ChevronDown className={`h-4 w-4 shrink-0 text-[var(--pn-text-secondary)] transition-transform ${isOpen ? "rotate-180" : ""}`} />
                </button>
                {isOpen && (
                  <p className="mt-2.5 text-xs leading-relaxed text-[var(--pn-text-secondary)]">{item.a}</p>
                )}
              </div>
            );
          })}
        </div>
      </div>
    </div>
  );
}
