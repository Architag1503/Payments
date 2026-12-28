import { Badge } from "@/components/ui/badge";
import { Card, CardContent } from "@/components/ui/card";
import { KeyRound, Lock, ShieldCheck, Webhook } from "lucide-react";

const CONTROLS = [
  {
    icon: KeyRound,
    title: "EdDSA (Ed25519) JWT & Argon2id Credentials",
    detail: "Auth signs short-lived JWTs with Ed25519 private keys, verifies tokens across microservices via public key, hashes passwords with Argon2id, and revokes token families on refresh-token reuse.",
  },
  {
    icon: Lock,
    title: "Mutual TLS & Database Least Privilege",
    detail: "Internal HTTP and gRPC endpoints require mTLS client certificates checked by SAN allowlists. PostgreSQL runtime roles (<svc>_app) cannot run DDL or alter append-only ledger/audit rows.",
  },
  {
    icon: ShieldCheck,
    title: "Private Object Storage & Zero Secret Exposure",
    detail: "Payment receipts and dispute files live in a private Neon S3 bucket accessed server-side with path-style SigV4, MIME/magic-byte verification, and short-lived presigned URLs. No DB or S3 secrets reach browser JS.",
  },
  {
    icon: Webhook,
    title: "Standard Webhooks & SSRF Protection",
    detail: "Outbound webhooks sign id.timestamp.body using HMAC-SHA256 (whsec_ secret returned once at creation) and reject private/link-local IP metadata targets in production mode.",
  },
];

export default function SecurityPage() {
  return (
    <div className="mx-auto max-w-6xl space-y-10 px-4 py-16 sm:px-6 lg:px-8">
      <div className="max-w-3xl space-y-3">
        <Badge variant="success">SECURITY ARCHITECTURE</Badge>
        <h1 className="text-4xl font-semibold tracking-tight text-[#F5F7FF]">
          Cryptographic integrity &amp; defense in depth.
        </h1>
        <p className="text-sm leading-relaxed text-[#9AA8C4]">
          All controls listed below reflect actual implementations verified in the Go repository.
          Paynest avoids claiming external compliance certifications (such as PCI DSS) unless audited.
        </p>
      </div>

      <div className="grid gap-6 md:grid-cols-2">
        {CONTROLS.map((c) => (
          <Card key={c.title}>
            <CardContent className="p-6">
              <div className="mb-3 flex h-10 w-10 items-center justify-center rounded-xl border border-[#35D6A0]/30 bg-[#35D6A0]/10 text-[#35D6A0]">
                <c.icon className="h-5 w-5" />
              </div>
              <h2 className="text-lg font-semibold text-[#F5F7FF]">{c.title}</h2>
              <p className="mt-2 text-xs leading-relaxed text-[#9AA8C4]">{c.detail}</p>
            </CardContent>
          </Card>
        ))}
      </div>
    </div>
  );
}
