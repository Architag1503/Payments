"use client";

import Link from "next/link";
import { useState } from "react";
import { useForm } from "react-hook-form";
import { zodResolver } from "@hookform/resolvers/zod";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import type { z } from "zod";
import { depositSchema } from "@/lib/validation/schemas";
import { BACKEND_CURRENCIES, parseMinorUnits } from "@/lib/formatters/money";
import { randomIdempotencyKey } from "@/lib/utils";
import { assetRepository, transactionRepository, walletRepository } from "@/lib/repositories";
import { publicConfig } from "@/lib/config/env";
import { PageHeader } from "@/components/dashboard/PageHeader";
import { BalanceCard } from "@/components/dashboard/BalanceCard";
import { CurrencyAmount } from "@/components/dashboard/CurrencyAmount";
import { StatusBadge } from "@/components/dashboard/StatusBadge";
import { TransactionTable } from "@/components/tables/TransactionTable";
import { AmountInput, CurrencySelector } from "@/components/forms/FinancialInputs";
import { FeatureComingSoon, LoadingSkeleton } from "@/components/dashboard/StateCards";
import { PageFade } from "@/components/motion/MotionPrimitives";
import { Button } from "@/components/ui/button";
import { Badge } from "@/components/ui/badge";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input, Label } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import type { AssetCategory, LedgerEntry } from "@/types/paynest";
import { ArrowDownLeft, ArrowLeftRight, FileUp, Lock, Plus, Trash2 } from "lucide-react";
import { toast } from "sonner";

type DepositForm = z.infer<typeof depositSchema>;

export function WalletView() {
  const qc = useQueryClient();
  const [depositOpen, setDepositOpen] = useState(false);
  const [newWalletOpen, setNewWalletOpen] = useState(false);
  const [newCurrency, setNewCurrency] = useState<string>("USD");
  const [selectedTx, setSelectedTx] = useState<LedgerEntry | null>(null);
  const [assetCategory, setAssetCategory] = useState<AssetCategory>("receipts");
  const [assetResourceId, setAssetResourceId] = useState("STL-2026-9841");
  const [uploading, setUploading] = useState(false);

  const walletsQ = useQuery({ queryKey: ["wallets"], queryFn: () => walletRepository.listWallets() });
  const txQ = useQuery({ queryKey: ["transactions"], queryFn: () => transactionRepository.listTransactions() });
  const assetsQ = useQuery({ queryKey: ["assets"], queryFn: () => assetRepository.listAssets() });

  const wallets = walletsQ.data ?? [];
  const txs = txQ.data ?? [];
  const assets = assetsQ.data ?? [];

  const form = useForm<DepositForm>({
    resolver: zodResolver(depositSchema),
    defaultValues: {
      walletId: wallets[0]?.id ?? "0195f200-1000-7000-8000-000000000001",
      currency: "USD",
      amountDecimal: "250.00",
      reference: "",
    },
  });

  const handleOpenDeposit = (walletId: string, currency: string) => {
    form.reset({ walletId, currency, amountDecimal: "250.00", reference: "" });
    setDepositOpen(true);
  };

  const submitDeposit = async (values: DepositForm) => {
    const minor = parseMinorUnits(values.amountDecimal, values.currency);
    if (!minor) return;
    try {
      const res = await walletRepository.deposit(
        values.walletId,
        minor,
        values.currency,
        randomIdempotencyKey(),
      );
      await Promise.all([
        qc.invalidateQueries({ queryKey: ["wallets"] }),
        qc.invalidateQueries({ queryKey: ["transactions"] }),
        qc.invalidateQueries({ queryKey: ["dashboard"] }),
      ]);
      setDepositOpen(false);
      toast.success(
        publicConfig.dataMode === "mock"
          ? `Demo deposit credited (${res.transaction_id}) — no real money moved`
          : `Deposit settled: ${res.transaction_id}`,
      );
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Deposit failed");
    }
  };

  const createWallet = async () => {
    try {
      const w = await walletRepository.createWallet(newCurrency);
      await qc.invalidateQueries({ queryKey: ["wallets"] });
      setNewWalletOpen(false);
      toast.success(`Opened ${w.currency} wallet (${w.id})`);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Unable to create wallet");
    }
  };

  const handleFileUpload = async (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    if (!file) return;
    setUploading(true);
    try {
      await assetRepository.uploadAsset({
        category: assetCategory,
        resourceId: assetResourceId || "general",
        file,
      });
      await qc.invalidateQueries({ queryKey: ["assets"] });
      toast.success(`Stored ${file.name} metadata cleanly`);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Asset upload failed");
    } finally {
      setUploading(false);
      e.target.value = "";
    }
  };

  if (walletsQ.isLoading) return <LoadingSkeleton rows={4} />;

  return (
    <PageFade>
      <PageHeader
        title="Your money, organized."
        description="Manage currency wallets, idempotent settlement deposits, balanced ledger entries, and private payment documents."
        breadcrumbs={[{ label: "Paynest", href: "/dashboard" }, { label: "Wallets" }]}
        actions={
          <>
            <Button type="button" variant="secondary" size="sm" onClick={() => setNewWalletOpen(true)}>
              <Plus className="h-4 w-4" /> Open Wallet
            </Button>
            <Button
              type="button"
              size="sm"
              onClick={() =>
                handleOpenDeposit(wallets[0]?.id ?? "", wallets[0]?.currency ?? "USD")
              }
              disabled={wallets.length === 0}
            >
              <ArrowDownLeft className="h-4 w-4" /> Deposit Funds
            </Button>
          </>
        }
      />

      <FeatureComingSoon
        moduleName="Wallet Holds (Hold / Capture / Release)"
        backendStatus="Internal gRPC HoldService Only"
        notes="The Go backend executes holds, captures, and releases over internal mTLS gRPC during Transfer Sagas rather than direct public HTTP endpoints. Held breakdowns shown in mock wallets reflect demo escrow reservations."
      />

      {/* Wallets grid */}
      <div className="grid gap-5 md:grid-cols-2 xl:grid-cols-3">
        {wallets.map((w) => (
          <BalanceCard
            key={w.id}
            wallet={w}
            actionSlot={
              <div className="flex w-full items-center justify-between gap-2">
                <Button
                  type="button"
                  size="sm"
                  variant="secondary"
                  onClick={() => handleOpenDeposit(w.id, w.currency)}
                >
                  <ArrowDownLeft className="h-3.5 w-3.5" /> Deposit
                </Button>
                <Button asChild size="sm" variant="ghost">
                  <Link href={`/dashboard/transfers?from=${w.id}`}>
                    <ArrowLeftRight className="h-3.5 w-3.5" /> Transfer
                  </Link>
                </Button>
              </div>
            }
          />
        ))}
      </div>

      {/* Private Payment Assets Vault */}
      <Card className="mt-8">
        <CardHeader className="flex flex-col gap-3 border-b border-[var(--pn-border-subtle)] sm:flex-row sm:items-center sm:justify-between">
          <div>
            <CardTitle className="flex items-center gap-2">
              <Lock className="h-4 w-4 text-[var(--pn-cyan)]" /> Private Payment Assets (`payment-assets`)
            </CardTitle>
            <CardDescription>
              Backed by private Neon Object Storage (`/v1/assets`) with MIME/size validation &amp; presigned URLs.
            </CardDescription>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <Select value={assetCategory} onValueChange={(v) => setAssetCategory(v as AssetCategory)}>
              <SelectTrigger className="h-8 w-40 text-xs">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="receipts">receipts/</SelectItem>
                <SelectItem value="invoices">invoices/</SelectItem>
                <SelectItem value="disputes">disputes/</SelectItem>
                <SelectItem value="merchant-documents">merchant-documents/</SelectItem>
                <SelectItem value="attachments">attachments/</SelectItem>
              </SelectContent>
            </Select>
            <Input
              value={assetResourceId}
              onChange={(e) => setAssetResourceId(e.target.value)}
              placeholder="Resource ID"
              className="h-8 w-36 font-mono text-xs"
            />
            <label className="inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-lg border border-[var(--pn-border-strong)] bg-[var(--pn-surface-elevated)] px-3 text-xs font-medium text-[var(--pn-text)] hover:border-white/30">
              <FileUp className="h-3.5 w-3.5 text-[var(--pn-cyan)]" />
              <span>{uploading ? "Uploading…" : "Upload Document"}</span>
              <input type="file" className="hidden" onChange={handleFileUpload} disabled={uploading} />
            </label>
          </div>
        </CardHeader>
        <CardContent className="divide-y divide-[var(--pn-border-subtle)]">
          {assets.map((a) => (
            <div key={a.id} className="flex flex-wrap items-center justify-between gap-3 py-3 text-xs">
              <div>
                <p className="font-medium text-[var(--pn-text)]">{a.filename}</p>
                <p className="font-mono text-[11px] text-[var(--pn-text-muted)]">{a.object_key}</p>
              </div>
              <div className="flex items-center gap-3">
                <Badge variant="outline" className="font-mono">{a.category}</Badge>
                <StatusBadge status={a.status} />
                <span className="font-mono text-[var(--pn-text-secondary)]">{(a.size_bytes / 1024).toFixed(1)} KB</span>
                <Button
                  type="button"
                  size="icon"
                  variant="ghost"
                  aria-label={`Delete ${a.filename}`}
                  onClick={async () => {
                    await assetRepository.deleteAsset(a.id);
                    await qc.invalidateQueries({ queryKey: ["assets"] });
                    toast.success("Asset removed");
                  }}
                >
                  <Trash2 className="h-3.5 w-3.5 text-[var(--pn-danger)]" />
                </Button>
              </div>
            </div>
          ))}
        </CardContent>
      </Card>

      {/* Wallet Activity */}
      <div className="mt-8 space-y-3">
        <h2 className="text-base font-semibold text-[var(--pn-text)]">Ledger Activity</h2>
        <TransactionTable entries={txs} onSelect={setSelectedTx} />
      </div>

      {/* Deposit Modal */}
      <Dialog open={depositOpen} onOpenChange={setDepositOpen}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>Deposit Funds to Wallet</DialogTitle>
            <DialogDescription>
              Posts an idempotent double-entry credit transaction using integer minor units.
            </DialogDescription>
          </DialogHeader>
          <form onSubmit={form.handleSubmit(submitDeposit)} className="space-y-4">
            <div className="space-y-1.5">
              <Label>Target Wallet</Label>
              <Select
                value={form.watch("walletId")}
                onValueChange={(id) => {
                  form.setValue("walletId", id);
                  const found = wallets.find((w) => w.id === id);
                  if (found) form.setValue("currency", found.currency);
                }}
              >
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
            <div className="space-y-1.5">
              <Label htmlFor="dep-amount">Amount ({form.watch("currency")})</Label>
              <AmountInput
                id="dep-amount"
                currency={form.watch("currency")}
                value={form.watch("amountDecimal")}
                onChange={(v) => form.setValue("amountDecimal", v, { shouldValidate: true })}
              />
              {form.formState.errors.amountDecimal && (
                <p className="text-xs text-[#F16D83]">{form.formState.errors.amountDecimal.message}</p>
              )}
            </div>
            <div className="flex justify-end gap-2 pt-2">
              <Button type="button" variant="ghost" onClick={() => setDepositOpen(false)}>Cancel</Button>
              <Button type="submit" disabled={form.formState.isSubmitting}>Confirm Deposit</Button>
            </div>
          </form>
        </DialogContent>
      </Dialog>

      {/* Open Wallet Modal */}
      <Dialog open={newWalletOpen} onOpenChange={setNewWalletOpen}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>Open New Currency Wallet</DialogTitle>
            <DialogDescription>
              Backend enforces one wallet per user per ISO 4217 currency (`USD`, `EUR`, `GBP`, `JPY`, `KWD`).
            </DialogDescription>
          </DialogHeader>
          <div className="space-y-4">
            <CurrencySelector
              value={newCurrency}
              onValueChange={setNewCurrency}
              currencies={BACKEND_CURRENCIES as unknown as string[]}
            />
            <div className="flex justify-end gap-2">
              <Button type="button" variant="ghost" onClick={() => setNewWalletOpen(false)}>Cancel</Button>
              <Button type="button" onClick={createWallet}>Create Wallet</Button>
            </div>
          </div>
        </DialogContent>
      </Dialog>

      {/* Entry Inspector Drawer */}
      <Sheet open={!!selectedTx} onOpenChange={(o) => !o && setSelectedTx(null)}>
        <SheetContent>
          <SheetHeader>
            <SheetTitle>Ledger Transaction Details</SheetTitle>
            <SheetDescription>Balanced double-entry record</SheetDescription>
          </SheetHeader>
          {selectedTx && (
            <div className="space-y-4 text-xs">
              <div className="rounded-xl border border-slate-400/15 bg-[#111A30] p-4 space-y-1.5">
                <p className="text-[#9AA8C4]">Amount</p>
                <p className="text-2xl font-semibold text-[#F5F7FF]">
                  <CurrencyAmount amountMinor={selectedTx.amount.amount} currency={selectedTx.amount.currency} includeCode />
                </p>
                <StatusBadge status={selectedTx.status || "completed"} />
              </div>
              <div className="space-y-2 rounded-xl border border-slate-400/15 bg-[#111A30] p-4">
                <p><span className="text-[#6F7F9E]">Transaction ID:</span> <span className="font-mono text-[#43D9F5]">{selectedTx.transaction_id}</span></p>
                <p><span className="text-[#6F7F9E]">Idempotency Key:</span> <span className="font-mono">{selectedTx.idempotency_key || "—"}</span></p>
                <p><span className="text-[#6F7F9E]">Description:</span> {selectedTx.description}</p>
              </div>
            </div>
          )}
        </SheetContent>
      </Sheet>
    </PageFade>
  );
}
