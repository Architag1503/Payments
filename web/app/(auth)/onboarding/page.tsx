"use client";

import Link from "next/link";
import { useState } from "react";
import { AuthSplitFrame } from "@/components/forms/AuthSplitFrame";
import { Button } from "@/components/ui/button";
import { Badge } from "@/components/ui/badge";
import { CurrencySelector } from "@/components/forms/FinancialInputs";
import { BACKEND_CURRENCIES } from "@/lib/formatters/money";
import { walletRepository } from "@/lib/repositories";
import { CheckCircle2, ArrowRight } from "lucide-react";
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

  return (
    <AuthSplitFrame
      title="Workspace Onboarding"
      subtitle="Verify your environment mode, open your primary treasury wallet, and launch Paynest."
    >
      <div className="space-y-5">
        <div className="flex items-center justify-between text-xs text-[#9AA8C4]">
          <span>Step {step} of 3</span>
          <Badge variant="cyan" className="font-mono">GUIDED SETUP</Badge>
        </div>

        {step === 1 && (
          <div className="space-y-4">
            <h2 className="text-base font-semibold text-[#F5F7FF]">1. Review Environment Mode</h2>
            <p className="text-xs leading-relaxed text-[#9AA8C4]">
              Your Paynest workspace reads <code className="font-mono text-[#43D9F5]">NEXT_PUBLIC_DATA_MODE</code> cleanly via BFF routes without exposing backend database or storage credentials.
            </p>
            <Button type="button" className="w-full" onClick={() => setStep(2)}>
              Continue to Wallet Creation <ArrowRight className="h-4 w-4" />
            </Button>
          </div>
        )}

        {step === 2 && (
          <div className="space-y-4">
            <h2 className="text-base font-semibold text-[#F5F7FF]">2. Open Primary Wallet</h2>
            <p className="text-xs text-[#9AA8C4]">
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
            <CheckCircle2 className="mx-auto h-10 w-10 text-[#35D6A0]" />
            <h2 className="text-lg font-semibold text-[#F5F7FF]">Workspace Ready</h2>
            {createdWalletId && (
              <p className="rounded-lg bg-[#0C1224] px-3 py-1.5 font-mono text-xs text-[#43D9F5]">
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
