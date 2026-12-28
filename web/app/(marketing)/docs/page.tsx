import Link from "next/link";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";

const ENDPOINTS = [
  { method: "POST", path: "/v1/auth/register", auth: "Public (IP limited)", summary: "Register account and hash password with Argon2id" },
  { method: "POST", path: "/v1/auth/login", auth: "Public (IP limited)", summary: "Issue short-lived Ed25519 access JWT & rotating refresh token" },
  { method: "POST", path: "/v1/wallets", auth: "Bearer JWT", summary: "Open currency wallet (USD, EUR, GBP, JPY, KWD)" },
  { method: "POST", path: "/v1/wallets/{id}/deposits", auth: "Bearer + Idempotency-Key", summary: "Idempotent double-entry deposit into wallet" },
  { method: "GET", path: "/v1/wallets/{id}/statement.csv", auth: "Bearer JWT", summary: "Stream CSV ledger statement across UTC date window" },
  { method: "POST", path: "/v1/transfers", auth: "Bearer + Idempotency-Key", summary: "Create asynchronous saga transfer (202 Accepted)" },
  { method: "POST", path: "/v1/fx/quotes", auth: "Bearer JWT", summary: "Price conversion quote with fixed decimal rate & expiry" },
  { method: "POST", path: "/v1/assets", auth: "Bearer JWT (multipart)", summary: "Upload private payment asset (<=5 MiB) to Neon Object Storage" },
  { method: "POST", path: "/v1/webhooks/endpoints", auth: "Bearer JWT", summary: "Register outbound endpoint and receive one-time whsec_ secret" },
];

export default function DocsPage() {
  return (
    <div className="mx-auto max-w-6xl space-y-10 px-4 py-16 sm:px-6 lg:px-8">
      <div className="flex flex-col justify-between gap-4 sm:flex-row sm:items-end">
        <div className="space-y-2">
          <Badge variant="cyan">DOCUMENTATION</Badge>
          <h1 className="text-4xl font-semibold tracking-tight text-[#F5F7FF]">
            Paynest &amp; Go Gateway API Guide
          </h1>
          <p className="text-sm text-[#9AA8C4]">
            Verified REST endpoints served by the Go Gateway at <code className="font-mono text-[#43D9F5]">http://localhost:8080</code>.
          </p>
        </div>
        <Button asChild>
          <Link href="/developers">Open Interactive Developer Portal</Link>
        </Button>
      </div>

      <Card id="authentication" className="scroll-mt-24">
        <CardContent className="space-y-3 p-6">
          <h2 className="text-lg font-semibold text-[#F5F7FF]">Frontend BFF Authentication Flow</h2>
          <p className="text-xs leading-relaxed text-[#9AA8C4]">
            In <code className="font-mono text-[#43D9F5]">NEXT_PUBLIC_DATA_MODE=api</code>, the Paynest frontend proxies requests through server-side Next.js routes (<code className="font-mono">/api/auth/*</code> and <code className="font-mono">/api/gateway/*</code>). Access and refresh tokens remain exclusively in <code className="font-mono">HttpOnly</code> cookies and are never persisted to <code className="font-mono">localStorage</code>.
          </p>
        </CardContent>
      </Card>

      <div className="overflow-x-auto rounded-2xl border border-slate-400/15 bg-[#0C1224]">
        <table className="w-full min-w-[640px] text-left text-xs">
          <thead className="border-b border-slate-400/15 bg-[#111A30] text-[#9AA8C4]">
            <tr>
              <th className="px-4 py-3">Method</th>
              <th className="px-4 py-3">Path</th>
              <th className="px-4 py-3">Authorization</th>
              <th className="px-4 py-3">Behavior</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-slate-400/10">
            {ENDPOINTS.map((e) => (
              <tr key={`${e.method}-${e.path}`}>
                <td className="px-4 py-3 font-mono font-semibold text-[#43D9F5]">{e.method}</td>
                <td className="px-4 py-3 font-mono text-[#F5F7FF]">{e.path}</td>
                <td className="px-4 py-3 text-[#9AA8C4]">{e.auth}</td>
                <td className="px-4 py-3 text-[#E2E8F8]">{e.summary}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
}
