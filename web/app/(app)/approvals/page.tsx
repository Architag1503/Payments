"use client";

import { useState } from "react";
import { SEED_APPROVALS } from "@/mocks";
import { PageHeader } from "@/components/dashboard/PageHeader";
import { StatusBadge } from "@/components/dashboard/StatusBadge";
import { FeatureComingSoon } from "@/components/dashboard/StateCards";
import { PageFade } from "@/components/motion/MotionPrimitives";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { CheckCircle2, XCircle } from "lucide-react";
import { toast } from "sonner";

export default function ApprovalsPage() {
  const [approvals, setApprovals] = useState(SEED_APPROVALS);

  const act = (id: string, next: "approved" | "rejected") => {
    setApprovals((prev) => prev.map((a) => (a.id === id ? { ...a, status: next as "pending" | "approved" } : a)));
    toast.success(`Demo approval marked ${next}`);
  };

  return (
    <PageFade>
      <PageHeader
        title="Multi-Level Operational Approvals"
        description="Maker-checker governance queue for high-value transfers, KYB activations, and ledger adjustments."
        breadcrumbs={[{ label: "Paynest", href: "/dashboard" }, { label: "Approvals" }]}
        badgeLabel="DEMO DATA"
        forceDemo
      />

      <FeatureComingSoon
        moduleName="Governance Approval Workflow"
        backendStatus="Preview Queue Module"
        notes="Extends single-level reviewer approvals in transfer/review onto unified multi-step treasury governance previews."
      />

      <div className="grid gap-4">
        {approvals.map((a) => (
          <Card key={a.id}>
            <CardContent className="flex flex-col justify-between gap-4 p-5 sm:flex-row sm:items-center">
              <div className="space-y-1">
                <div className="flex flex-wrap items-center gap-2">
                  <h3 className="text-base font-semibold text-[#F5F7FF]">{a.subject}</h3>
                  <StatusBadge status={a.status} />
                </div>
                <p className="text-xs text-[#9AA8C4]">
                  {a.level} • Requested by {a.requester}
                </p>
              </div>
              {a.status === "pending" && (
                <div className="flex gap-2">
                  <Button type="button" size="sm" onClick={() => act(a.id, "approved")}>
                    <CheckCircle2 className="h-3.5 w-3.5" /> Approve
                  </Button>
                  <Button type="button" size="sm" variant="destructive" onClick={() => act(a.id, "rejected")}>
                    <XCircle className="h-3.5 w-3.5" /> Reject
                  </Button>
                </div>
              )}
            </CardContent>
          </Card>
        ))}
      </div>
    </PageFade>
  );
}
