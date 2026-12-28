import Link from "next/link";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { CopyButton } from "@/components/dashboard/ActionButtons";
import { ArrowRight, CheckCircle2, Code2, Shield, Terminal, Webhook } from "lucide-react";

const QUICKSTART_CURL = `curl -X POST http://localhost:8080/v1/transfers \\
  -H "Authorization: Bearer <ACCESS_TOKEN>" \\
  -H "Idempotency-Key: 0195f400-8d3a-7b12-9e1a-22c4a9d81001" \\
  -H "Content-Type: application/json" \\
  -d '{
    "from": "0195f200-1000-7000-8000-000000000001",
    "to":   "0195f200-5000-7000-8000-000000000005",
    "amount": 1500,
    "currency": "USD"
  }'`;

export default function PublicDevelopersPage() {
  return (
    <div className="mx-auto max-w-7xl space-y-16 px-4 py-16 sm:px-6 lg:px-8 lg:py-20">
      <div className="grid items-start gap-10 lg:grid-cols-12">
        <div className="space-y-5 lg:col-span-6">
          <p className="font-mono text-[11px] uppercase tracking-[0.14em] text-[var(--pn-cyan)]">
            DEVELOPER PLATFORM
          </p>
          <h1 className="text-4xl font-semibold tracking-[-0.03em] text-[var(--pn-text)] sm:text-5xl">
            Build financial experiences without unnecessary complexity.
          </h1>
          <p className="text-sm leading-relaxed text-[var(--pn-text-secondary)] sm:text-base">
            Integrate cleanly with the Go API Gateway (`http://localhost:8080`) using deterministic REST
            contracts, `Idempotency-Key` safety headers, and cryptographic HMAC-SHA256 webhooks.
          </p>
          <div className="flex flex-wrap gap-3 pt-1">
            <Button asChild variant="white">
              <Link href="/docs">
                Read API Documentation <ArrowRight className="h-4 w-4" />
              </Link>
            </Button>
            <Button asChild variant="secondary">
              <Link href="/dashboard/developers">Open Developer Console</Link>
            </Button>
          </div>
          <div className="rounded-xl border border-[var(--pn-border)] bg-[var(--pn-bg-secondary)] p-4 text-xs text-[var(--pn-text-secondary)]">
            <span className="font-semibold text-[var(--pn-text)]">SDK Status:</span> Backend services expose clean
            REST and gRPC protobuf contracts alongside the typed Next.js repository client inside{" "}
            <code className="font-mono text-[var(--pn-cyan)]">web/lib/api/client.ts</code>. Standalone external npm/Go SDK packages are not currently published separately.
          </div>
        </div>

        <div className="lg:col-span-6">
          <div className="overflow-hidden rounded-2xl border border-[var(--pn-border-strong)] bg-[var(--pn-bg-secondary)] shadow-[var(--pn-shadow-overlay)]">
            <div className="flex items-center justify-between border-b border-[var(--pn-border)] px-4 py-3">
              <div className="flex items-center gap-2 font-mono text-xs text-[var(--pn-text-secondary)]">
                <Terminal className="h-3.5 w-3.5 text-[var(--pn-cyan)]" />
                gateway-transfer-example.sh
              </div>
              <CopyButton value={QUICKSTART_CURL} label="Copy request" />
            </div>
            <pre className="overflow-x-auto p-5 font-mono text-xs leading-relaxed text-[#E2E8F8]">
              <code>{QUICKSTART_CURL}</code>
            </pre>
          </div>
        </div>
      </div>

      {/* Integration Steps */}
      <div className="grid gap-4 md:grid-cols-3">
        {[
          {
            step: "01",
            icon: Shield,
            title: "Authenticate via Ed25519 JWT",
            body: "Call POST /v1/auth/login (or /api/auth/login BFF route) to issue a 15-minute Ed25519 Bearer token backed by rotating refresh cookies.",
          },
          {
            step: "02",
            icon: Code2,
            title: "Supply Idempotency Keys",
            body: "Include UUID Idempotency-Key headers on deposits, transfers, and FX conversions; identical payloads replay safely with Idempotent-Replayed headers.",
          },
          {
            step: "03",
            icon: Webhook,
            title: "Verify Signed Webhooks",
            body: "Subscribe to transfer.completed.v1, transfer.failed.v1, and transfer.review_required.v1 using constant-time HMAC-SHA256 verification.",
          },
        ].map((item) => (
          <Card key={item.step}>
            <CardContent className="p-6 space-y-3">
              <div className="flex items-center justify-between">
                <span className="font-mono text-xs font-semibold text-[var(--pn-cyan)]">STEP {item.step}</span>
                <item.icon className="h-4 w-4 text-[var(--pn-primary)]" />
              </div>
              <h2 className="text-base font-semibold text-[var(--pn-text)]">{item.title}</h2>
              <p className="text-xs leading-relaxed text-[var(--pn-text-secondary)]">{item.body}</p>
            </CardContent>
          </Card>
        ))}
      </div>

      <Card className="border-[var(--pn-border-strong)] bg-[var(--pn-surface)]">
        <CardContent className="flex flex-col justify-between gap-4 p-7 sm:flex-row sm:items-center">
          <div className="space-y-1">
            <div className="flex items-center gap-2">
              <Badge variant="success">Live Endpoints Verified</Badge>
              <Badge variant="outline">HTTP :8080</Badge>
            </div>
            <h3 className="text-lg font-semibold text-[var(--pn-text)]">Inspect Webhook Deliveries &amp; Gateway Logs</h3>
            <p className="text-xs text-[var(--pn-text-secondary)]">
              Register test endpoints, preview webhook event payloads, and inspect retry attempts inside the console.
            </p>
          </div>
          <div className="flex gap-2.5">
            <Button asChild variant="secondary">
              <Link href="/dashboard/developers/webhooks">Open Webhooks</Link>
            </Button>
            <Button asChild>
              <Link href="/dashboard/developers/events">
                View Events <CheckCircle2 className="h-4 w-4" />
              </Link>
            </Button>
          </div>
        </CardContent>
      </Card>
    </div>
  );
}
