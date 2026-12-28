"use client";

import { useState } from "react";
import { SEED_ESCROWS } from "@/mocks";
import { PageHeader } from "@/components/dashboard/PageHeader";
import { CurrencyAmount } from "@/components/dashboard/CurrencyAmount";
import { StatusBadge } from "@/components/dashboard/StatusBadge";
import { ConfirmDialog, FeatureComingSoon } from "@/components/dashboard/StateCards";
import { PageFade } from "@/components/motion/MotionPrimitives";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { formatDateTimeUTC } from "@/lib/utils";
import { toast } from "sonner";

export default function EscrowPage() {
  const [escrows, setEscrows] = useState(SEED_ESCROWS);
  const [pendingAction, setPendingAction] = useState<{ id: string; next: "captured" | "released" } | null>(null);

  return (
    <PageFade>
      <PageHeader
        title="Escrow & Hold Settlement"
        description="Visualize reserved funds moving through the wallet holds account until capture or compensating release."
        breadcrumbs={[{ label: "Paynest", href: "/dashboard" }, { label: "Escrow" }]}
        badgeLabel="DEMO DATA"
        forceDemo
      />

      <FeatureComingSoon
        moduleName="Standalone Escrow Controls"
        backendStatus="Backed Internally by Wallet HoldService gRPC"
        notes="Go Wallet enforces Hold/Capture/Release over mTLS gRPC during Transfer Sagas. Direct customer-initiated escrow release flows use demo state here."
      />

      <div className="grid gap-4">
        {escrows.map((e) => (
          <Card key={e.id}>
            <CardContent className="flex flex-col justify-between gap-4 p-5 sm:flex-row sm:items-center">
              <div className="space-y-1">
                <div className="flex items-center gap-2">
                  <h3 className="text-base font-semibold text-[#F5F7FF]">{e.title}</h3>
                  <StatusBadge status={e.state} />
                </div>
                <p className="text-xs text-[#9AA8C4]">
                  {e.buyer} -&gt; {e.beneficiary} • Updated {formatDateTimeUTC(e.updatedAt)}
                </p>
              </div>
              <div className="flex flex-wrap items-center gap-2.5">
                <CurrencyAmount amountMinor={e.amountMinor} currency={e.currency} includeCode className="mr-2 font-semibold" />
                {e.state === "held" && (
                  <>
                    <Button type="button" size="sm" onClick={() => setPendingAction({ id: e.id, next: "captured" })}>
                      Capture (Demo)
                    </Button>
                    <Button type="button" size="sm" variant="secondary" onClick={() => setPendingAction({ id: e.id, next: "released" })}>
                      Refund Hold
                    </Button>
                  </>
                )}
              </div>
            </CardContent>
          </Card>
        ))}
      </div>

      <ConfirmDialog
        open={!!pendingAction}
        onOpenChange={(o) => !o && setPendingAction(null)}
        title="Confirm Escrow Settlement Preview"
        description={`Transition escrow hold state to ${pendingAction?.next} in local demo mode?`}
        onConfirm={() => {
          if (!pendingAction) return;
          setEscrows((prev) =>
            prev.map((x) => (x.id === pendingAction.id ? { ...x, state: pendingAction.next as "held" | "captured" } : x)),
          );
          setPendingAction(null);
          toast.success("Demo escrow state updated");
        }}
      />
    </PageFade>
  );
}
