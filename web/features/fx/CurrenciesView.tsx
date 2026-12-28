"use client";

import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { BACKEND_CURRENCIES, CURRENCY_META, DISPLAY_CURRENCIES, parseMinorUnits } from "@/lib/formatters/money";
import { SEED_DEV_RATES } from "@/mocks";
import { fxRepository } from "@/lib/repositories";
import { PageHeader } from "@/components/dashboard/PageHeader";
import { CurrencyAmount } from "@/components/dashboard/CurrencyAmount";
import { AmountInput, CurrencySelector } from "@/components/forms/FinancialInputs";
import { PageFade } from "@/components/motion/MotionPrimitives";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Label } from "@/components/ui/input";
import type { FXQuote } from "@/types/paynest";
import { Clock, RefreshCw } from "lucide-react";
import { toast } from "sonner";

export function CurrenciesView() {
  const qc = useQueryClient();
  const [fromCur, setFromCur] = useState("USD");
  const [toCur, setToCur] = useState("EUR");
  const [amountDecimal, setAmountDecimal] = useState("100.00");
  const [activeQuote, setActiveQuote] = useState<FXQuote | null>(null);
  const [secondsLeft, setSecondsLeft] = useState(0);
  const [busy, setBusy] = useState(false);

  const historyQ = useQuery({ queryKey: ["fx-history"], queryFn: () => fxRepository.listConversions() });

  useEffect(() => {
    if (!activeQuote) {
      setSecondsLeft(0);
      return;
    }
    const update = () => {
      const diff = Math.max(0, Math.floor((new Date(activeQuote.expires_at).getTime() - Date.now()) / 1000));
      setSecondsLeft(diff);
    };
    update();
    const timer = setInterval(update, 1000);
    return () => clearInterval(timer);
  }, [activeQuote]);

  const requestQuote = async () => {
    const minor = parseMinorUnits(amountDecimal, fromCur);
    if (!minor || minor <= 0) {
      toast.error("Enter a positive amount in valid minor units");
      return;
    }
    setBusy(true);
    try {
      const quote = await fxRepository.createQuote({ from: fromCur, to: toCur, sell_amount: minor });
      setActiveQuote(quote);
      toast.success(`Quote locked @ ${quote.rate}`);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Unable to price FX quote");
    } finally {
      setBusy(false);
    }
  };

  const executeConversion = async () => {
    if (!activeQuote || secondsLeft <= 0) {
      toast.error("Quote expired — request a new quote");
      return;
    }
    setBusy(true);
    try {
      const converted = await fxRepository.convertQuote(activeQuote);
      setActiveQuote(null);
      await qc.invalidateQueries({ queryKey: ["fx-history"] });
      toast.success(`Converted FX quote (${converted.transaction_id})`);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Conversion failed");
    } finally {
      setBusy(false);
    }
  };

  return (
    <PageFade>
      <PageHeader
        title="Multi-Currency & FX Conversions"
        description="Fixed-point currency conversion calculator with expiring quotes and basis-point fee allocation."
        breadcrumbs={[{ label: "Paynest", href: "/dashboard" }, { label: "Currencies" }]}
      />

      <div className="grid gap-6 lg:grid-cols-12">
        {/* Calculator */}
        <Card className="lg:col-span-6">
          <CardHeader>
            <div className="flex items-center justify-between">
              <CardTitle>FX Quote Calculator</CardTitle>
              <Badge variant="warning" className="font-mono text-[10px]">DEV / DEMO RATES</Badge>
            </div>
            <CardDescription>
              Calls POST /v1/fx/quotes in live API mode, or fixed devrates.json in demo mode.
            </CardDescription>
          </CardHeader>
          <CardContent className="space-y-4">
            <div className="grid gap-4 sm:grid-cols-2">
              <div className="space-y-1.5">
                <Label>Sell Currency</Label>
                <CurrencySelector
                  value={fromCur}
                  onValueChange={(v) => {
                    setFromCur(v);
                    setActiveQuote(null);
                  }}
                />
              </div>
              <div className="space-y-1.5">
                <Label>Buy Currency</Label>
                <CurrencySelector
                  value={toCur}
                  onValueChange={(v) => {
                    setToCur(v);
                    setActiveQuote(null);
                  }}
                />
              </div>
            </div>

            <div className="space-y-1.5">
              <Label htmlFor="fx-amt">Sell Amount ({fromCur})</Label>
              <AmountInput
                id="fx-amt"
                currency={fromCur}
                value={amountDecimal}
                onChange={(v) => {
                  setAmountDecimal(v);
                  setActiveQuote(null);
                }}
              />
            </div>

            <div className="flex gap-2.5">
              <Button type="button" onClick={requestQuote} disabled={busy || fromCur === toCur}>
                <RefreshCw className="h-4 w-4" /> Get Expiring Quote
              </Button>
            </div>

            {activeQuote && (
              <div className="rounded-2xl border border-[#43D9F5]/35 bg-[#0C1224] p-4 space-y-3 text-xs">
                <div className="flex items-center justify-between">
                  <span className="font-semibold text-[#F5F7FF]">Locked Quote ({activeQuote.source?.toUpperCase()})</span>
                  <span className="inline-flex items-center gap-1 font-mono text-[#F5B95B]">
                    <Clock className="h-3.5 w-3.5" /> {secondsLeft}s left
                  </span>
                </div>
                <div className="grid grid-cols-2 gap-2">
                  <div>
                    <p className="text-[#6F7F9E]">You Receive</p>
                    <p className="text-lg font-semibold text-[#35D6A0]">
                      <CurrencyAmount amountMinor={activeQuote.buy.amount} currency={activeQuote.buy.currency} includeCode />
                    </p>
                  </div>
                  <div>
                    <p className="text-[#6F7F9E]">Rate / Fee</p>
                    <p className="font-mono text-[#F5F7FF]">1 {fromCur} = {activeQuote.rate} {toCur}</p>
                    <p className="font-mono text-[#9AA8C4]">
                      Fee: <CurrencyAmount amountMinor={activeQuote.fee.amount} currency={activeQuote.fee.currency} />
                    </p>
                  </div>
                </div>
                <Button type="button" className="w-full" onClick={executeConversion} disabled={busy || secondsLeft <= 0}>
                  Execute Conversion (Idempotent)
                </Button>
              </div>
            )}
          </CardContent>
        </Card>

        {/* Supported Currencies */}
        <Card className="lg:col-span-6">
          <CardHeader>
            <CardTitle>Supported Ledger Currencies</CardTitle>
            <CardDescription>Minor-unit exponents defined in backend internal/fx/convert.go</CardDescription>
          </CardHeader>
          <CardContent className="space-y-3">
            <div className="grid grid-cols-2 gap-3 sm:grid-cols-3">
              {DISPLAY_CURRENCIES.map((code) => {
                const meta = CURRENCY_META[code];
                const isBackend = (BACKEND_CURRENCIES as readonly string[]).includes(code);
                return (
                  <div key={code} className="rounded-xl border border-slate-400/15 bg-[#0C1224] p-3 text-xs">
                    <div className="flex items-center justify-between">
                      <span className="font-mono font-semibold text-[#F5F7FF]">{code}</span>
                      <Badge variant={isBackend ? "success" : "warning"} className="text-[10px]">
                        {isBackend ? "LIVE" : "DEMO"}
                      </Badge>
                    </div>
                    <p className="mt-1 text-[#9AA8C4]">{meta.name}</p>
                    <p className="mt-1 font-mono text-[10px] text-[#6F7F9E]">Exponent: {meta.exponent} dp</p>
                  </div>
                );
              })}
            </div>

            <div className="rounded-xl border border-slate-400/10 bg-[#0C1224] p-3 text-xs">
              <p className="mb-2 font-medium text-[#9AA8C4]">Reference Pair Rates (Demonstration)</p>
              <div className="grid grid-cols-2 gap-2 font-mono text-[11px] sm:grid-cols-3">
                {Object.entries(SEED_DEV_RATES).slice(0, 6).map(([pair, rate]) => (
                  <div key={pair} className="flex justify-between text-[#E2E8F8]">
                    <span className="text-[#6F7F9E]">{pair}</span>
                    <span>{rate}</span>
                  </div>
                ))}
              </div>
            </div>
          </CardContent>
        </Card>
      </div>

      {/* Conversion History */}
      <Card className="mt-6">
        <CardHeader>
          <CardTitle>Conversion History</CardTitle>
        </CardHeader>
        <CardContent className="divide-y divide-slate-400/10">
          {(historyQ.data ?? []).map((q) => (
            <div key={q.id} className="flex flex-wrap items-center justify-between gap-3 py-3 text-xs">
              <div>
                <p className="font-medium text-[#F5F7FF]">
                  <CurrencyAmount amountMinor={q.sell.amount} currency={q.sell.currency} includeCode /> {" -> "}
                  <CurrencyAmount amountMinor={q.buy.amount} currency={q.buy.currency} includeCode />
                </p>
                <p className="font-mono text-[11px] text-[#6F7F9E]">Rate {q.rate} • TX {q.transaction_id || "quoted"}</p>
              </div>
              <Badge variant={q.source === "live" ? "success" : "warning"}>
                {q.source === "live" ? "LIVE" : "DEMO DATA"}
              </Badge>
            </div>
          ))}
        </CardContent>
      </Card>
    </PageFade>
  );
}
