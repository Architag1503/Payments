"use client";

import { useState } from "react";
import { SEED_SUBSCRIPTIONS } from "@/mocks";
import { PageHeader } from "@/components/dashboard/PageHeader";
import { CurrencyAmount } from "@/components/dashboard/CurrencyAmount";
import { StatusBadge } from "@/components/dashboard/StatusBadge";
import { FeatureComingSoon } from "@/components/dashboard/StateCards";
import { PageFade } from "@/components/motion/MotionPrimitives";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { toast } from "sonner";

export default function SubscriptionsPage() {
  const [subs, setSubs] = useState(SEED_SUBSCRIPTIONS);

  const toggleStatus = (id: string, next: "active" | "paused") => {
    setSubs((prev) => prev.map((s) => (s.id === id ? { ...s, status: next } : s)));
    toast.success(`Demo subscription set to ${next}`);
  };

  return (
    <PageFade>
      <PageHeader
        title="Recurring Subscriptions"
        description="Subscription plans, billing cadences, upcoming collection schedules, and pause/resume lifecycle."
        breadcrumbs={[{ label: "Paynest", href: "/dashboard" }, { label: "Subscriptions" }]}
        badgeLabel="DEMO DATA"
        forceDemo
      />

      <FeatureComingSoon
        moduleName="Subscription Billing Engine"
        backendStatus="Planned Product Module"
        notes="Recurring billing schedules are rendered using deterministic demo data while core ledger, transfer, and FX microservices stabilize."
      />

      <div className="grid gap-4">
        {subs.map((s) => (
          <Card key={s.id}>
            <CardContent className="flex flex-col justify-between gap-4 p-5 sm:flex-row sm:items-center">
              <div className="space-y-1">
                <div className="flex items-center gap-2">
                  <h3 className="text-base font-semibold text-[#F5F7FF]">{s.plan}</h3>
                  <StatusBadge status={s.status} />
                </div>
                <p className="text-xs text-[#9AA8C4]">
                  {s.customer} • {s.billing} billing • Next run {s.nextBilling}
                </p>
              </div>
              <div className="flex items-center gap-3">
                <CurrencyAmount amountMinor={s.amountMinor} currency={s.currency} includeCode className="font-semibold" />
                {s.status === "active" ? (
                  <Button type="button" size="sm" variant="secondary" onClick={() => toggleStatus(s.id, "paused")}>
                    Pause
                  </Button>
                ) : (
                  <Button type="button" size="sm" onClick={() => toggleStatus(s.id, "active")}>
                    Resume
                  </Button>
                )}
              </div>
            </CardContent>
          </Card>
        ))}
      </div>
    </PageFade>
  );
}
