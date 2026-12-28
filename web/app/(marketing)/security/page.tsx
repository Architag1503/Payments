import { Badge } from "@/components/ui/badge";
import { Card, CardContent } from "@/components/ui/card";
import { KeyRound, Lock, ShieldCheck, Webhook } from "lucide-react";

const CONTROLS = [
  {
    icon: KeyRound,
    title: "EdDSA (Ed25519) JWT & Argon2id Credentials",
    detail:
      "Auth signs 15-minute access JWTs with Ed25519 private keys, verifies callers across services, hashes secrets with Argon2id, and revokes entire refresh-token families on reuse.",
  },
  {
    icon: Lock,
    title: "Mutual TLS & Database Least Privilege",
    detail:
      "Internal HTTP and gRPC endpoints enforce mTLS client certificates validated against SAN allowlists. Runtime DB roles (<svc>_app) cannot run DDL or alter immutable ledger/audit rows.",
  },
  {
    icon: ShieldCheck,
    title: "Private Object Storage & Zero Frontend Secrets",
    detail:
      "Payment receipts, KYB files, and dispute evidence live inside a private Neon Object Storage bucket accessed server-side with path-style SigV4 and short-lived presigned URLs.",
  },
  {
    icon: Webhook,
    title: "Standard Webhooks & SSRF Protection",
    detail:
      "Outbound deliveries compute HMAC-SHA256 signatures over id.timestamp.body (`whsec_` secret shown once at registration) and reject private/link-local IP destinations.",
  },
];

export default function SecurityPage() {
  return (
    <div className="mx-auto max-w-6xl space-y-12 px-4 py-16 sm:px-6 lg:px-8 lg:py-20">
      <div className="max-w-3xl space-y-3">
        <Badge variant="success" className="font-mono">SECURITY ARCHITECTURE</Badge>
        <h1 className="text-4xl font-semibold tracking-[-0.03em] text-[var(--pn-text)] sm:text-5xl">
          Every financial interaction deserves clarity, control, and accountability.
        </h1>
        <p className="text-sm leading-relaxed text-[var(--pn-text-secondary)] sm:text-base">
          All controls listed here correspond directly to verified code inside the Go microservices and Next.js BFF proxy.
          Paynest avoids claiming external certifications unless formally audited.
        </p>
      </div>

      <div className="grid gap-6 md:grid-cols-2">
        {CONTROLS.map((c) => (
          <Card key={c.title}>
            <CardContent className="p-6 space-y-3">
              <div className="flex h-10 w-10 items-center justify-center rounded-lg border border-[rgba(34,197,139,0.28)] bg-[rgba(34,197,139,0.1)] text-[var(--pn-success)]">
                <c.icon className="h-5 w-5" />
              </div>
              <h2 className="text-base font-semibold text-[var(--pn-text)]">{c.title}</h2>
              <p className="text-xs leading-relaxed text-[var(--pn-text-secondary)]">{c.detail}</p>
            </CardContent>
          </Card>
        ))}
      </div>
    </div>
  );
}
