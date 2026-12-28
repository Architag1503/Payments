"use client";

import Link from "next/link";
import { PageHeader } from "@/components/dashboard/PageHeader";
import { CopyButton } from "@/components/dashboard/ActionButtons";
import { FeatureComingSoon } from "@/components/dashboard/StateCards";
import { PageFade } from "@/components/motion/MotionPrimitives";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";

const ERROR_CODES = [
  { status: 401, code: "unauthenticated", cause: "Missing, expired, or invalid Ed25519 Bearer JWT" },
  { status: 403, code: "forbidden", cause: "Caller lacks route/role authorization" },
  { status: 404, code: "not_found", cause: "Resource missing or owned by another user" },
  { status: 409, code: "conflict", cause: "Idempotency key reused with mismatched payload or stale state" },
  { status: 422, code: "invalid_input / quote_expired / insufficient_funds", cause: "Validation errors mapped with `fields` map or business rule code" },
  { status: 429, code: "rate_limited", cause: "Gateway Redis token-bucket IP/user limit exceeded" },
];

export default function DevelopersPage() {
  const sampleCreateWallet = `curl -X POST http://localhost:8080/v1/wallets \\
  -H "Authorization: Bearer <ACCESS_TOKEN>" \\
  -H "Content-Type: application/json" \\
  -d '{"currency": "USD"}'`;

  return (
    <PageFade>
      <PageHeader
        title="Developer Portal & API Reference"
        description="Official Gateway endpoint map, authentication contract, idempotency semantics, and error catalog."
        breadcrumbs={[{ label: "Paynest", href: "/dashboard" }, { label: "Developers" }]}
        actions={
          <Button asChild size="sm" variant="secondary">
            <Link href="/webhooks">Configure Webhooks</Link>
          </Button>
        }
      />

      <FeatureComingSoon
        moduleName="Static API Keys"
        backendStatus="Not Implemented in Auth"
        notes="Authentication uses short-lived Ed25519 Bearer JWTs (/v1/auth/login) rather than static API keys. Obtain user access tokens via BFF auth cookies or direct Gateway calls during local testing."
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
            <pre className="overflow-x-auto rounded-xl border border-slate-400/15 bg-[#070B18] p-4 font-mono text-xs text-[#E2E8F8]">
              <code>{sampleCreateWallet}</code>
            </pre>
            <div className="space-y-1.5 text-xs text-[#9AA8C4]">
              <p>• Include <code className="font-mono text-[#43D9F5]">Idempotency-Key</code> (UUID) on all deposits, transfers, and FX conversions.</p>
              <p>• Safe retries replay exact response bytes and set <code className="font-mono text-[#43D9F5]">Idempotent-Replayed: true</code>.</p>
            </div>
          </CardContent>
        </Card>

        <Card className="lg:col-span-6">
          <CardHeader>
            <CardTitle>Normalized Error Envelope (`httpx.Error`)</CardTitle>
            <CardDescription>Stable machine-readable codes returned by every Go service</CardDescription>
          </CardHeader>
          <CardContent className="divide-y divide-slate-400/10">
            {ERROR_CODES.map((e) => (
              <div key={e.code} className="py-2.5 text-xs">
                <div className="flex items-center gap-2">
                  <Badge variant="outline" className="font-mono">{e.status}</Badge>
                  <span className="font-mono text-[#43D9F5]">{e.code}</span>
                </div>
                <p className="mt-1 text-[#9AA8C4]">{e.cause}</p>
              </div>
            ))}
          </CardContent>
        </Card>
      </div>
    </PageFade>
  );
}
