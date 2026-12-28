"use client";

import Link from "next/link";
import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import {
  Area,
  AreaChart,
  Bar,
  BarChart,
  CartesianGrid,
  Cell,
  Line,
  LineChart,
  Pie,
  PieChart,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
} from "recharts";
import { PageHeader } from "@/components/dashboard/PageHeader";
import { StatCard } from "@/components/dashboard/StatCard";
import { BalanceCard } from "@/components/dashboard/BalanceCard";
import { StatusBadge } from "@/components/dashboard/StatusBadge";
import { CurrencyAmount } from "@/components/dashboard/CurrencyAmount";
import { ChartCard, ChartTooltip } from "@/components/charts/ChartPrimitives";
import { TransactionTable } from "@/components/tables/TransactionTable";
import { DateRangePicker } from "@/components/forms/FinancialInputs";
import { LoadingSkeleton } from "@/components/dashboard/StateCards";
import { PageFade, StaggerGrid, StaggerItem } from "@/components/motion/MotionPrimitives";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import {
  notificationRepository,
  reportRepository,
  riskRepository,
  transactionRepository,
  transferRepository,
  walletRepository,
  webhookRepository,
} from "@/lib/repositories";
import { useUIStore } from "@/stores/uiStore";
import type { LedgerEntry } from "@/types/paynest";
import {
  Activity,
  ArrowDownLeft,
  ArrowUpRight,
  CheckCircle2,
  Clock,
  Lock,
  ShieldAlert,
  Wallet,
  XCircle,
} from "lucide-react";

const RANGE_MULTIPLIER = { "24h": 0.28, "7d": 1, "30d": 3.4, "90d": 8.6, custom: 2.1 } as const;

export function DashboardView() {
  const dateRange = useUIStore((s) => s.dateRange);
  const [selectedTx, setSelectedTx] = useState<LedgerEntry | null>(null);

  const dashboardQ = useQuery({ queryKey: ["dashboard"], queryFn: () => reportRepository.getDashboard() });
  const walletsQ = useQuery({ queryKey: ["wallets"], queryFn: () => walletRepository.listWallets() });
  const txQ = useQuery({ queryKey: ["transactions"], queryFn: () => transactionRepository.listTransactions() });
  const trfQ = useQuery({ queryKey: ["transfers"], queryFn: () => transferRepository.listTransfers() });
  const riskQ = useQuery({ queryKey: ["risk"], queryFn: () => riskRepository.listRiskQueue() });
  const whQ = useQuery({ queryKey: ["webhook-endpoints"], queryFn: () => webhookRepository.listEndpoints() });
  const ntfQ = useQuery({ queryKey: ["notifications"], queryFn: () => notificationRepository.listNotifications() });

  if (dashboardQ.isLoading) {
    return <LoadingSkeleton rows={5} />;
  }

  const m = dashboardQ.data!;
  const factor = RANGE_MULTIPLIER[dateRange];
  const series = m.volumeSeries.map((pt) => ({
    ...pt,
    volume: Math.round(pt.volume * factor),
    incoming: Math.round(pt.incoming * factor),
    outgoing: Math.round(pt.outgoing * factor),
  }));

  const wallets = walletsQ.data ?? [];
  const txs = txQ.data ?? [];
  const transfers = trfQ.data ?? [];
  const risks = riskQ.data ?? [];
  const endpoints = whQ.data ?? [];
  const notifications = ntfQ.data ?? [];

  return (
    <PageFade>
      <PageHeader
        title="Financial Command Center"
        description="Unified treasury balance, ledger velocity, saga transfers, risk alerts, and webhook telemetry."
        breadcrumbs={[{ label: "Paynest", href: "/dashboard" }, { label: "Dashboard" }]}
        actions={
          <>
            <DateRangePicker />
            <Button asChild size="sm">
              <Link href="/transfers">New Transfer</Link>
            </Button>
          </>
        }
      />

      {/* 8 Core KPI Cards */}
      <StaggerGrid className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-4">
        <StaggerItem>
          <StatCard
            label="Total Balance"
            value={<CurrencyAmount amountMinor={m.totalBalanceMinor} currency="USD" />}
            hint="Multi-wallet USD equivalent"
            trend="+8.4%"
            trendTone="up"
            icon={<Wallet className="h-4 w-4" />}
            accent="blue"
          />
        </StaggerItem>
        <StaggerItem>
          <StatCard
            label="Available Balance"
            value={<CurrencyAmount amountMinor={m.availableBalanceMinor} currency="USD" />}
            hint="Ready for instant movement"
            icon={<CheckCircle2 className="h-4 w-4" />}
            accent="emerald"
          />
        </StaggerItem>
        <StaggerItem>
          <StatCard
            label="Held Balance"
            value={<CurrencyAmount amountMinor={m.heldBalanceMinor} currency="USD" />}
            hint="Active escrow & review holds"
            icon={<Lock className="h-4 w-4" />}
            accent="amber"
          />
        </StaggerItem>
        <StaggerItem>
          <StatCard
            label="Total Incoming"
            value={<CurrencyAmount amountMinor={Math.round(m.incomingMinor * factor)} currency="USD" />}
            hint={`Window: ${dateRange}`}
            trend="+12.1%"
            trendTone="up"
            icon={<ArrowDownLeft className="h-4 w-4" />}
            accent="cyan"
          />
        </StaggerItem>
        <StaggerItem>
          <StatCard
            label="Total Outgoing"
            value={<CurrencyAmount amountMinor={Math.round(m.outgoingMinor * factor)} currency="USD" />}
            hint={`Window: ${dateRange}`}
            icon={<ArrowUpRight className="h-4 w-4" />}
            accent="violet"
          />
        </StaggerItem>
        <StaggerItem>
          <StatCard
            label="Successful Transactions"
            value={<span className="font-mono">{m.successfulCount}</span>}
            hint="Balanced at commit"
            trend="97.4% rate"
            trendTone="up"
            icon={<Activity className="h-4 w-4" />}
            accent="emerald"
          />
        </StaggerItem>
        <StaggerItem>
          <StatCard
            label="Failed Transactions"
            value={<span className="font-mono">{m.failedCount}</span>}
            hint="Rejected or compensated"
            icon={<XCircle className="h-4 w-4" />}
            accent="rose"
          />
        </StaggerItem>
        <StaggerItem>
          <StatCard
            label="Pending Transactions"
            value={<span className="font-mono">{m.pendingCount}</span>}
            hint="Saga & manual review"
            icon={<Clock className="h-4 w-4" />}
            accent="amber"
          />
        </StaggerItem>
      </StaggerGrid>

      {/* Primary Charts */}
      <div className="mt-6 grid gap-5 lg:grid-cols-12">
        <div className="lg:col-span-8">
          <ChartCard
            title="Payment Volume Over Time"
            description={`Settled volume (${dateRange}) in USD display normalized units`}
          >
            <div className="h-72 w-full">
              <ResponsiveContainer width="100%" height="100%">
                <AreaChart data={series}>
                  <defs>
                    <linearGradient id="pnVolGrad" x1="0" y1="0" x2="0" y2="1">
                      <stop offset="5%" stopColor="#4F8CFF" stopOpacity={0.45} />
                      <stop offset="95%" stopColor="#4F8CFF" stopOpacity={0} />
                    </linearGradient>
                  </defs>
                  <CartesianGrid strokeDasharray="3 3" stroke="rgba(148,163,184,0.1)" />
                  <XAxis dataKey="date" stroke="#6F7F9E" fontSize={12} />
                  <YAxis stroke="#6F7F9E" fontSize={12} />
                  <Tooltip content={<ChartTooltip valueFormatter={(v) => `$${Number(v).toLocaleString()}`} />} />
                  <Area type="monotone" dataKey="volume" name="Volume" stroke="#43D9F5" strokeWidth={2.5} fill="url(#pnVolGrad)" isAnimationActive={false} />
                </AreaChart>
              </ResponsiveContainer>
            </div>
          </ChartCard>
        </div>

        <div className="lg:col-span-4">
          <ChartCard title="Transaction Status Distribution" description="Completed vs held vs failed">
            <div className="h-72 w-full">
              <ResponsiveContainer width="100%" height="100%">
                <PieChart>
                  <Pie
                    data={m.statusDistribution}
                    dataKey="value"
                    nameKey="name"
                    innerRadius={58}
                    outerRadius={88}
                    paddingAngle={4}
                    isAnimationActive={false}
                  >
                    {m.statusDistribution.map((entry) => (
                      <Cell key={entry.name} fill={entry.color} />
                    ))}
                  </Pie>
                  <Tooltip content={<ChartTooltip />} />
                </PieChart>
              </ResponsiveContainer>
            </div>
          </ChartCard>
        </div>
      </div>

      {/* Secondary Charts */}
      <div className="mt-5 grid gap-5 lg:grid-cols-12">
        <div className="lg:col-span-6">
          <ChartCard title="Income vs Expense" description="Daily inflows and outflows comparison">
            <div className="h-64 w-full">
              <ResponsiveContainer width="100%" height="100%">
                <BarChart data={series}>
                  <CartesianGrid strokeDasharray="3 3" stroke="rgba(148,163,184,0.1)" />
                  <XAxis dataKey="date" stroke="#6F7F9E" fontSize={12} />
                  <YAxis stroke="#6F7F9E" fontSize={12} />
                  <Tooltip content={<ChartTooltip valueFormatter={(v) => `$${Number(v).toLocaleString()}`} />} />
                  <Bar dataKey="incoming" name="Incoming" fill="#35D6A0" radius={[6, 6, 0, 0]} isAnimationActive={false} />
                  <Bar dataKey="outgoing" name="Outgoing" fill="#815BFF" radius={[6, 6, 0, 0]} isAnimationActive={false} />
                </BarChart>
              </ResponsiveContainer>
            </div>
          </ChartCard>
        </div>

        <div className="lg:col-span-6">
          <ChartCard title="Transaction Success Rate (%)" description="Commit & authorization settlement health">
            <div className="h-64 w-full">
              <ResponsiveContainer width="100%" height="100%">
                <LineChart data={series}>
                  <CartesianGrid strokeDasharray="3 3" stroke="rgba(148,163,184,0.1)" />
                  <XAxis dataKey="date" stroke="#6F7F9E" fontSize={12} />
                  <YAxis domain={[92, 100]} stroke="#6F7F9E" fontSize={12} />
                  <Tooltip content={<ChartTooltip valueFormatter={(v) => `${v}%`} />} />
                  <Line type="monotone" dataKey="successRate" name="Success %" stroke="#4F8CFF" strokeWidth={2.5} dot={{ r: 3, fill: "#43D9F5" }} isAnimationActive={false} />
                </LineChart>
              </ResponsiveContainer>
            </div>
          </ChartCard>
        </div>
      </div>

      {/* Currency Distribution + Risk Alerts + Wallet Summary */}
      <div className="mt-5 grid gap-5 lg:grid-cols-12">
        <Card className="lg:col-span-4">
          <CardHeader>
            <CardTitle>Currency Distribution</CardTitle>
          </CardHeader>
          <CardContent className="space-y-4">
            {m.currencyDistribution.map((c) => (
              <div key={c.currency} className="space-y-1.5">
                <div className="flex items-center justify-between text-xs">
                  <span className="font-mono font-semibold text-[#F5F7FF]">{c.currency}</span>
                  <span className="font-mono text-[#9AA8C4]">
                    <CurrencyAmount amountMinor={c.minor} currency={c.currency} /> ({c.share}%)
                  </span>
                </div>
                <div className="h-2 w-full overflow-hidden rounded-full bg-white/[0.06]">
                  <div className="h-full rounded-full" style={{ width: `${c.share}%`, backgroundColor: c.color }} />
                </div>
              </div>
            ))}
          </CardContent>
        </Card>

        <Card className="lg:col-span-4">
          <CardHeader className="flex flex-row items-center justify-between">
            <CardTitle>Risk Alerts &amp; Pending Reviews</CardTitle>
            <Link href="/risk" className="text-xs text-[#43D9F5] hover:underline">Open queue</Link>
          </CardHeader>
          <CardContent className="space-y-3">
            {risks.map((r) => (
              <div key={r.id} className="rounded-xl border border-slate-400/15 bg-[#0C1224] p-3">
                <div className="flex items-center justify-between gap-2">
                  <span className="inline-flex items-center gap-1.5 text-xs font-medium text-[#F5F7FF]">
                    <ShieldAlert className="h-3.5 w-3.5 text-[#F5B95B]" />
                    <CurrencyAmount amountMinor={r.amount.amount} currency={r.amount.currency} />
                  </span>
                  <StatusBadge status={r.status} />
                </div>
                <p className="mt-1 text-[11px] text-[#9AA8C4]">{r.account_label}</p>
                <p className="mt-1 font-mono text-[10px] text-[#6F7F9E]">{r.rule}</p>
              </div>
            ))}
          </CardContent>
        </Card>

        <Card className="lg:col-span-4">
          <CardHeader className="flex flex-row items-center justify-between">
            <CardTitle>Webhook &amp; System Signals</CardTitle>
            <Link href="/webhooks" className="text-xs text-[#43D9F5] hover:underline">Inspect</Link>
          </CardHeader>
          <CardContent className="space-y-3">
            <div className="rounded-xl border border-slate-400/15 bg-[#0C1224] p-3 text-xs">
              <p className="text-[#9AA8C4]">Registered Webhook Endpoints</p>
              <p className="mt-1 font-mono text-lg font-semibold text-[#F5F7FF]">{endpoints.length} active</p>
            </div>
            {notifications.slice(0, 2).map((n) => (
              <div key={n.id} className="rounded-xl border border-slate-400/15 bg-[#0C1224] p-3 text-xs">
                <p className="font-medium text-[#F5F7FF]">{n.title}</p>
                <p className="mt-0.5 text-[11px] text-[#9AA8C4] line-clamp-1">{n.body}</p>
              </div>
            ))}
          </CardContent>
        </Card>
      </div>

      {/* Wallet Summary + Recent Transfers */}
      <div className="mt-6 grid gap-5 lg:grid-cols-12">
        <div className="space-y-3 lg:col-span-5">
          <div className="flex items-center justify-between">
            <h2 className="text-base font-semibold text-[#F5F7FF]">Wallet Summary</h2>
            <Link href="/wallet" className="text-xs text-[#43D9F5] hover:underline">All wallets</Link>
          </div>
          <div className="grid gap-4">
            {wallets.slice(0, 2).map((w) => (
              <BalanceCard key={w.id} wallet={w} />
            ))}
          </div>
        </div>

        <Card className="lg:col-span-7">
          <CardHeader className="flex flex-row items-center justify-between">
            <CardTitle>Recent Transfers</CardTitle>
            <Link href="/transfers" className="text-xs text-[#43D9F5] hover:underline">New transfer</Link>
          </CardHeader>
          <CardContent className="divide-y divide-slate-400/10">
            {transfers.map((trf) => (
              <div key={trf.id} className="flex flex-wrap items-center justify-between gap-3 py-3 text-xs">
                <div>
                  <p className="font-medium text-[#F5F7FF]">{trf.recipient_label || trf.to}</p>
                  <p className="font-mono text-[11px] text-[#6F7F9E]">{trf.id}</p>
                </div>
                <div className="flex items-center gap-3">
                  <CurrencyAmount amountMinor={trf.amount} currency={trf.currency} />
                  <StatusBadge status={trf.state} />
                </div>
              </div>
            ))}
          </CardContent>
        </Card>
      </div>

      {/* Recent Transactions Table */}
      <div className="mt-6 space-y-3">
        <div className="flex items-center justify-between">
          <h2 className="text-base font-semibold text-[#F5F7FF]">Recent Transactions</h2>
          <Link href="/transactions" className="text-xs text-[#43D9F5] hover:underline">
            Explore full ledger
          </Link>
        </div>
        <TransactionTable entries={txs.slice(0, 5)} onSelect={setSelectedTx} />
      </div>

      <Sheet open={!!selectedTx} onOpenChange={(o) => !o && setSelectedTx(null)}>
        <SheetContent>
          <SheetHeader>
            <SheetTitle>Ledger Entry Details</SheetTitle>
            <SheetDescription>Transaction reference and idempotency inspection</SheetDescription>
          </SheetHeader>
          {selectedTx && (
            <div className="space-y-4 text-xs">
              <div className="rounded-xl border border-slate-400/15 bg-[#111A30] p-4 space-y-2">
                <p className="text-[#9AA8C4]">Amount</p>
                <p className="text-2xl font-semibold text-[#F5F7FF]">
                  <CurrencyAmount amountMinor={selectedTx.amount.amount} currency={selectedTx.amount.currency} includeCode />
                </p>
                <StatusBadge status={selectedTx.status || "completed"} />
              </div>
              <dl className="space-y-2.5 rounded-xl border border-slate-400/15 bg-[#111A30] p-4">
                <div>
                  <dt className="text-[#6F7F9E]">Transaction ID</dt>
                  <dd className="font-mono text-[#43D9F5] break-all">{selectedTx.transaction_id}</dd>
                </div>
                <div>
                  <dt className="text-[#6F7F9E]">Reference</dt>
                  <dd className="text-[#F5F7FF]">{selectedTx.reference || "—"}</dd>
                </div>
                <div>
                  <dt className="text-[#6F7F9E]">Idempotency Key</dt>
                  <dd className="font-mono text-[#E2E8F8]">{selectedTx.idempotency_key || "—"}</dd>
                </div>
              </dl>
            </div>
          )}
        </SheetContent>
      </Sheet>
    </PageFade>
  );
}
