"use client";

import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { mockStore } from "@/mocks/handlers/mockStore";
import { riskRepository } from "@/lib/repositories";
import { publicConfig } from "@/lib/config/env";
import { PageHeader } from "@/components/dashboard/PageHeader";
import { StatCard } from "@/components/dashboard/StatCard";
import { CurrencyAmount } from "@/components/dashboard/CurrencyAmount";
import { StatusBadge } from "@/components/dashboard/StatusBadge";
import { ConfirmDialog, FeatureComingSoon, LoadingSkeleton } from "@/components/dashboard/StateCards";
import { PageFade } from "@/components/motion/MotionPrimitives";
import { Button } from "@/components/ui/button";
import { Badge } from "@/components/ui/badge";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Textarea, Label } from "@/components/ui/input";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import type { RiskItem } from "@/types/paynest";
import { Activity, AlertTriangle, CheckCircle2, ShieldAlert, XCircle } from "lucide-react";
import { toast } from "sonner";

export function RiskView() {
  const qc = useQueryClient();
  const [selected, setSelected] = useState<RiskItem | null>(null);
  const [note, setNote] = useState("");
  const [verdictAction, setVerdictAction] = useState<"approve" | "reject" | null>(null);

  const riskQ = useQuery({ queryKey: ["risk"], queryFn: () => riskRepository.listRiskQueue() });
  const items = riskQ.data ?? [];

  if (riskQ.isLoading) return <LoadingSkeleton rows={4} />;

  const pendingCount = items.filter((i) => i.status === "in_review").length;

  const applyDemoVerdict = async () => {
    if (!selected || !verdictAction) return;
    if (publicConfig.dataMode !== "mock") {
      toast.error("Manual review endpoints require internal mTLS ops certificates on :9083.");
      return;
    }
    const target = mockStore.riskItems.find((r) => r.id === selected.id);
    if (target) {
      target.status = verdictAction === "approve" ? "approved" : "rejected";
      target.note = note || `Demo ${verdictAction} recorded in UI state`;
    }
    setVerdictAction(null);
    setSelected(null);
    setNote("");
    await qc.invalidateQueries({ queryKey: ["risk"] });
    toast.success(`Demo verdict saved (${verdictAction}) — no real transfer was altered`);
  };

  return (
    <PageFade>
      <PageHeader
        title="Risk & Fraud Screening"
        description="Redis sliding-window velocity checks, threshold holds, manual review queue, and audit logging."
        breadcrumbs={[{ label: "Paynest", href: "/dashboard" }, { label: "Risk" }]}
      />

      <FeatureComingSoon
        moduleName="Manual Risk Review API (POST /internal/transfers/{id}/approve | reject)"
        backendStatus="Internal mTLS :9083 + Reviewer JWT"
        notes="Go Transfer serves manual approve/reject routes exclusively over mutual TLS internal port 9083 for authenticated reviewers. UI verdict buttons operate in demo mode when mocked."
      />

      <div className="grid gap-4 sm:grid-cols-3">
        <StatCard
          label="Pending Review Holds"
          value={<span className="font-mono">{pendingCount}</span>}
          hint="Review timeout: 24h default"
          icon={<ShieldAlert className="h-4 w-4" />}
          accent="amber"
        />
        <StatCard
          label="Velocity Window Rule"
          value={<span className="font-mono">5 tx / 10m</span>}
          hint="Max 24h amount threshold enforced"
          icon={<Activity className="h-4 w-4" />}
          accent="blue"
        />
        <StatCard
          label="High-Risk Escalation"
          value={<span className="font-mono">$1,000+</span>}
          hint="Routes saga into in_review hold"
          icon={<AlertTriangle className="h-4 w-4" />}
          accent="rose"
        />
      </div>

      <Card className="mt-6">
        <CardHeader>
          <CardTitle>Review Queue &amp; Velocity Alerts</CardTitle>
        </CardHeader>
        <CardContent className="divide-y divide-slate-400/10">
          {items.map((item) => (
            <div key={item.id} className="flex flex-col justify-between gap-4 py-4 sm:flex-row sm:items-center">
              <div className="space-y-1">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="font-medium text-[#F5F7FF]">{item.account_label}</span>
                  <StatusBadge status={item.status} />
                  <Badge variant="outline" className="font-mono text-[10px]">
                    Risk Score {item.score}/100
                  </Badge>
                </div>
                <p className="font-mono text-xs text-[#43D9F5]">{item.rule}</p>
                <p className="text-xs text-[#9AA8C4]">
                  Transfer {item.transfer_id} • Velocity {item.velocity_count} tx / {item.velocity_window}
                </p>
              </div>
              <div className="flex items-center gap-3">
                <CurrencyAmount amountMinor={item.amount.amount} currency={item.amount.currency} includeCode className="text-sm font-semibold" />
                <Button type="button" size="sm" variant="secondary" onClick={() => setSelected(item)}>
                  Review Case
                </Button>
              </div>
            </div>
          ))}
        </CardContent>
      </Card>

      <Sheet open={!!selected} onOpenChange={(o) => !o && setSelected(null)}>
        <SheetContent>
          <SheetHeader>
            <SheetTitle>Risk Review Inspection</SheetTitle>
            <SheetDescription>Inspect triggered rule, velocity metrics, and review notes</SheetDescription>
          </SheetHeader>
          {selected && (
            <div className="space-y-4 text-xs">
              <div className="rounded-xl border border-slate-400/15 bg-[#111A30] p-4 space-y-2">
                <div className="flex justify-between">
                  <span className="text-[#9AA8C4]">Amount Held</span>
                  <StatusBadge status={selected.status} />
                </div>
                <p className="text-2xl font-semibold text-[#F5F7FF]">
                  <CurrencyAmount amountMinor={selected.amount.amount} currency={selected.amount.currency} includeCode />
                </p>
                <p className="font-mono text-[#43D9F5]">{selected.rule}</p>
              </div>

              <div className="space-y-2">
                <Label htmlFor="risk-note">Reviewer Note (Required by Go Transfer)</Label>
                <Textarea
                  id="risk-note"
                  placeholder="Called customer and verified invoice reference..."
                  value={note}
                  onChange={(e) => setNote(e.target.value)}
                />
              </div>

              {selected.status === "in_review" && (
                <div className="flex gap-2.5 pt-2">
                  <Button
                    type="button"
                    className="flex-1"
                    onClick={() => setVerdictAction("approve")}
                  >
                    <CheckCircle2 className="h-4 w-4" /> Approve Capture
                  </Button>
                  <Button
                    type="button"
                    variant="destructive"
                    className="flex-1"
                    onClick={() => setVerdictAction("reject")}
                  >
                    <XCircle className="h-4 w-4" /> Reject &amp; Release
                  </Button>
                </div>
              )}
            </div>
          )}
        </SheetContent>
      </Sheet>

      <ConfirmDialog
        open={!!verdictAction}
        onOpenChange={(o) => !o && setVerdictAction(null)}
        title={verdictAction === "approve" ? "Approve Transfer Capture?" : "Reject & Release Hold?"}
        description="In demo mode this updates local risk queue state only; live reviews execute via internal mTLS :9083."
        confirmLabel={verdictAction === "approve" ? "Approve (Demo)" : "Reject (Demo)"}
        confirmVariant={verdictAction === "reject" ? "destructive" : "default"}
        onConfirm={applyDemoVerdict}
      />
    </PageFade>
  );
}
