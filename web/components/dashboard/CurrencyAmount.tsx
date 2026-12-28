import { formatMinorUnits } from "@/lib/formatters/money";
import { cn } from "@/lib/utils";

export function CurrencyAmount({
  amountMinor,
  currency,
  signed = false,
  includeCode = false,
  className,
}: {
  amountMinor: number;
  currency: string;
  signed?: boolean;
  includeCode?: boolean;
  className?: string;
}) {
  return (
    <span className={cn("font-mono tabular-nums tracking-tight", className)}>
      {formatMinorUnits(amountMinor, currency, { signed, includeCode })}
    </span>
  );
}
