import Link from "next/link";
import { PageHeader } from "@/components/dashboard/PageHeader";
import { CopyButton } from "@/components/dashboard/ActionButtons";
import { FeatureComingSoon } from "@/components/dashboard/StateCards";
import { PageFade } from "@/components/motion/MotionPrimitives";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { ArrowRight, KeyRound, Radio, Webhook } from "lucide-react";

const ERROR_CODES = [
  { status: 401, code: "unauthenticated", cause: "Missing, expired, or invalid Ed25519 Bearer JWT" },
  { status: 403, code: "forbidden", cause: "Caller lacks route/role authorization" },
  { status: 404, code: "not_found", cause: "Resource missing or owned by another user" },
  { status: 409, code: "conflict", cause: "Idempotency key reused with mismatched payload or stale state" },
  { status: 422, code: "invalid_input / quote_expired / insufficient_funds", cause: "Validation errors mapped with fields map or business rule code" },
  { status: 429, code: "rate_limited", cause: "Gateway Redis token-bucket IP/user limit exceeded" },
];

export default function DashboardDevelopersPage() {
  const sampleCreateWallet = `curl -X POST http://localhost:8080/v1/wallets \\
  -H "Authorization: Bearer <ACCESS_TOKEN>" \\
  -H "Content-Type: application/json" \\
  -d '{"currency": "USD"}'`;

  return (
    <PageFade>
      <PageHeader
        title="Developer Platform & API Hub"
        description="Official Gateway endpoint contracts, idempotency semantics, webhook management, and event inspection."
        breadcrumbs={[{ label: "Paynest", href: "/dashboard" }, { label: "Developers" }]}
        actions={
          <Button asChild size="sm" variant="secondary">
            <Link href="/dashboard/developers/webhooks">Manage Webhooks</Link>
          </Button>
        }
      />

      <div className="mb-6 grid gap-4 md:grid-cols-3">
        {[
          {
            href: "/dashboard/developers/api-keys",
            icon: KeyRound,
            title: "API Keys & Tokens",
            desc: "Ed25519 JWT token rules & key management preview.",
          },
          {
            href: "/dashboard/developers/webhooks",
            icon: Webhook,
            title: "Webhook Endpoints",
            desc: "Register HTTP(S) destinations & verify HMAC secrets.",
          },
          {
            href: "/dashboard/developers/events",
            icon: Radio,
            title: "Event Stream",
            desc: "Inspect outbound event payloads & trigger delivery replays.",
          },
        ].map((card) => (
          <Link key={card.href} href={card.href} className="group block">
            <Card className="h-full transition-colors group-hover:border-[var(--pn-border-strong)] group-hover:bg-[var(--pn-surface-elevated)]/60">
              <CardContent className="flex h-full flex-col justify-between p-5">
                <div className="space-y-2">
                  <card.icon className="h-4.5 w-4.5 text-[var(--pn-cyan)]" />
                  <h2 className="text-sm font-semibold text-[var(--pn-text)]">{card.title}</h2>
                  <p className="text-xs text-[var(--pn-text-secondary)]">{card.desc}</p>
                </div>
                <span className="mt-4 inline-flex items-center gap-1 text-xs font-medium text-[var(--pn-cyan)]">
                  Open <ArrowRight className="h-3.5 w-3.5" />
                </span>
              </CardContent>
            </Card>
          </Link>
        ))}
      </div>

      <FeatureComingSoon
        moduleName="Static API Keys vs. Short-Lived JWT Auth"
        backendStatus="Ed25519 JWT Active / Keys Preview"
        notes="Production gateway auth runs on short-lived Ed25519 Bearer JWTs via /v1/auth/login and BFF HttpOnly cookies. Dedicated static API keys remain preview-only until added to Go Auth."
      />

      <div className="grid gap-6 lg:grid-cols-12">
        <Card className="lg:col-span-6">
          <CardHeader>
            <div className="flex items-center justify-between">
              <CardTitle>Gateway Quickstart</CardTitle>
              <CopyButton value={sampleCreateWallet} label="Copy curl" />
            </div>
            <CardDescription>Gateway base URL: http://localhost:8080</CardDescription>
          </CardHeader>
          <CardContent className="space-y-4">
            <pre className="overflow-x-auto rounded-lg border border-[var(--pn-border)] bg-[var(--pn-bg)] p-4 font-mono text-xs text-[var(--pn-text)]">
              <code>{sampleCreateWallet}</code>
            </pre>
            <div className="space-y-1.5 text-xs text-[var(--pn-text-secondary)]">
              <p>• Include <code className="font-mono text-[var(--pn-cyan)]">Idempotency-Key</code> (UUID) on all deposits, transfers, and FX conversions.</p>
              <p>• Safe retries replay exact response bytes and set <code className="font-mono text-[var(--pn-cyan)]">Idempotent-Replayed: true</code>.</p>
            </div>
          </CardContent>
        </Card>

        <Card className="lg:col-span-6">
          <CardHeader>
            <CardTitle>Normalized Error Envelope (`httpx.Error`)</CardTitle>
            <CardDescription>Stable machine-readable codes returned by every Go service</CardDescription>
          </CardHeader>
          <CardContent className="divide-y divide-[var(--pn-border-subtle)]">
            {ERROR_CODES.map((e) => (
              <div key={e.code} className="py-2.5 text-xs">
                <div className="flex items-center gap-2">
                  <Badge variant="outline" className="font-mono">{e.status}</Badge>
                  <span className="font-mono text-[var(--pn-cyan)]">{e.code}</span>
                </div>
                <p className="mt-1 text-[var(--pn-text-secondary)]">{e.cause}</p>
              </div>
            ))}
          </CardContent>
        </Card>
      </div>
    </PageFade>
  );
}
