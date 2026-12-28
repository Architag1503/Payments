import Link from "next/link";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";

export default function AboutPage() {
  return (
    <div className="mx-auto max-w-5xl space-y-10 px-4 py-16 sm:px-6 lg:px-8">
      <div className="space-y-3">
        <Badge variant="secondary">ABOUT PAYNEST</Badge>
        <h1 className="text-4xl font-semibold tracking-tight text-[#F5F7FF]">
          Engineering correctness before growth tricks.
        </h1>
        <p className="text-base leading-relaxed text-[#9AA8C4]">
          Paynest is the command interface for the Go Distributed Payments Platform — combining strict
          PostgreSQL financial invariants, saga compensation, and crisp Next.js workflows into one unified product experience.
        </p>
      </div>

      <div className="grid gap-5 md:grid-cols-3">
        {[
          { title: "Double-Entry Invariant", body: "Every transaction checks sum(debit - credit) = 0 at COMMIT via PostgreSQL constraint triggers." },
          { title: "Isolated Services", body: "Six independent Go services communicate via mTLS gRPC and NATS JetStream transactional outbox events." },
          { title: "Honest Observability", body: "Balances, pending holds, and simulated preview modules are clearly labeled — never misrepresented." },
        ].map((item) => (
          <Card key={item.title}>
            <CardContent className="p-6">
              <h2 className="text-base font-semibold text-[#F5F7FF]">{item.title}</h2>
              <p className="mt-2 text-xs leading-relaxed text-[#9AA8C4]">{item.body}</p>
            </CardContent>
          </Card>
        ))}
      </div>

      <div className="flex gap-3">
        <Button asChild>
          <Link href="/dashboard">Explore Console</Link>
        </Button>
        <Button asChild variant="secondary">
          <Link href="/security">Inspect Security Architecture</Link>
        </Button>
      </div>
    </div>
  );
}
