"use client";

import Link from "next/link";
import { useMemo, useState } from "react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { CopyButton } from "@/components/dashboard/ActionButtons";
import { ArrowLeft, ArrowRight, Search } from "lucide-react";

interface DocSection {
  id: string;
  group: string;
  title: string;
  summary: string;
  codeTitle: string;
  code: string;
  details: string[];
}

const DOC_SECTIONS: DocSection[] = [
  {
    id: "overview",
    group: "Getting Started",
    title: "Gateway Overview & Architecture",
    summary:
      "Every browser or partner call enters through the stateless Go Gateway (:8080), which validates JWTs, rate limits, and idempotency keys before forwarding via mTLS gRPC.",
    codeTitle: "Health & Service Environment",
    code: `# .env.local (Frontend)
NEXT_PUBLIC_APP_URL=http://localhost:3000
API_BASE_URL=http://localhost:8080
NEXT_PUBLIC_DATA_MODE=api`,
    details: [
      "Zero direct PostgreSQL or Neon credentials ever live in web/.",
      "Browser mutations invoke Next.js BFF routes (/api/gateway/*) to avoid CORS preflight limits on DELETE.",
    ],
  },
  {
    id: "authentication",
    group: "Getting Started",
    title: "Ed25519 JWT & BFF Cookie Auth",
    summary:
      "Auth issues 15-minute Ed25519 access JWTs and rotating refresh tokens. Next.js /api/auth/* stores tokens exclusively in HttpOnly cookies.",
    codeTitle: "POST /v1/auth/login",
    code: `curl -X POST http://localhost:8080/v1/auth/login \\
  -H "Content-Type: application/json" \\
  -d '{"email":"alice@company.example","password":"<PASSWORD>"}'`,
    details: [
      "Token family reuse detection automatically revokes compromised refresh chains.",
      "Credentials are hashed server-side using Argon2id.",
    ],
  },
  {
    id: "wallets",
    group: "Core APIs",
    title: "Wallets, Deposits & CSV Statements",
    summary:
      "Create custody accounts in supported currencies (USD, EUR, GBP, JPY, KWD) and derive live balances cleanly from double-entry ledger rows.",
    codeTitle: "POST /v1/wallets/{id}/deposits",
    code: `curl -X POST http://localhost:8080/v1/wallets/<WALLET_ID>/deposits \\
  -H "Authorization: Bearer <TOKEN>" \\
  -H "Idempotency-Key: 0195f200-0001-7000-8000-000000000009" \\
  -d '{"amount": 25000, "currency": "USD"}'`,
    details: [
      "Amounts are always positive int64 minor units (cents, yen, fils).",
      "Export CSV ledger history via GET /v1/wallets/{id}/statement.csv.",
    ],
  },
  {
    id: "transfers",
    group: "Core APIs",
    title: "Idempotent Saga Transfers",
    summary:
      "POST /v1/transfers returns 202 Accepted cleanly as the saga isolates wallet holds, screens velocity limits, and commits or compensates asynchronously.",
    codeTitle: "GET /v1/transfers/{id}",
    code: `curl http://localhost:8080/v1/transfers/<TRANSFER_ID> \\
  -H "Authorization: Bearer <TOKEN>"`,
    details: [
      "States: pending, in_review, funds_held, completed, compensating, failed, reversed.",
      "Reviewer manual approvals execute on internal mTLS ports (:9083), not public HTTP.",
    ],
  },
  {
    id: "fx",
    group: "Core APIs",
    title: "Multi-Currency FX Quotes & Conversions",
    summary:
      "Price short-lived fixed-point conversion quotes and execute idempotent captures across backed corridors.",
    codeTitle: "POST /v1/fx/quotes",
    code: `curl -X POST http://localhost:8080/v1/fx/quotes \\
  -H "Authorization: Bearer <TOKEN>" \\
  -d '{"from":"USD","to":"EUR","sell_amount":10000}'`,
    details: [
      "Quote locking guarantees rate immutability during the active TTL.",
      "Ten-billionths decimal precision avoids IEEE-754 float distortion.",
    ],
  },
  {
    id: "webhooks",
    group: "Events & Storage",
    title: "Signed Outbound Webhooks",
    summary:
      "Register HTTP(S) destinations to receive transfer.completed.v1, transfer.failed.v1, and transfer.review_required.v1 deliveries with HMAC-SHA256 signatures.",
    codeTitle: "Standard Webhooks Verification",
    code: `const signatureInput = \`\${webhookId}.\${webhookTimestamp}.\${rawBody}\`;`,
    details: [
      "One-time whsec_ signing secret is shown only at endpoint registration.",
      "Dead-letter and failed attempts can be replayed via POST /v1/webhooks/deliveries/{id}/replay.",
    ],
  },
  {
    id: "assets",
    group: "Events & Storage",
    title: "Private Object Storage (/v1/assets)",
    summary:
      "Upload dispute evidence, KYB files, invoices, and receipts privately through Go Wallet into Neon Object Storage (`payment-assets`).",
    codeTitle: "GET /v1/assets/{id}/url",
    code: `curl http://localhost:8080/v1/assets/<ASSET_ID>/url \\
  -H "Authorization: Bearer <TOKEN>"`,
    details: [
      "Files are never publicly readable; backend enforces MIME/size checks and issues short-lived signed URLs.",
    ],
  },
];

export default function DocsPage() {
  const [query, setQuery] = useState("");
  const [activeId, setActiveId] = useState("overview");

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return DOC_SECTIONS;
    return DOC_SECTIONS.filter(
      (s) =>
        s.title.toLowerCase().includes(q) ||
        s.summary.toLowerCase().includes(q) ||
        s.group.toLowerCase().includes(q),
    );
  }, [query]);

  const currentIdx = Math.max(0, DOC_SECTIONS.findIndex((s) => s.id === activeId));
  const current = DOC_SECTIONS[currentIdx] ?? DOC_SECTIONS[0];
  const prevDoc = currentIdx > 0 ? DOC_SECTIONS[currentIdx - 1] : null;
  const nextDoc = currentIdx < DOC_SECTIONS.length - 1 ? DOC_SECTIONS[currentIdx + 1] : null;

  return (
    <div className="mx-auto max-w-7xl px-4 py-12 sm:px-6 lg:px-8">
      <div className="grid gap-8 lg:grid-cols-12">
        {/* Left Navigation Tree (Payload / Ghost inspired) */}
        <aside className="space-y-4 lg:col-span-3">
          <div className="flex items-center justify-between">
            <Badge variant="cyan" className="font-mono">DOCS v1</Badge>
            <span className="font-mono text-[11px] text-[var(--pn-text-muted)]">Gateway :8080</span>
          </div>

          <div className="relative">
            <Search className="pointer-events-none absolute left-3 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-[var(--pn-text-muted)]" />
            <Input
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder="Search endpoints…"
              aria-label="Search documentation"
              className="pl-8 text-xs"
            />
          </div>

          <nav aria-label="Documentation sections" className="space-y-4">
            {["Getting Started", "Core APIs", "Events & Storage"].map((grp) => {
              const items = filtered.filter((s) => s.group === grp);
              if (items.length === 0) return null;
              return (
                <div key={grp} className="space-y-1">
                  <p className="px-2 font-mono text-[10px] font-semibold uppercase tracking-[0.12em] text-[var(--pn-text-muted)]">
                    {grp}
                  </p>
                  {items.map((item) => (
                    <button
                      key={item.id}
                      type="button"
                      onClick={() => setActiveId(item.id)}
                      className={`w-full rounded-lg px-2.5 py-2 text-left text-xs transition-colors cursor-pointer ${
                        activeId === item.id
                          ? "bg-[var(--pn-surface-elevated)] font-semibold text-[var(--pn-text)]"
                          : "text-[var(--pn-text-secondary)] hover:bg-white/[0.04] hover:text-[var(--pn-text)]"
                      }`}
                    >
                      {item.title}
                    </button>
                  ))}
                </div>
              );
            })}
          </nav>
        </aside>

        {/* Main Reading Pane */}
        <article className="space-y-8 border-t border-[var(--pn-border)] pt-6 lg:col-span-7 lg:border-l lg:border-t-0 lg:pl-8 lg:pt-0">
          <div className="space-y-3 border-b border-[var(--pn-border)] pb-6">
            <p className="font-mono text-[11px] uppercase tracking-[0.12em] text-[var(--pn-cyan)]">
              {current.group}
            </p>
            <h1 className="text-3xl font-semibold tracking-[-0.025em] text-[var(--pn-text)]">
              {current.title}
            </h1>
            <p className="text-sm leading-relaxed text-[var(--pn-text-secondary)]">{current.summary}</p>
          </div>

          <div className="overflow-hidden rounded-xl border border-[var(--pn-border-strong)] bg-[var(--pn-bg-secondary)]">
            <div className="flex items-center justify-between border-b border-[var(--pn-border)] px-4 py-2.5">
              <span className="font-mono text-xs text-[var(--pn-text-secondary)]">{current.codeTitle}</span>
              <CopyButton value={current.code} label="Copy" />
            </div>
            <pre className="overflow-x-auto p-4 font-mono text-xs leading-relaxed text-[#E2E8F8]">
              <code>{current.code}</code>
            </pre>
          </div>

          <div className="space-y-2.5">
            <h2 className="text-sm font-semibold text-[var(--pn-text)]">Implementation Guarantees</h2>
            <ul className="space-y-2 rounded-xl border border-[var(--pn-border)] bg-[var(--pn-surface)] p-4 text-xs text-[var(--pn-text-secondary)]">
              {current.details.map((d) => (
                <li key={d} className="leading-relaxed">• {d}</li>
              ))}
            </ul>
          </div>

          {/* Prev / Next Navigation */}
          <div className="flex flex-wrap items-center justify-between gap-3 border-t border-[var(--pn-border)] pt-6">
            {prevDoc ? (
              <Button type="button" variant="secondary" size="sm" onClick={() => setActiveId(prevDoc.id)}>
                <ArrowLeft className="h-3.5 w-3.5" /> {prevDoc.title}
              </Button>
            ) : <span />}
            {nextDoc ? (
              <Button type="button" variant="secondary" size="sm" onClick={() => setActiveId(nextDoc.id)}>
                {nextDoc.title} <ArrowRight className="h-3.5 w-3.5" />
              </Button>
            ) : (
              <Button asChild size="sm">
                <Link href="/dashboard/developers">Open Developer Console</Link>
              </Button>
            )}
          </div>
        </article>

        {/* Right Table of Contents Rail */}
        <aside className="hidden space-y-4 lg:col-span-2 lg:block">
          <p className="font-mono text-[10px] font-semibold uppercase tracking-[0.12em] text-[var(--pn-text-muted)]">
            On this page
          </p>
          <ul className="space-y-2 border-l border-[var(--pn-border)] pl-3 text-xs text-[var(--pn-text-secondary)]">
            <li><span className="text-[var(--pn-text)]">Contract overview</span></li>
            <li><span>Example payload</span></li>
            <li><span>Guarantees</span></li>
          </ul>
          <div className="pt-4">
            <Button asChild size="sm" variant="outline" className="w-full">
              <Link href="/developers">API Intro</Link>
            </Button>
          </div>
        </aside>
      </div>
    </div>
  );
}
