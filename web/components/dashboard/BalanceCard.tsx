import Link from "next/link";
import type { ReactNode } from "react";
import { Card, CardContent } from "@/components/ui/card";
import { Badge } from "@/components/ui/badge";
import { CurrencyAmount } from "@/components/dashboard/CurrencyAmount";
import { DemoModeBadge } from "@/components/dashboard/DemoModeBadge";
import type { Wallet } from "@/types/paynest";
import { ArrowUpRight, Lock, Wallet as WalletIcon } from "lucide-react";

export function BalanceCard({
  wallet,
  actionSlot,
}: {
  wallet: Wallet;
  actionSlot?: ReactNode;
}) {
  const available = wallet.availableMinor ?? 0;
  const held = wallet.heldMinor ?? 0;
  const total = available + held;

  return (
    <Card className="relative overflow-hidden border-slate-400/[0.16] bg-gradient-to-br from-[#131F3A] via-[#111A30] to-[#0C1224] transition-all duration-200 hover:border-[#4F8CFF]/45">
      <div
        className="pointer-events-none absolute -right-12 -top-12 h-32 w-32 rounded-full bg-[#4F8CFF]/15 blur-2xl"
        aria-hidden="true"
      />
      <CardContent className="relative space-y-4 p-5">
        <div className="flex items-start justify-between gap-2">
          <div className="flex items-center gap-2.5">
            <div className="flex h-9 w-9 items-center justify-center rounded-xl border border-[#4F8CFF]/30 bg-[#4F8CFF]/15 text-[#43D9F5]">
              <WalletIcon className="h-4 w-4" />
            </div>
            <div>
              <p className="text-sm font-semibold text-[#F5F7FF]">
                {wallet.label || `${wallet.currency} Wallet`}
              </p>
              <p className="font-mono text-[11px] text-[#6F7F9E]">{wallet.id.slice(0, 14)}…</p>
            </div>
          </div>
          <div className="flex items-center gap-1.5">
            <Badge variant="outline" className="font-mono">
              {wallet.currency}
            </Badge>
            <DemoModeBadge forceDemo={wallet.source === "demo"} />
          </div>
        </div>

        <div>
          <p className="text-[11px] uppercase tracking-wider text-[#9AA8C4]">Total Ledger Balance</p>
          <p className="mt-1 text-2xl font-semibold text-[#F5F7FF]">
            <CurrencyAmount amountMinor={total} currency={wallet.currency} />
          </p>
        </div>

        <div className="grid grid-cols-2 gap-3 rounded-xl border border-slate-400/10 bg-[#0C1224]/75 p-3 text-xs">
          <div>
            <p className="text-[#6F7F9E]">Available</p>
            <p className="mt-0.5 font-medium text-[#35D6A0]">
              <CurrencyAmount amountMinor={available} currency={wallet.currency} />
            </p>
          </div>
          <div>
            <p className="flex items-center gap-1 text-[#6F7F9E]">
              <Lock className="h-3 w-3" /> Held
            </p>
            <p className="mt-0.5 font-medium text-[#F5B95B]">
              <CurrencyAmount amountMinor={held} currency={wallet.currency} />
            </p>
          </div>
        </div>

        <div className="flex items-center justify-between gap-2 pt-1">
          {actionSlot ? (
            actionSlot
          ) : (
            <Link
              href={`/wallet?id=${wallet.id}`}
              className="inline-flex items-center gap-1 text-xs font-medium text-[#4F8CFF] hover:text-[#43D9F5]"
            >
              Inspect wallet <ArrowUpRight className="h-3.5 w-3.5" />
            </Link>
          )}
        </div>
      </CardContent>
    </Card>
  );
}
