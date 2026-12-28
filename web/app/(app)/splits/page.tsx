"use client";

import { SEED_SPLITS } from "@/mocks";
import { PageHeader } from "@/components/dashboard/PageHeader";
import { StatusBadge } from "@/components/dashboard/StatusBadge";
import { FeatureComingSoon } from "@/components/dashboard/StateCards";
import { PageFade } from "@/components/motion/MotionPrimitives";
import { Badge } from "@/components/ui/badge";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";

export default function SplitsPage() {
  return (
    <PageFade>
      <PageHeader
        title="Multi-Leg Ledger Splits"
        description="Configure basis-point beneficiary allocations summing cleanly to 10,000 bps (100%)."
        breadcrumbs={[{ label: "Paynest", href: "/dashboard" }, { label: "Splits" }]}
        badgeLabel="DEMO DATA"
        forceDemo
      />

      <FeatureComingSoon
        moduleName="Marketplace Split Rule Configuration"
        backendStatus="Preview UI (Aligned with Wallet Ledger Postings)"
        notes="Go Wallet posts multi-leg entries atomically (such as FX conversion + fee allocation in internal/wallet/fx.go). Configurable marketplace splits use deterministic seed rules here."
      />

      <div className="grid gap-5 md:grid-cols-2">
        {SEED_SPLITS.map((s) => (
          <Card key={s.id}>
            <CardHeader className="flex flex-row items-center justify-between">
              <CardTitle>{s.rule}</CardTitle>
              <StatusBadge status={s.status} />
            </CardHeader>
            <CardContent className="space-y-3 text-xs">
              {s.beneficiaries.map((b) => (
                <div key={b.name} className="space-y-1">
                  <div className="flex justify-between">
                    <span className="text-[#F5F7FF]">{b.name}</span>
                    <Badge variant="outline" className="font-mono">{(b.bps / 100).toFixed(2)}% ({b.bps} bps)</Badge>
                  </div>
                  <div className="h-1.5 w-full overflow-hidden rounded-full bg-white/[0.06]">
                    <div className="h-full bg-gradient-to-r from-[#4F8CFF] to-[#43D9F5]" style={{ width: `${b.bps / 100}%` }} />
                  </div>
                </div>
              ))}
            </CardContent>
          </Card>
        ))}
      </div>
    </PageFade>
  );
}
