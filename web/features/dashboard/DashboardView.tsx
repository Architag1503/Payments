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
  const activeWorkspace = useUIStore((s) => s.activeWorkspace);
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
        title="Good morning, welcome back."
        description={`Here's what's happening across your financial operations (${activeWorkspace}).`}
        breadcrumbs={[{ label: "Paynest", href: "/dashboard" }, { label: "Overview" }]}
        actions={
          <>
            <DateRangePicker />
            <Button asChild size="sm">
              <Link href="/dashboard/transfers">New Transfer</Link>
            </Button>
          </>
        }
      />

      {/* Primary KPI Overview Cards */}
      <StaggerGrid className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-4">
        <StaggerItem>
          <StatCard
            label="Available Balance"
            value={<CurrencyAmount amountMinor={m.availableBalanceMinor} currency="USD" />}
            hint="Ready for instant settlement"
            trend="+8.4%"
            trendTone="up"
            icon={<Wallet className="h-4 w-4" />}
            accent="emerald"
          />
        </StaggerItem>
        <StaggerItem>
          <StatCard
            label="Total Processed Volume"
            value={<CurrencyAmount amountMinor={Math.round(m.incomingMinor * factor)} currency="USD" />}
            hint={`Period: ${dateRange}`}
            trend="+12.1%"
            trendTone="up"
            icon={<ArrowDownLeft className="h-4 w-4" />}
            accent="cyan"
          />
        </StaggerItem>
        <StaggerItem>
          <StatCard
            label="Successful Payments"
            value={<span className="font-mono">{m.successfulCount}</span>}
            hint="Verified at COMMIT"
            trend="97.4% rate"
            trendTone="up"
            icon={<CheckCircle2 className="h-4 w-4" />}
            accent="blue"
          />
        </StaggerItem>
        <StaggerItem>
          <StatCard
            label="Pending Transactions"
            value={<span className="font-mono">{m.pendingCount}</span>}
            hint="Sagas & review holds"
            icon={<Clock className="h-4 w-4" />}
            accent="amber"
          />
        </StaggerItem>
      </StaggerGrid>

      {/* Secondary Ledger Telemetry Strip */}
      <div className="mt-4 grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-4">
        <StatCard
          label="Total Custody Balance"
          value={<CurrencyAmount amountMinor={m.totalBalanceMinor} currency="USD" />}
          hint="Combined multi-wallet equiv"
          icon={<Activity className="h-4 w-4" />}
          accent="blue"
        />
        <StatCard
          label="Held Reserve Balance"
          value={<CurrencyAmount amountMinor={m.heldBalanceMinor} currency="USD" />}
          hint="Active escrow & review holds"
          icon={<Lock className="h-4 w-4" />}
          accent="amber"
        />
        <StatCard
          label="Total Outgoing"
          value={<CurrencyAmount amountMinor={Math.round(m.outgoingMinor * factor)} currency="USD" />}
          hint={`Period: ${dateRange}`}
          icon={<ArrowUpRight className="h-4 w-4" />}
          accent="violet"
        />
        <StatCard
          label="Failed / Reversed"
          value={<span className="font-mono">{m.failedCount}</span>}
          hint="Rejected or compensated"
          icon={<XCircle className="h-4 w-4" />}
          accent="rose"
        />
      </div>

      {/* Financial Charts */}
      <div className="mt-6 grid gap-5 lg:grid-cols-12">
        <div className="min-w-0 lg:col-span-8">
          <ChartCard
            title="Payment Volume Over Time"
            description={`Settled flow (${dateRange}) in USD normalized minor-unit scale`}
            isEmpty={series.length === 0}
          >
            <div className="h-72 w-full">
              <ResponsiveContainer width="100%" height="100%">
                <AreaChart data={series}>
                  <defs>
                    <linearGradient id="pnVolGrad" x1="0" y1="0" x2="0" y2="1">
                      <stop offset="5%" stopColor="#635BFF" stopOpacity={0.38} />
                      <stop offset="95%" stopColor="#635BFF" stopOpacity={0} />
                    </linearGradient>
                  </defs>
                  <CartesianGrid strokeDasharray="3 3" stroke="rgba(255,255,255,0.06)" />
                  <XAxis dataKey="date" stroke="#75829A" fontSize={12} />
                  <YAxis stroke="#75829A" fontSize={12} />
                  <Tooltip content={<ChartTooltip valueFormatter={(v) => `$${Number(v).toLocaleString()}`} />} />
                  <Area type="monotone" dataKey="volume" name="Volume" stroke="#27C5FF" strokeWidth={2.2} fill="url(#pnVolGrad)" isAnimationActive={false} />
                </AreaChart>
              </ResponsiveContainer>
            </div>
          </ChartCard>
        </div>

        <div className="min-w-0 lg:col-span-4">
          <ChartCard
            title="Transaction Distribution"
            description="Completed vs. held vs. failed"
            isEmpty={m.statusDistribution.length === 0}
          >
            <div className="h-72 w-full">
              <ResponsiveContainer width="100%" height="100%">
                <PieChart>
                  <Pie
                    data={m.statusDistribution}
                    dataKey="value"
                    nameKey="name"
                    innerRadius={58}
                    outerRadius={86}
                    paddingAngle={3}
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

      {/* Incoming vs Outgoing + Success Rate */}
      <div className="mt-5 grid gap-5 lg:grid-cols-12">
        <div className="min-w-0 lg:col-span-6">
          <ChartCard
            title="Incoming vs. Outgoing Money"
            description="Daily credit and debit comparison"
            isEmpty={series.length === 0}
          >
            <div className="h-64 w-full">
              <ResponsiveContainer width="100%" height="100%">
                <BarChart data={series}>
                  <CartesianGrid strokeDasharray="3 3" stroke="rgba(255,255,255,0.06)" />
                  <XAxis dataKey="date" stroke="#75829A" fontSize={12} />
                  <YAxis stroke="#75829A" fontSize={12} />
                  <Tooltip content={<ChartTooltip valueFormatter={(v) => `$${Number(v).toLocaleString()}`} />} />
                  <Bar dataKey="incoming" name="Incoming" fill="#22C58B" radius={[4, 4, 0, 0]} isAnimationActive={false} />
                  <Bar dataKey="outgoing" name="Outgoing" fill="#635BFF" radius={[4, 4, 0, 0]} isAnimationActive={false} />
                </BarChart>
              </ResponsiveContainer>
            </div>
          </ChartCard>
        </div>

        <div className="min-w-0 lg:col-span-6">
          <ChartCard
            title="Transaction Success Rate (%)"
            description="Commit & authorization settlement health"
            isEmpty={series.length === 0}
          >
            <div className="h-64 w-full">
              <ResponsiveContainer width="100%" height="100%">
                <LineChart data={series}>
                  <CartesianGrid strokeDasharray="3 3" stroke="rgba(255,255,255,0.06)" />
                  <XAxis dataKey="date" stroke="#75829A" fontSize={12} />
                  <YAxis domain={[92, 100]} stroke="#75829A" fontSize={12} />
                  <Tooltip content={<ChartTooltip valueFormatter={(v) => `${v}%`} />} />
                  <Line type="monotone" dataKey="successRate" name="Success %" stroke="#27C5FF" strokeWidth={2.2} dot={{ r: 3, fill: "#635BFF" }} isAnimationActive={false} />
                </LineChart>
              </ResponsiveContainer>
            </div>
          </ChartCard>
        </div>
      </div>

      {/* Revenue / Currency Breakdown + Pending Actions & Risk + System Activity */}
      <div className="mt-5 grid gap-5 lg:grid-cols-12">
        <Card className="lg:col-span-4">
          <CardHeader>
            <CardTitle>Currency Breakdown</CardTitle>
          </CardHeader>
          <CardContent className="space-y-4">
            {m.currencyDistribution.map((c) => (
              <div key={c.currency} className="space-y-1.5">
                <div className="flex items-center justify-between text-xs">
                  <span className="font-mono font-semibold text-[var(--pn-text)]">{c.currency}</span>
                  <span className="font-mono tabular-money text-[var(--pn-text-secondary)]">
                    <CurrencyAmount amountMinor={c.minor} currency={c.currency} /> ({c.share}%)
                  </span>
                </div>
                <div className="h-1.5 w-full overflow-hidden rounded-full bg-white/[0.06]">
                  <div className="h-full rounded-full" style={{ width: `${c.share}%`, backgroundColor: c.color }} />
                </div>
              </div>
            ))}
          </CardContent>
        </Card>

        <Card className="lg:col-span-4">
          <CardHeader className="flex flex-row items-center justify-between">
            <CardTitle className="flex items-center gap-2">
              <ShieldAlert className="h-4 w-4 text-[var(--pn-warning)]" /> Pending Actions &amp; Risk
            </CardTitle>
            <Link href="/dashboard/risk" className="text-xs text-[var(--pn-cyan)] hover:underline">
              Review Queue
            </Link>
          </CardHeader>
          <CardContent className="space-y-2.5">
            {risks.slice(0, 3).map((r) => (
              <div key={r.id} className="flex items-center justify-between rounded-lg border border-[var(--pn-border)] bg-[var(--pn-bg-secondary)] p-3 text-xs">
                <div className="min-w-0 pr-2">
                  <p className="truncate font-medium text-[var(--pn-text)]">{r.account_label}</p>
                  <p className="truncate font-mono text-[11px] text-[var(--pn-text-muted)]">{r.rule} • Score {r.score}/100</p>
                </div>
                <StatusBadge status={r.status} />
              </div>
            ))}
          </CardContent>
        </Card>

        <Card className="lg:col-span-4">
          <CardHeader className="flex flex-row items-center justify-between">
            <CardTitle>System &amp; Webhook Activity</CardTitle>
            <Link href="/dashboard/developers/webhooks" className="text-xs text-[var(--pn-cyan)] hover:underline">
              Inspect
            </Link>
          </CardHeader>
          <CardContent className="space-y-2.5">
            <div className="rounded-lg border border-[var(--pn-border)] bg-[var(--pn-bg-secondary)] p-3 text-xs">
              <p className="text-[var(--pn-text-secondary)]">Active Webhook Endpoints</p>
              <p className="mt-1 font-mono text-lg font-semibold text-[var(--pn-text)]">{endpoints.length}</p>
            </div>
            {notifications.slice(0, 2).map((n) => (
              <div key={n.id} className="rounded-lg border border-[var(--pn-border)] bg-[var(--pn-bg-secondary)] p-3 text-xs">
                <p className="font-medium text-[var(--pn-text)]">{n.title}</p>
                <p className="mt-0.5 line-clamp-1 text-[11px] text-[var(--pn-text-secondary)]">{n.body}</p>
              </div>
            ))}
          </CardContent>
        </Card>
      </div>

      {/* Wallet Summary + Recent Transfers */}
      <div className="mt-6 grid gap-5 lg:grid-cols-12">
        <div className="min-w-0 space-y-3 lg:col-span-5">
          <div className="flex items-center justify-between">
            <h2 className="text-sm font-semibold text-[var(--pn-text)]">Wallet Summary</h2>
            <Link href="/dashboard/wallets" className="text-xs text-[var(--pn-cyan)] hover:underline">All wallets</Link>
          </div>
          <div className="grid gap-4">
            {wallets.slice(0, 2).map((w) => (
              <BalanceCard key={w.id} wallet={w} />
            ))}
          </div>
        </div>

        <Card className="min-w-0 lg:col-span-7">
          <CardHeader className="flex flex-row items-center justify-between">
            <CardTitle>Recent Transfers</CardTitle>
            <Link href="/dashboard/transfers" className="text-xs text-[var(--pn-cyan)] hover:underline">New transfer</Link>
          </CardHeader>
          <CardContent className="divide-y divide-[var(--pn-border-subtle)]">
            {transfers.map((trf) => (
              <div key={trf.id} className="flex flex-wrap items-center justify-between gap-3 py-3 text-xs">
                <div>
                  <p className="font-medium text-[var(--pn-text)]">{trf.recipient_label || trf.to}</p>
                  <p className="font-mono text-[11px] text-[var(--pn-text-muted)]">{trf.id}</p>
                </div>
                <div className="flex items-center gap-3">
                  <CurrencyAmount amountMinor={trf.amount} currency={trf.currency} className="tabular-money" />
                  <StatusBadge status={trf.state} />
                </div>
              </div>
            ))}
          </CardContent>
        </Card>
      </div>

      {/* Recent Transactions Table */}
      <div className="mt-6 min-w-0 space-y-3">
        <div className="flex items-center justify-between">
          <h2 className="text-sm font-semibold text-[var(--pn-text)]">Recent Transactions</h2>
          <Link href="/dashboard/transactions" className="text-xs text-[var(--pn-cyan)] hover:underline">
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
              <div className="space-y-2 rounded-xl border border-[var(--pn-border)] bg-[var(--pn-surface)] p-4">
                <p className="text-[var(--pn-text-secondary)]">Amount</p>
                <p className="tabular-money text-2xl font-semibold text-[var(--pn-text)]">
                  <CurrencyAmount amountMinor={selectedTx.amount.amount} currency={selectedTx.amount.currency} includeCode />
                </p>
                <StatusBadge status={selectedTx.status || "completed"} />
              </div>
              <dl className="space-y-2.5 rounded-xl border border-[var(--pn-border)] bg-[var(--pn-surface)] p-4">
                <div>
                  <dt className="text-[var(--pn-text-muted)]">Transaction ID</dt>
                  <dd className="break-all font-mono text-[var(--pn-cyan)]">{selectedTx.transaction_id}</dd>
                </div>
                <div>
                  <dt className="text-[var(--pn-text-muted)]">Reference</dt>
                  <dd className="text-[var(--pn-text)]">{selectedTx.reference || "—"}</dd>
                </div>
                <div>
                  <dt className="text-[var(--pn-text-muted)]">Idempotency Key</dt>
                  <dd className="font-mono text-[var(--pn-text-secondary)]">{selectedTx.idempotency_key || "—"}</dd>
                </div>
              </dl>
            </div>
          )}
        </SheetContent>
      </Sheet>
    </PageFade>
  );
}
