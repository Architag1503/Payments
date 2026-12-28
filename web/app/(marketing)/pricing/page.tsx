import Link from "next/link";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { CheckCircle2 } from "lucide-react";

const TIERS = [
  {
    name: "Developer Sandbox",
    price: "$0",
    period: "local / demo",
    badge: "Open Source Stack",
    description: "Run all six Go microservices with local Docker Postgres or deterministic frontend mock mode.",
    features: [
      "Deterministic DEMO DATA environment",
      "Full Gateway API proxy & TypeScript SDK client",
      "Up to 5 Neon Postgres service databases",
      "Signed HMAC-SHA256 webhook receiver test harness",
    ],
    cta: "Start Building",
    href: "/signup",
    highlight: false,
  },
  {
    name: "Growth Treasury",
    price: "Custom",
    period: "per active corridor",
    badge: "Most Popular Architecture",
    description: "Designed for platforms orchestrating multi-currency wallets, saga transfers, and automated risk holds.",
    features: [
      "Neon pooled + direct migration pipeline",
      "Private S3 document storage (disputes, invoices, receipts)",
      "Leader-elected daily ledger reconciliation",
      "Custom FX spread basis-point allocation",
    ],
    cta: "Open Demo Console",
    href: "/dashboard",
    highlight: true,
  },
  {
    name: "Enterprise Operations",
    price: "Custom",
    period: "dedicated deployment",
    badge: "Zero-Trust Control",
    description: "Multi-replica Kubernetes deployment with Helm pre-upgrade migration Jobs, HPA autoscaling, and observability.",
    features: [
      "Dedicated Ed25519 signing keys & mTLS CA rotation",
      "Internal reviewer risk & audit console (:9083)",
      "OpenTelemetry + Jaeger + Prometheus SLO dashboards",
      "Helm + Kind / Kubernetes network policy isolation",
    ],
    cta: "Contact Architecture Team",
    href: "/contact",
    highlight: false,
  },
];

export default function PricingPage() {
  return (
    <div className="mx-auto max-w-7xl px-4 py-16 sm:px-6 lg:px-8">
      <div className="mx-auto max-w-2xl text-center space-y-3">
        <Badge variant="default">TRANSPARENT INFRASTRUCTURE PLANS</Badge>
        <h1 className="text-4xl font-semibold tracking-tight text-[#F5F7FF]">
          Deploy locally for free. Scale on Neon &amp; Kubernetes.
        </h1>
        <p className="text-sm text-[#9AA8C4]">
          Sample commercial packaging illustrating Paynest deployment models — the underlying Payments codebase is MIT-licensed.
        </p>
      </div>

      <div className="mt-12 grid gap-6 lg:grid-cols-3">
        {TIERS.map((tier) => (
          <Card
            key={tier.name}
            className={
              tier.highlight
                ? "border-[#4F8CFF]/50 bg-gradient-to-b from-[#17223B] to-[#111A30] shadow-[0_20px_60px_-24px_rgba(79,140,255,0.45)]"
                : ""
            }
          >
            <CardContent className="flex h-full flex-col justify-between p-7">
              <div>
                <div className="flex items-center justify-between gap-2">
                  <h2 className="text-lg font-semibold text-[#F5F7FF]">{tier.name}</h2>
                  <Badge variant={tier.highlight ? "cyan" : "outline"}>{tier.badge}</Badge>
                </div>
                <div className="mt-4 flex items-baseline gap-2">
                  <span className="text-3xl font-semibold text-[#F5F7FF]">{tier.price}</span>
                  <span className="text-xs text-[#9AA8C4]">/ {tier.period}</span>
                </div>
                <p className="mt-3 text-xs leading-relaxed text-[#9AA8C4]">{tier.description}</p>
                <ul className="mt-6 space-y-2.5 border-t border-slate-400/15 pt-5">
                  {tier.features.map((f) => (
                    <li key={f} className="flex items-start gap-2 text-xs text-[#E2E8F8]">
                      <CheckCircle2 className="mt-0.5 h-3.5 w-3.5 shrink-0 text-[#35D6A0]" />
                      <span>{f}</span>
                    </li>
                  ))}
                </ul>
              </div>
              <Button
                asChild
                variant={tier.highlight ? "default" : "secondary"}
                className="mt-8 w-full"
              >
                <Link href={tier.href}>{tier.cta}</Link>
              </Button>
            </CardContent>
          </Card>
        ))}
      </div>
    </div>
  );
}
