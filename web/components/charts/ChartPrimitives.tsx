"use client";

import type { ReactNode } from "react";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { BarChart3 } from "lucide-react";

export function ChartCard({
  title,
  description,
  action,
  isEmpty,
  emptyLabel = "No activity recorded in this window.",
  children,
}: {
  title: string;
  description?: string;
  action?: ReactNode;
  isEmpty?: boolean;
  emptyLabel?: string;
  children: ReactNode;
}) {
  return (
    <Card className="overflow-hidden">
      <CardHeader className="flex flex-row items-start justify-between gap-2 border-b border-[var(--pn-border-subtle)] pb-3">
        <div>
          <CardTitle>{title}</CardTitle>
          {description ? <CardDescription className="mt-0.5">{description}</CardDescription> : null}
        </div>
        {action}
      </CardHeader>
      <CardContent className="pt-4">
        {isEmpty ? (
          <div className="flex h-64 flex-col items-center justify-center rounded-lg border border-dashed border-[var(--pn-border)] bg-[var(--pn-bg-secondary)]/50 px-6 text-center">
            <BarChart3 className="mb-2 h-5 w-5 text-[var(--pn-text-muted)]" />
            <p className="text-xs font-medium text-[var(--pn-text-secondary)]">{emptyLabel}</p>
          </div>
        ) : (
          children
        )}
      </CardContent>
    </Card>
  );
}

export interface TooltipPayloadEntry {
  name?: string;
  value?: number | string;
  color?: string;
  dataKey?: string;
}

export function ChartTooltip({
  active,
  payload,
  label,
  valueFormatter,
}: {
  active?: boolean;
  payload?: TooltipPayloadEntry[];
  label?: string;
  valueFormatter?: (value: number | string, name?: string) => string;
}) {
  if (!active || !payload || payload.length === 0) return null;

  return (
    <div className="rounded-xl border border-[var(--pn-border-strong)] bg-[var(--pn-surface-elevated)]/95 px-3 py-2 text-xs text-[var(--pn-text)] shadow-[var(--pn-shadow-overlay)] backdrop-blur-md">
      {label ? <p className="mb-1.5 font-mono text-[11px] text-[var(--pn-text-muted)]">{label}</p> : null}
      <div className="space-y-1">
        {payload.map((entry, idx) => (
          <div key={`${entry.name}-${idx}`} className="flex items-center justify-between gap-4">
            <span className="inline-flex items-center gap-1.5 text-[var(--pn-text-secondary)]">
              <span
                className="h-2 w-2 rounded-full"
                style={{ backgroundColor: entry.color || "var(--pn-primary)" }}
              />
              {entry.name}
            </span>
            <span className="font-mono font-semibold tabular-money text-[var(--pn-text)]">
              {valueFormatter && entry.value !== undefined
                ? valueFormatter(entry.value, entry.name)
                : String(entry.value ?? "")}
            </span>
          </div>
        ))}
      </div>
    </div>
  );
}
