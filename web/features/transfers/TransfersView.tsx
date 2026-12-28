"use client";

import { useState } from "react";
import { useForm } from "react-hook-form";
import { zodResolver } from "@hookform/resolvers/zod";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import type { z } from "zod";
import { transferSchema } from "@/lib/validation/schemas";
import { formatMinorUnits, parseMinorUnits } from "@/lib/formatters/money";
import { randomIdempotencyKey } from "@/lib/utils";
import { publicConfig } from "@/lib/config/env";
import { transferRepository, walletRepository } from "@/lib/repositories";
import { PageHeader } from "@/components/dashboard/PageHeader";
import { CurrencyAmount } from "@/components/dashboard/CurrencyAmount";
import { StatusBadge } from "@/components/dashboard/StatusBadge";
import { AmountInput, CurrencySelector } from "@/components/forms/FinancialInputs";
import { ActivityTimeline, ConfirmDialog, PaymentResult } from "@/components/dashboard/StateCards";
import { PageFade } from "@/components/motion/MotionPrimitives";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Input, Label } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import type { Transfer } from "@/types/paynest";
import { ArrowRight, CheckCircle2, Loader2 } from "lucide-react";
import { toast } from "sonner";

type TransferForm = z.infer<typeof transferSchema>;
const STEPS = ["Recipient", "Amount", "Review", "Confirmation", "Result"] as const;

export function TransfersView() {
  const qc = useQueryClient();
  const [step, setStep] = useState(0);
  const [confirmOpen, setConfirmOpen] = useState(false);
  const [idempotencyKey, setIdempotencyKey] = useState(() => randomIdempotencyKey());
  const [result, setResult] = useState<Transfer | null>(null);
  const [transferError, setTransferError] = useState<string | null>(null);

  const walletsQ = useQuery({ queryKey: ["wallets"], queryFn: () => walletRepository.listWallets() });
  const transfersQ = useQuery({ queryKey: ["transfers"], queryFn: () => transferRepository.listTransfers() });

  const wallets = walletsQ.data ?? [];
  const transfers = transfersQ.data ?? [];

  const form = useForm<TransferForm>({
    resolver: zodResolver(transferSchema),
    defaultValues: {
      fromWalletId: wallets[0]?.id ?? "0195f200-1000-7000-8000-000000000001",
      toWalletId: wallets[4]?.id ?? "0195f200-5000-7000-8000-000000000005",
      currency: "USD",
      amountDecimal: "125.00",
      reference: "",
    },
  });

  const fromId = form.watch("fromWalletId");
  const toId = form.watch("toWalletId");
  const currency = form.watch("currency");
  const amountDecimal = form.watch("amountDecimal");
  const srcWallet = wallets.find((w) => w.id === fromId);
  const dstWallet = wallets.find((w) => w.id === toId);

  const goToAmount = async () => {
    const ok = await form.trigger(["fromWalletId", "toWalletId"]);
    if (ok) setStep(1);
  };

  const goToReview = async () => {
    const ok = await form.trigger(["amountDecimal", "currency"]);
    if (ok) setStep(2);
  };

  const executeTransfer = async () => {
    const values = form.getValues();
    const minor = parseMinorUnits(values.amountDecimal, values.currency);
    if (!minor) return;

    setConfirmOpen(false);
    setStep(3);
    setTransferError(null);

    try {
      const created = await transferRepository.createTransfer({
        from: values.fromWalletId,
        to: values.toWalletId,
        amount: minor,
        currency: values.currency,
        idempotencyKey,
      });
      setResult(created);
      await Promise.all([
        qc.invalidateQueries({ queryKey: ["transfers"] }),
        qc.invalidateQueries({ queryKey: ["wallets"] }),
        qc.invalidateQueries({ queryKey: ["transactions"] }),
        qc.invalidateQueries({ queryKey: ["dashboard"] }),
      ]);
      setStep(4);
      toast.success(
        publicConfig.dataMode === "mock"
          ? "Demo transaction completed — no real money was moved"
          : `Transfer accepted (${created.state})`,
      );
    } catch (err) {
      setTransferError(err instanceof Error ? err.message : "Transfer failed");
      setStep(4);
    }
  };

  const resetWizard = () => {
    setResult(null);
    setTransferError(null);
    setIdempotencyKey(randomIdempotencyKey());
    setStep(0);
  };

  return (
    <PageFade>
      <PageHeader
        title="Idempotent Transfer Sagas"
        description="Multi-step wallet-to-wallet transfers executing hold placement, risk screening, and ledger capture/compensation."
        breadcrumbs={[{ label: "Paynest", href: "/dashboard" }, { label: "Transfers" }]}
      />

      {/* Stepper */}
      <div className="mb-6 grid grid-cols-5 gap-2">
        {STEPS.map((label, idx) => (
          <div
            key={label}
            className={`rounded-xl border px-3 py-2 text-center text-xs font-medium ${
              idx === step
                ? "border-[#43D9F5] bg-[#17223B] text-[#F5F7FF]"
                : idx < step
                  ? "border-[#35D6A0]/35 bg-[#35D6A0]/10 text-[#5CE8BA]"
                  : "border-slate-400/15 bg-[#0C1224] text-[#6F7F9E]"
            }`}
          >
            <span className="font-mono text-[10px]">0{idx + 1}</span>
            <p className="truncate">{label}</p>
          </div>
        ))}
      </div>

      <div className="grid gap-6 lg:grid-cols-12">
        <Card className="lg:col-span-7">
          <CardContent className="p-6">
            {step === 0 && (
              <div className="space-y-4">
                <h2 className="text-lg font-semibold text-[#F5F7FF]">Step 1: Select Source &amp; Recipient Wallets</h2>
                <div className="space-y-1.5">
                  <Label>Source Wallet</Label>
                  <Select
                    value={fromId}
                    onValueChange={(id) => {
                      form.setValue("fromWalletId", id);
                      const found = wallets.find((w) => w.id === id);
                      if (found) form.setValue("currency", found.currency);
                    }}
                  >
                    <SelectTrigger>
                      <SelectValue placeholder="Choose source wallet" />
                    </SelectTrigger>
                    <SelectContent>
                      {wallets.map((w) => (
                        <SelectItem key={w.id} value={w.id}>
                          {w.label || w.currency} ({formatMinorUnits(w.availableMinor ?? 0, w.currency)})
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                </div>

                <div className="space-y-1.5">
                  <Label htmlFor="to-wallet">Destination Wallet UUID</Label>
                  <Input
                    id="to-wallet"
                    placeholder="0195f200-5000-7000-8000-000000000005"
                    className="font-mono text-xs"
                    {...form.register("toWalletId")}
                  />
                  {form.formState.errors.toWalletId && (
                    <p className="text-xs text-[#F16D83]">{form.formState.errors.toWalletId.message}</p>
                  )}
                  <div className="flex flex-wrap gap-1.5 pt-1">
                    {wallets
                      .filter((w) => w.id !== fromId)
                      .slice(0, 3)
                      .map((w) => (
                        <button
                          key={w.id}
                          type="button"
                          onClick={() => form.setValue("toWalletId", w.id, { shouldValidate: true })}
                          className="rounded-lg border border-slate-400/20 bg-[#0C1224] px-2.5 py-1 text-[11px] text-[#9AA8C4] hover:border-[#4F8CFF] hover:text-white cursor-pointer"
                        >
                          {w.label || w.id.slice(0, 8)}
                        </button>
                      ))}
                  </div>
                </div>

                <Button type="button" onClick={goToAmount}>
                  Continue to Amount <ArrowRight className="h-4 w-4" />
                </Button>
              </div>
            )}

            {step === 1 && (
              <div className="space-y-4">
                <h2 className="text-lg font-semibold text-[#F5F7FF]">Step 2: Transfer Amount &amp; Currency</h2>
                {srcWallet && (
                  <p className="text-xs text-[#9AA8C4]">
                    Available balance:{" "}
                    <CurrencyAmount amountMinor={srcWallet.availableMinor ?? 0} currency={srcWallet.currency} className="text-[#35D6A0]" />
                  </p>
                )}
                <div className="grid gap-4 sm:grid-cols-2">
                  <div className="space-y-1.5">
                    <Label htmlFor="trf-amount">Amount</Label>
                    <AmountInput
                      id="trf-amount"
                      currency={currency}
                      value={amountDecimal}
                      onChange={(v) => form.setValue("amountDecimal", v, { shouldValidate: true })}
                    />
                    {form.formState.errors.amountDecimal && (
                      <p className="text-xs text-[#F16D83]">{form.formState.errors.amountDecimal.message}</p>
                    )}
                  </div>
                  <div className="space-y-1.5">
                    <Label>Currency</Label>
                    <CurrencySelector value={currency} onValueChange={(c) => form.setValue("currency", c)} />
                  </div>
                </div>
                <p className="text-[11px] text-[#6F7F9E]">
                  No separate transfer fee is charged by the Go Transfer service; transfers above threshold trigger manual risk review holds.
                </p>
                <div className="flex gap-2.5">
                  <Button type="button" variant="secondary" onClick={() => setStep(0)}>Back</Button>
                  <Button type="button" onClick={goToReview}>Review Transfer</Button>
                </div>
              </div>
            )}

            {step === 2 && (
              <div className="space-y-4">
                <h2 className="text-lg font-semibold text-[#F5F7FF]">Step 3: Review &amp; Idempotency Key</h2>
                <dl className="space-y-2.5 rounded-2xl border border-slate-400/15 bg-[#0C1224] p-4 text-xs">
                  <div className="flex justify-between">
                    <dt className="text-[#9AA8C4]">From Wallet</dt>
                    <dd className="font-mono text-[#F5F7FF]">{srcWallet?.label || fromId}</dd>
                  </div>
                  <div className="flex justify-between">
                    <dt className="text-[#9AA8C4]">Recipient</dt>
                    <dd className="font-mono text-[#F5F7FF]">{dstWallet?.label || toId}</dd>
                  </div>
                  <div className="flex justify-between">
                    <dt className="text-[#9AA8C4]">Transfer Amount</dt>
                    <dd className="font-mono font-semibold text-[#43D9F5]">{amountDecimal} {currency}</dd>
                  </div>
                  <div className="flex justify-between">
                    <dt className="text-[#9AA8C4]">Idempotency-Key</dt>
                    <dd className="font-mono text-[#E2E8F8]">{idempotencyKey}</dd>
                  </div>
                </dl>
                <div className="flex gap-2.5">
                  <Button type="button" variant="secondary" onClick={() => setStep(1)}>Back</Button>
                  <Button type="button" onClick={() => setConfirmOpen(true)}>
                    Initiate Transfer <CheckCircle2 className="h-4 w-4" />
                  </Button>
                </div>
              </div>
            )}

            {step === 3 && (
              <div className="flex flex-col items-center py-12 text-center">
                <Loader2 className="h-10 w-10 animate-spin text-[#43D9F5]" />
                <p className="mt-4 text-base font-semibold text-[#F5F7FF]">Orchestrating Saga Hold &amp; Risk Screening…</p>
                <p className="mt-1 text-xs text-[#9AA8C4]">Idempotency Key: {idempotencyKey}</p>
              </div>
            )}

            {step === 4 && (
              <div className="space-y-4">
                {transferError ? (
                  <PaymentResult
                    status="failed"
                    title="Transfer Rejected"
                    subtitle={transferError}
                    actions={<Button type="button" onClick={resetWizard}>Try Another Transfer</Button>}
                  />
                ) : result ? (
                  <>
                    <PaymentResult
                      status={result.state === "completed" ? "success" : result.state === "failed" || result.state === "reversed" ? "failed" : "pending"}
                      title={
                        result.state === "in_review"
                          ? "Transfer Held for Risk Review"
                          : `Transfer ${result.state.replace(/_/g, " ")}`
                      }
                      subtitle={`Moved ${formatMinorUnits(result.amount, result.currency)} between wallets.`}
                      reference={`Transfer ID: ${result.id}`}
                      demoNotice={
                        result.source === "demo"
                          ? "Demo transaction completed — no real money was moved."
                          : undefined
                      }
                      actions={<Button type="button" onClick={resetWizard}>Start New Transfer</Button>}
                    />
                    {result.steps && <ActivityTimeline steps={result.steps} />}
                  </>
                ) : null}
              </div>
            )}
          </CardContent>
        </Card>

        {/* Saga tracker */}
        <Card className="lg:col-span-5">
          <CardHeader>
            <CardTitle>Recent Transfer Sagas</CardTitle>
          </CardHeader>
          <CardContent className="space-y-3">
            {transfers.map((trf) => (
              <div key={trf.id} className="rounded-xl border border-slate-400/15 bg-[#0C1224] p-3 text-xs">
                <div className="flex items-center justify-between gap-2">
                  <span className="font-medium text-[#F5F7FF]">{trf.recipient_label || trf.to.slice(0, 12)}</span>
                  <StatusBadge status={trf.state} />
                </div>
                <div className="mt-1.5 flex items-center justify-between text-[11px] text-[#9AA8C4]">
                  <span className="font-mono text-[#43D9F5]">
                    <CurrencyAmount amountMinor={trf.amount} currency={trf.currency} />
                  </span>
                  <Badge variant="outline" className="font-mono text-[10px]">
                    {trf.source === "live" ? "LIVE" : "DEMO"}
                  </Badge>
                </div>
              </div>
            ))}
          </CardContent>
        </Card>
      </div>

      <ConfirmDialog
        open={confirmOpen}
        onOpenChange={setConfirmOpen}
        title="Confirm Transfer Submission"
        description={`Execute ${amountDecimal} ${currency} transfer with Idempotency-Key ${idempotencyKey}?`}
        confirmLabel="Authorize & Execute"
        onConfirm={executeTransfer}
      />
    </PageFade>
  );
}
