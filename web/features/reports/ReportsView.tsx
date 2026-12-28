"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Bar, BarChart, CartesianGrid, ResponsiveContainer, Tooltip, XAxis, YAxis } from "recharts";
import { PageHeader } from "@/components/dashboard/PageHeader";
import { ExportButton } from "@/components/dashboard/ActionButtons";
import { ChartCard, ChartTooltip } from "@/components/charts/ChartPrimitives";
import { FeatureComingSoon } from "@/components/dashboard/StateCards";
import { PageFade } from "@/components/motion/MotionPrimitives";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input, Label } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { reportRepository, transactionRepository, walletRepository } from "@/lib/repositories";
import { toast } from "sonner";

export function ReportsView() {
  const walletsQ = useQuery({ queryKey: ["wallets"], queryFn: () => walletRepository.listWallets() });
  const dashQ = useQuery({ queryKey: ["dashboard"], queryFn: () => reportRepository.getDashboard() });
  const [walletId, setWalletId] = useState("");
  const [from, setFrom] = useState("2026-12-01");
  const [to, setTo] = useState("2026-12-28");
  const [exporting, setExporting] = useState(false);

  const wallets = walletsQ.data ?? [];
  const activeWalletId = walletId || wallets[0]?.id || "";

  const downloadCsv = async () => {
    setExporting(true);
    try {
      const csv = await transactionRepository.exportStatementCsv(activeWalletId, from, to);
      const blob = new Blob([csv], { type: "text/csv;charset=utf-8" });
      const url = URL.createObjectURL(blob);
      const a = document.createElement("a");
      a.href = url;
      a.download = `statement-${from}-to-${to}.csv`;
      a.click();
      URL.revokeObjectURL(url);
      toast.success("CSV statement exported");
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Export failed");
    } finally {
      setExporting(false);
    }
  };

  return (
    <PageFade>
      <PageHeader
        title="Financial Statements & Reports"
        description="Download formula-safe wallet ledger CSV statements and inspect period net flow summaries."
        breadcrumbs={[{ label: "Paynest", href: "/dashboard" }, { label: "Reports" }]}
      />

      <FeatureComingSoon
        moduleName="Finance Trial Balance (/internal/trial-balance.csv)"
        backendStatus="Internal mTLS Ops Endpoint"
        notes="Customer wallet statements map directly to GET /v1/wallets/{id}/statement.csv. Global trial balance exports remain restricted to internal ops mTLS ports (:9091)."
      />

      <div className="grid gap-6 lg:grid-cols-12">
        <Card className="lg:col-span-5">
          <CardHeader>
            <CardTitle>Wallet CSV Statement Generator</CardTitle>
            <CardDescription>UTC date bounds up to 1 year (sanitized against CSV formula injection)</CardDescription>
          </CardHeader>
          <CardContent className="space-y-4">
            <div className="space-y-1.5">
              <Label>Wallet</Label>
              <Select value={activeWalletId} onValueChange={setWalletId}>
                <SelectTrigger>
                  <SelectValue placeholder="Choose wallet" />
                </SelectTrigger>
                <SelectContent>
                  {wallets.map((w) => (
                    <SelectItem key={w.id} value={w.id}>
                      {w.label || w.currency} ({w.currency})
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
            <div className="grid grid-cols-2 gap-3">
              <div className="space-y-1.5">
                <Label htmlFor="rep-from">From (UTC)</Label>
                <Input id="rep-from" type="date" value={from} onChange={(e) => setFrom(e.target.value)} />
              </div>
              <div className="space-y-1.5">
                <Label htmlFor="rep-to">To (UTC)</Label>
                <Input id="rep-to" type="date" value={to} onChange={(e) => setTo(e.target.value)} />
              </div>
            </div>
            <ExportButton onExport={downloadCsv} loading={exporting} label="Download Wallet Statement CSV" />
          </CardContent>
        </Card>

        <div className="lg:col-span-7">
          <ChartCard title="Daily Inflows vs Outflows" description="Aggregated statement activity">
            <div className="h-72 w-full">
              <ResponsiveContainer width="100%" height="100%">
                <BarChart data={dashQ.data?.volumeSeries ?? []}>
                  <CartesianGrid strokeDasharray="3 3" stroke="rgba(148,163,184,0.1)" />
                  <XAxis dataKey="date" stroke="#6F7F9E" fontSize={12} />
                  <YAxis stroke="#6F7F9E" fontSize={12} />
                  <Tooltip content={<ChartTooltip valueFormatter={(v) => `$${Number(v).toLocaleString()}`} />} />
                  <Bar dataKey="incoming" name="Inflows" fill="#43D9F5" radius={[6, 6, 0, 0]} isAnimationActive={false} />
                  <Bar dataKey="outgoing" name="Outflows" fill="#4F8CFF" radius={[6, 6, 0, 0]} isAnimationActive={false} />
                </BarChart>
              </ResponsiveContainer>
            </div>
          </ChartCard>
        </div>
      </div>
    </PageFade>
  );
}
