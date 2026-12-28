"use client";

import { useQuery } from "@tanstack/react-query";
import { reportRepository } from "@/lib/repositories";
import { PageHeader } from "@/components/dashboard/PageHeader";
import { StatCard } from "@/components/dashboard/StatCard";
import { CurrencyAmount } from "@/components/dashboard/CurrencyAmount";
import { StatusBadge } from "@/components/dashboard/StatusBadge";
import { ExportButton } from "@/components/dashboard/ActionButtons";
import { FeatureComingSoon } from "@/components/dashboard/StateCards";
import { PageFade } from "@/components/motion/MotionPrimitives";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { CheckCircle2, Scale, ShieldAlert } from "lucide-react";
import { toast } from "sonner";

export default function ReconciliationPage() {
  const recQ = useQuery({ queryKey: ["reconciliation"], queryFn: () => reportRepository.listReconciliationRuns() });
  const runs = recQ.data ?? [];

  const exportRuns = () => {
    const csv = [
      "id,ran_at,status,matched_accounts,discrepancies,delta_minor,currency",
      ...runs.map((r) => `${r.id},${r.ranAt},${r.status},${r.matchedAccounts},${r.discrepancies},${r.deltaMinor},${r.currency}`),
    ].join("\n");
    const blob = new Blob([csv], { type: "text/csv;charset=utf-8" });
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = "reconciliation-runs.csv";
    a.click();
    URL.revokeObjectURL(url);
    toast.success("Reconciliation report exported");
  };

  return (
    <PageFade>
      <PageHeader
        title="Ledger Reconciliation"
        description="Leader-elected daily invariant verification comparing accounts, double-entry postings, and settlements."
        breadcrumbs={[{ label: "Paynest", href: "/dashboard" }, { label: "Reconciliation" }]}
        badgeLabel="DEMO TELEMETRY (JOB_RUNS)"
        forceDemo
        actions={<ExportButton onExport={exportRuns} label="Export Run Log" />}
      />

      <FeatureComingSoon
        moduleName="Reconciliation Job Summary API"
        backendStatus="Internal Wallet Cron Job (job_runs)"
        notes="Go Wallet's leader-elected reconcile job runs inside wallet on schedule (`WALLET_RECONCILE_EVERY`), persisting JSONB summaries in `job_runs`. UI displays matching exception structure in demo mode."
      />

      <div className="grid gap-4 sm:grid-cols-3">
        <StatCard label="Latest Run Status" value={<span className="font-mono text-[#35D6A0]">SUCCEEDED</span>} hint="Zero discrepancies" icon={<CheckCircle2 className="h-4 w-4" />} accent="emerald" />
        <StatCard label="Accounts Verified" value={<span className="font-mono">24</span>} hint="All currencies balanced" icon={<Scale className="h-4 w-4" />} accent="blue" />
        <StatCard label="Historical Exceptions" value={<span className="font-mono">1</span>} hint="Resolved Dec 26" icon={<ShieldAlert className="h-4 w-4" />} accent="amber" />
      </div>

      <Card className="mt-6">
        <CardHeader>
          <CardTitle>Reconciliation Execution Timeline</CardTitle>
        </CardHeader>
        <CardContent className="divide-y divide-slate-400/10">
          {runs.map((r) => (
            <div key={r.id} className="flex flex-wrap items-center justify-between gap-3 py-3.5 text-xs">
              <div>
                <p className="font-mono font-semibold text-[#43D9F5]">{r.id}</p>
                <p className="text-[#9AA8C4]">{new Date(r.ranAt).toUTCString()} • {r.matchedAccounts} accounts matched</p>
              </div>
              <div className="flex items-center gap-3">
                <span className="font-mono text-[#E2E8F8]">
                  Delta: <CurrencyAmount amountMinor={r.deltaMinor} currency={r.currency} includeCode />
                </span>
                <StatusBadge status={r.status} />
              </div>
            </div>
          ))}
        </CardContent>
      </Card>
    </PageFade>
  );
}
