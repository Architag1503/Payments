"use client";

import type { ReactNode } from "react";
import { Search } from "lucide-react";
import { Input } from "@/components/ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Button } from "@/components/ui/button";
import { CURRENCY_META, DISPLAY_CURRENCIES } from "@/lib/formatters/money";
import { useUIStore, type DateRangePreset } from "@/stores/uiStore";
import { cn } from "@/lib/utils";

export function CurrencySelector({
  value,
  onValueChange,
  currencies = DISPLAY_CURRENCIES as unknown as string[],
  ariaLabel = "Select currency",
}: {
  value: string;
  onValueChange: (val: string) => void;
  currencies?: string[];
  ariaLabel?: string;
}) {
  return (
    <Select value={value} onValueChange={onValueChange}>
      <SelectTrigger aria-label={ariaLabel}>
        <SelectValue placeholder="Currency" />
      </SelectTrigger>
      <SelectContent>
        {currencies.map((code) => {
          const meta = CURRENCY_META[code];
          return (
            <SelectItem key={code} value={code}>
              <span className="font-mono font-semibold">{code}</span>
              {meta ? <span className="ml-2 text-xs text-[var(--pn-text-secondary)]">— {meta.name}</span> : null}
            </SelectItem>
          );
        })}
      </SelectContent>
    </Select>
  );
}

export function AmountInput({
  value,
  onChange,
  currency,
  placeholder = "0.00",
  id,
  name,
  ariaInvalid,
}: {
  value: string;
  onChange: (val: string) => void;
  currency: string;
  placeholder?: string;
  id?: string;
  name?: string;
  ariaInvalid?: boolean;
}) {
  const sym = CURRENCY_META[currency]?.symbol ?? `${currency} `;
  return (
    <div className="relative flex items-center">
      <span className="pointer-events-none absolute left-3 font-mono text-xs text-[var(--pn-text-secondary)]">
        {sym.trim()}
      </span>
      <Input
        id={id}
        name={name}
        inputMode="decimal"
        value={value}
        onChange={(e) => onChange(e.target.value)}
        placeholder={placeholder}
        aria-invalid={ariaInvalid}
        className="tabular-money pl-10 pr-14 font-mono"
      />
      <span className="pointer-events-none absolute right-3 font-mono text-[11px] text-[var(--pn-text-muted)]">
        {currency}
      </span>
    </div>
  );
}

export function SearchInput({
  value,
  onChange,
  placeholder = "Search…",
  className,
}: {
  value: string;
  onChange: (value: string) => void;
  placeholder?: string;
  className?: string;
}) {
  return (
    <div className={cn("relative", className)}>
      <Search className="pointer-events-none absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-[var(--pn-text-muted)]" />
      <Input
        value={value}
        onChange={(e) => onChange(e.target.value)}
        placeholder={placeholder}
        className="pl-9"
      />
    </div>
  );
}

const PRESETS: { value: DateRangePreset; label: string }[] = [
  { value: "24h", label: "24h" },
  { value: "7d", label: "7d" },
  { value: "30d", label: "30d" },
  { value: "90d", label: "90d" },
  { value: "custom", label: "Custom" },
];

export function DateRangePicker({
  value,
  onChange,
}: {
  value?: DateRangePreset;
  onChange?: (val: DateRangePreset) => void;
}) {
  const storeRange = useUIStore((s) => s.dateRange);
  const setStoreRange = useUIStore((s) => s.setDateRange);
  const active = value ?? storeRange;
  const setRange = onChange ?? setStoreRange;

  return (
    <div className="inline-flex items-center rounded-lg border border-[var(--pn-border)] bg-[var(--pn-bg-secondary)] p-0.5">
      {PRESETS.map((p) => (
        <Button
          key={p.value}
          type="button"
          size="sm"
          variant={active === p.value ? "secondary" : "ghost"}
          onClick={() => setRange(p.value)}
          className="h-7 px-2.5 text-xs"
        >
          {p.label}
        </Button>
      ))}
    </div>
  );
}

export function FilterBar({ children, className }: { children: ReactNode; className?: string }) {
  return (
    <div
      className={cn(
        "flex flex-wrap items-center gap-3 rounded-xl border border-[var(--pn-border)] bg-[var(--pn-bg-secondary)] p-3",
        className,
      )}
    >
      {children}
    </div>
  );
}
