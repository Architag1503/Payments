"use client";

import { useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { PageHeader } from "@/components/dashboard/PageHeader";
import { TransactionTable } from "@/components/tables/TransactionTable";
import { CurrencyAmount } from "@/components/dashboard/CurrencyAmount";
import { StatusBadge } from "@/components/dashboard/StatusBadge";
import { ExportButton } from "@/components/dashboard/ActionButtons";
import { ActivityTimeline, LoadingSkeleton } from "@/components/dashboard/StateCards";
import { CurrencySelector, FilterBar, SearchInput } from "@/components/forms/FinancialInputs";
import { PageFade } from "@/components/motion/MotionPrimitives";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { DISPLAY_CURRENCIES, parseMinorUnits } from "@/lib/formatters/money";
import { transactionRepository, walletRepository } from "@/lib/repositories";
import type { LedgerEntry } from "@/types/paynest";
import { Input } from "@/components/ui/input";
import { toast } from "sonner";

export function TransactionsView() {
  const [search, setSearch] = useState("");
  const [currency, setCurrency] = useState("ALL");
  const [status, setStatus] = useState("ALL");
  const [direction, setDirection] = useState("ALL");
  const [minAmount, setMinAmount] = useState("");
  const [selected, setSelected] = useState<LedgerEntry | null>(null);
  const [exporting, setExporting] = useState(false);

  const txQ = useQuery({ queryKey: ["transactions"], queryFn: () => transactionRepository.listTransactions() });
  const walletsQ = useQuery({ queryKey: ["wallets"], queryFn: () => walletRepository.listWallets() });

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    return (txQ.data ?? []).filter((e) => {
      if (currency !== "ALL" && e.amount.currency !== currency) return false;
      if (status !== "ALL" && (e.status || "completed") !== status) return false;
      if (direction !== "ALL" && e.direction !== direction) return false;
      if (minAmount.trim()) {
        const minMinor = parseMinorUnits(minAmount, e.amount.currency);
        if (minMinor !== null && e.amount.amount < minMinor) return false;
      }
      if (q) {
        const hay = `${e.transaction_id} ${e.reference || ""} ${e.description || ""} ${e.idempotency_key || ""}`.toLowerCase();
        if (!hay.includes(q)) return false;
      }
      return true;
    });
  }, [txQ.data, search, currency, status, direction, minAmount]);

  const handleExport = async () => {
    setExporting(true);
    try {
      const walletId = walletsQ.data?.[0]?.id ?? "";
      const today = new Date().toISOString().slice(0, 10);
      const from = "2026-01-01";
      const csv = await transactionRepository.exportStatementCsv(walletId, from, today);
      const blob = new Blob([csv], { type: "text/csv;charset=utf-8" });
      const url = URL.createObjectURL(blob);
      const a = document.createElement("a");
      a.href = url;
      a.download = `paynest-statement-${today}.csv`;
      a.click();
      URL.revokeObjectURL(url);
      toast.success("Statement CSV downloaded");
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Export failed");
    } finally {
      setExporting(false);
    }
  };

  if (txQ.isLoading) return <LoadingSkeleton rows={6} />;

  return (
    <PageFade>
      <PageHeader
        title="Transactions Explorer"
        description="Filter, sort, inspect ledger postings, and stream CSV wallet statements."
        breadcrumbs={[{ label: "Paynest", href: "/dashboard" }, { label: "Transactions" }]}
        actions={<ExportButton onExport={handleExport} loading={exporting} label="Export Statement CSV" />}
      />

      <FilterBar className="mb-5">
        <SearchInput
          value={search}
          onChange={setSearch}
          placeholder="Search TX ID, reference, idempotency key…"
          className="min-w-[240px] flex-1"
        />
        <div className="w-40">
          <CurrencySelector
            value={currency}
            onValueChange={setCurrency}
            currencies={["ALL", ...DISPLAY_CURRENCIES]}
            ariaLabel="Filter currency"
          />
        </div>
        <Select value={direction} onValueChange={setDirection}>
          <SelectTrigger className="w-32" aria-label="Filter type">
            <SelectValue placeholder="Type" />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value="ALL">All Types</SelectItem>
            <SelectItem value="credit">Credit</SelectItem>
            <SelectItem value="debit">Debit</SelectItem>
          </SelectContent>
        </Select>
        <Select value={status} onValueChange={setStatus}>
          <SelectTrigger className="w-36" aria-label="Filter status">
            <SelectValue placeholder="Status" />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value="ALL">All Statuses</SelectItem>
            <SelectItem value="completed">Completed</SelectItem>
            <SelectItem value="pending">Pending</SelectItem>
            <SelectItem value="failed">Failed</SelectItem>
          </SelectContent>
        </Select>
        <Input
          value={minAmount}
          onChange={(e) => setMinAmount(e.target.value)}
          placeholder="Min amount"
          aria-label="Minimum amount filter"
          className="w-32 font-mono text-xs"
        />
      </FilterBar>

      <TransactionTable entries={filtered} onSelect={setSelected} />

      <Sheet open={!!selected} onOpenChange={(o) => !o && setSelected(null)}>
        <SheetContent>
          <SheetHeader>
            <SheetTitle>Transaction Ledger Drawer</SheetTitle>
            <SheetDescription>Complete transaction metadata and audit timeline</SheetDescription>
          </SheetHeader>
          {selected && (
            <div className="space-y-5 overflow-y-auto pr-1 text-xs">
              <div className="rounded-2xl border border-slate-400/15 bg-[#111A30] p-4 space-y-2">
                <div className="flex items-center justify-between">
                  <span className="text-[#9AA8C4]">{selected.reference || "Ledger Record"}</span>
                  <StatusBadge status={selected.status || "completed"} />
                </div>
                <p className="text-2xl font-semibold text-[#F5F7FF]">
                  <CurrencyAmount amountMinor={selected.amount.amount} currency={selected.amount.currency} includeCode />
                </p>
              </div>

              <dl className="space-y-2.5 rounded-2xl border border-slate-400/15 bg-[#111A30] p-4">
                <div>
                  <dt className="text-[#6F7F9E]">Transaction UUID</dt>
                  <dd className="font-mono text-[#43D9F5] break-all">{selected.transaction_id}</dd>
                </div>
                <div>
                  <dt className="text-[#6F7F9E]">Idempotency Key</dt>
                  <dd className="font-mono text-[#F5F7FF]">{selected.idempotency_key || "—"}</dd>
                </div>
                <div>
                  <dt className="text-[#6F7F9E]">Related Transfer</dt>
                  <dd className="font-mono text-[#E2E8F8]">{selected.related_transfer_id || "Direct Wallet Entry"}</dd>
                </div>
                <div>
                  <dt className="text-[#6F7F9E]">Balanced Posting Check</dt>
                  <dd className="text-[#35D6A0]">SUM(debit - credit) = 0 verified at COMMIT</dd>
                </div>
              </dl>

              <div>
                <h4 className="mb-3 font-semibold text-[#F5F7FF]">Status Timeline</h4>
                <ActivityTimeline
                  steps={[
                    { name: "initiated", status: "done", timestamp: selected.created_at.slice(11, 19) + "Z", detail: "Request accepted with idempotency fingerprint" },
                    { name: "ledger_posted", status: selected.status === "failed" ? "failed" : "done", timestamp: selected.created_at.slice(11, 19) + "Z", detail: selected.description || "Double-entry ledger rows written" },
                  ]}
                />
              </div>
            </div>
          )}
        </SheetContent>
      </Sheet>
    </PageFade>
  );
}
