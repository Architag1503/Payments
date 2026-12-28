"use client";

import Link from "next/link";
import { useState } from "react";
import { AuthSplitFrame } from "@/components/forms/AuthSplitFrame";
import { Button } from "@/components/ui/button";
import { Badge } from "@/components/ui/badge";
import { CurrencySelector } from "@/components/forms/FinancialInputs";
import { BACKEND_CURRENCIES } from "@/lib/formatters/money";
import { walletRepository } from "@/lib/repositories";
import { ArrowRight, CheckCircle2 } from "lucide-react";
import { toast } from "sonner";

export default function OnboardingPage() {
  const [step, setStep] = useState(1);
  const [currency, setCurrency] = useState("USD");
  const [createdWalletId, setCreatedWalletId] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const openFirstWallet = async () => {
    setBusy(true);
    try {
      const w = await walletRepository.createWallet(currency);
      setCreatedWalletId(w.id);
      toast.success(`Opened ${w.currency} wallet`);
      setStep(3);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Could not open wallet");
    } finally {
      setBusy(false);
    }
  };

  const progressPct = Math.round((step / 3) * 100);

  return (
    <AuthSplitFrame
      title="Workspace Onboarding"
      subtitle="Verify your environment mode, open your primary treasury wallet, and launch Paynest."
    >
      <div className="space-y-5">
        <div className="space-y-2">
          <div className="flex items-center justify-between text-xs text-[var(--pn-text-secondary)]">
            <span className="font-mono">Step {step} of 3</span>
            <Badge variant="cyan" className="font-mono">GUIDED SETUP</Badge>
          </div>
          <div className="h-1.5 w-full overflow-hidden rounded-full bg-white/[0.08]" role="progressbar" aria-valuenow={progressPct} aria-valuemin={0} aria-valuemax={100}>
            <div
              className="h-full bg-[var(--pn-primary)] transition-all duration-200"
              style={{ width: `${progressPct}%` }}
            />
          </div>
        </div>

        {step === 1 && (
          <div className="space-y-4">
            <h2 className="text-base font-semibold text-[var(--pn-text)]">1. Review Environment Mode</h2>
            <p className="text-xs leading-relaxed text-[var(--pn-text-secondary)]">
              Your Paynest workspace reads <code className="font-mono text-[var(--pn-cyan)]">NEXT_PUBLIC_DATA_MODE</code> cleanly via BFF routes without exposing backend database or storage credentials.
            </p>
            <Button type="button" className="w-full" onClick={() => setStep(2)}>
              Continue to Wallet Setup <ArrowRight className="h-4 w-4" />
            </Button>
          </div>
        )}

        {step === 2 && (
          <div className="space-y-4">
            <h2 className="text-base font-semibold text-[var(--pn-text)]">2. Open Primary Wallet</h2>
            <p className="text-xs text-[var(--pn-text-secondary)]">
              Select a backend-supported currency (USD, EUR, GBP, JPY, or KWD) for your ledger wallet.
            </p>
            <CurrencySelector
              value={currency}
              onValueChange={setCurrency}
              currencies={BACKEND_CURRENCIES as unknown as string[]}
            />
            <Button type="button" className="w-full" onClick={openFirstWallet} disabled={busy}>
              {busy ? "Provisioning…" : `Create ${currency} Wallet`}
            </Button>
          </div>
        )}

        {step === 3 && (
          <div className="space-y-4 text-center">
            <CheckCircle2 className="mx-auto h-10 w-10 text-[var(--pn-success)]" />
            <h2 className="text-lg font-semibold text-[var(--pn-text)]">Workspace Ready</h2>
            {createdWalletId && (
              <p className="rounded-lg border border-[var(--pn-border)] bg-[var(--pn-bg-secondary)] px-3 py-1.5 font-mono text-xs text-[var(--pn-cyan)]">
                Wallet ID: {createdWalletId}
              </p>
            )}
            <Button asChild className="w-full">
              <Link href="/dashboard">Enter Financial Command Center</Link>
            </Button>
          </div>
        )}
      </div>
    </AuthSplitFrame>
  );
}
