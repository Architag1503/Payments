"use client";

import { useState } from "react";
import { SEED_ROUTING_RULES } from "@/mocks";
import { PageHeader } from "@/components/dashboard/PageHeader";
import { FeatureComingSoon } from "@/components/dashboard/StateCards";
import { PageFade } from "@/components/motion/MotionPrimitives";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { toast } from "sonner";

export default function RoutingPage() {
  const [rules, setRules] = useState(SEED_ROUTING_RULES);

  return (
    <PageFade>
      <PageHeader
        title="Smart Payment & Risk Routing"
        description="Configure corridor priorities, velocity safeguards, and fallback handling across internal sagas."
        breadcrumbs={[{ label: "Paynest", href: "/dashboard" }, { label: "Smart Routing" }]}
        badgeLabel="DEMO DATA"
        forceDemo
      />

      <FeatureComingSoon
        moduleName="External PSP Routing"
        backendStatus="Internal Saga Corridors Only"
        notes="Paynest mirrors the backend's deterministic transfer risk/FX routing rules without fabricating unimplemented external processor integrations."
      />

      <div className="grid gap-4">
        {rules.map((r) => (
          <Card key={r.id}>
            <CardContent className="flex flex-col justify-between gap-4 p-5 sm:flex-row sm:items-center">
              <div className="space-y-1.5">
                <div className="flex flex-wrap items-center gap-2">
                  <Badge variant="cyan" className="font-mono">Priority #{r.priority}</Badge>
                  <h3 className="text-base font-semibold text-[#F5F7FF]">{r.name}</h3>
                </div>
                <p className="font-mono text-xs text-[#43D9F5]">{r.condition}</p>
                <p className="text-xs text-[#9AA8C4]">
                  Primary: {r.primary} • Fallback: {r.fallback}
                </p>
              </div>
              <div className="flex items-center gap-3">
                <Badge variant={r.enabled ? "success" : "outline"}>{r.enabled ? "Enabled" : "Disabled"}</Badge>
                <Button
                  type="button"
                  size="sm"
                  variant="secondary"
                  onClick={() => {
                    setRules((prev) => prev.map((x) => (x.id === r.id ? { ...x, enabled: !x.enabled } : x)));
                    toast.success("Updated demo routing toggle");
                  }}
                >
                  Toggle Rule
                </Button>
              </div>
            </CardContent>
          </Card>
        ))}
      </div>
    </PageFade>
  );
}
