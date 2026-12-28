import Link from "next/link";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";

const PRINCIPLES = [
  {
    num: "01",
    title: "Invariant-First Engineering",
    body: "Financial balances derive strictly from double-entry postings checked at PostgreSQL commit—never cached counters pretending to balance.",
  },
  {
    num: "02",
    title: "Calm Operational Clarity",
    body: "Every workflow—whether a paused risk hold, an expired quote, or a failed webhook delivery—exposes explicit state rather than ambiguous spinners.",
  },
  {
    num: "03",
    title: "Transparent Capabilities",
    body: "We distinguish verified backend microservices cleanly from demonstration data and upcoming product extensions.",
  },
];

export default function AboutPage() {
  return (
    <div className="mx-auto max-w-6xl space-y-14 px-4 py-16 sm:px-6 lg:px-8 lg:py-20">
      <div className="max-w-3xl space-y-4">
        <Badge variant="outline" className="font-mono">ABOUT PAYNEST</Badge>
        <h1 className="text-4xl font-semibold tracking-[-0.03em] text-[var(--pn-text)] sm:text-5xl">
          Financial technology should make complexity feel simple. Paynest is built around that belief.
        </h1>
        <p className="text-sm leading-relaxed text-[var(--pn-text-secondary)] sm:text-base">
          Modern payment operations span custody ledgers, asynchronous transfer sagas, velocity fraud
          screening, cross-currency precision, and encrypted evidence storage. Paynest unifies those Go
          microservices behind one serene command experience.
        </p>
      </div>

      <div className="grid gap-px border border-[var(--pn-border)] bg-[var(--pn-border)] md:grid-cols-3">
        {PRINCIPLES.map((item) => (
          <Card key={item.num} className="rounded-none border-0 bg-[var(--pn-bg)] shadow-none">
            <CardContent className="p-7 space-y-3">
              <span className="font-mono text-xs text-[var(--pn-cyan)]">{item.num}</span>
              <h2 className="text-base font-semibold text-[var(--pn-text)]">{item.title}</h2>
              <p className="text-xs leading-relaxed text-[var(--pn-text-secondary)]">{item.body}</p>
            </CardContent>
          </Card>
        ))}
      </div>

      <div className="rounded-2xl border border-[var(--pn-border-strong)] bg-[var(--pn-surface)] p-8">
        <div className="grid gap-6 md:grid-cols-2 md:items-center">
          <div className="space-y-2">
            <h2 className="text-xl font-semibold text-[var(--pn-text)]">Explore the full codebase &amp; workspace</h2>
            <p className="text-xs leading-relaxed text-[var(--pn-text-secondary)]">
              Launch the interactive Command Center or inspect how six isolated Go services coordinate
              PostgreSQL, Neon Object Storage, NATS JetStream, and BFF Next.js APIs.
            </p>
          </div>
          <div className="flex flex-wrap gap-3 md:justify-end">
            <Button asChild variant="white">
              <Link href="/dashboard">Open Command Center</Link>
            </Button>
            <Button asChild variant="secondary">
              <Link href="/security">Security Architecture</Link>
            </Button>
          </div>
        </div>
      </div>
    </div>
  );
}
