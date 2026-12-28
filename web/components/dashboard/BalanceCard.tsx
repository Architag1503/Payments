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
    <Card className="relative overflow-hidden transition-colors duration-150 hover:border-[var(--pn-border-strong)] hover:bg-[#141E30]">
      <CardContent className="space-y-4 p-5">
        <div className="flex items-start justify-between gap-2">
          <div className="flex min-w-0 items-center gap-2.5">
            <div className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg border border-[var(--pn-border-strong)] bg-[var(--pn-bg-secondary)] text-[var(--pn-cyan)]">
              <WalletIcon className="h-4 w-4" />
            </div>
            <div className="min-w-0">
              <p className="truncate text-sm font-semibold text-[var(--pn-text)]">
                {wallet.label || `${wallet.currency} Wallet`}
              </p>
              <p className="font-mono text-[11px] text-[var(--pn-text-muted)]">{wallet.id.slice(0, 14)}…</p>
            </div>
          </div>
          <div className="flex shrink-0 items-center gap-1.5">
            <Badge variant="outline" className="font-mono">
              {wallet.currency}
            </Badge>
            <DemoModeBadge forceDemo={wallet.source === "demo"} />
          </div>
        </div>

        <div>
          <p className="text-[11px] font-medium uppercase tracking-[0.08em] text-[var(--pn-text-muted)]">
            Total Ledger Balance
          </p>
          <p className="mt-1 tabular-money text-2xl font-semibold tracking-[-0.02em] text-[var(--pn-text)]">
            <CurrencyAmount amountMinor={total} currency={wallet.currency} />
          </p>
        </div>

        <div className="grid grid-cols-2 gap-3 rounded-lg border border-[var(--pn-border)] bg-[var(--pn-bg-secondary)] p-3 text-xs">
          <div>
            <p className="text-[var(--pn-text-muted)]">Available</p>
            <p className="mt-0.5 tabular-money font-medium text-[var(--pn-success)]">
              <CurrencyAmount amountMinor={available} currency={wallet.currency} />
            </p>
          </div>
          <div>
            <p className="flex items-center gap-1 text-[var(--pn-text-muted)]">
              <Lock className="h-3 w-3" /> Held
            </p>
            <p className="mt-0.5 tabular-money font-medium text-[var(--pn-warning)]">
              <CurrencyAmount amountMinor={held} currency={wallet.currency} />
            </p>
          </div>
        </div>

        <div className="flex items-center justify-between gap-2 pt-0.5">
          {actionSlot ? (
            actionSlot
          ) : (
            <Link
              href={`/dashboard/wallets?id=${wallet.id}`}
              className="inline-flex items-center gap-1 text-xs font-medium text-[var(--pn-cyan)] transition-colors hover:text-[var(--pn-text)]"
            >
              Inspect wallet <ArrowUpRight className="h-3.5 w-3.5" />
            </Link>
          )}
        </div>
      </CardContent>
    </Card>
  );
}
