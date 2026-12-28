import type { ReactNode } from "react";
import { Card, CardContent } from "@/components/ui/card";
import { cn } from "@/lib/utils";

interface StatCardProps {
  label: string;
  value: ReactNode;
  hint?: string;
  trend?: string;
  trendTone?: "up" | "down" | "neutral";
  icon?: ReactNode;
  accent?: "blue" | "violet" | "cyan" | "emerald" | "amber" | "rose";
  className?: string;
}

const ACCENT_RING = {
  blue: "text-[#8A94FF] bg-[rgba(99,91,255,0.12)] border-[rgba(99,91,255,0.24)]",
  violet: "text-[#C8BEFF] bg-[rgba(123,97,255,0.12)] border-[rgba(123,97,255,0.24)]",
  cyan: "text-[#6ED8FF] bg-[rgba(39,197,255,0.1)] border-[rgba(39,197,255,0.22)]",
  emerald: "text-[#5CE1B2] bg-[rgba(34,197,139,0.1)] border-[rgba(34,197,139,0.22)]",
  amber: "text-[#F8CB6E] bg-[rgba(245,185,66,0.1)] border-[rgba(245,185,66,0.22)]",
  rose: "text-[#F796A0] bg-[rgba(240,100,114,0.1)] border-[rgba(240,100,114,0.22)]",
};

export function StatCard({
  label,
  value,
  hint,
  trend,
  trendTone = "neutral",
  icon,
  accent = "blue",
  className,
}: StatCardProps) {
  return (
    <Card
      className={cn(
        "group relative overflow-hidden transition-colors duration-150 hover:border-[var(--pn-border-strong)] hover:bg-[#141E30]",
        className,
      )}
    >
      <CardContent className="p-4 sm:p-5">
        <div className="flex items-start justify-between gap-3">
          <div className="min-w-0 space-y-1.5">
            <p className="text-xs font-medium text-[var(--pn-text-secondary)]">{label}</p>
            <div className="tabular-money text-2xl font-semibold tracking-[-0.02em] text-[var(--pn-text)]">
              {value}
            </div>
          </div>
          {icon ? (
            <div
              className={cn(
                "flex h-8 w-8 shrink-0 items-center justify-center rounded-lg border",
                ACCENT_RING[accent],
              )}
            >
              {icon}
            </div>
          ) : null}
        </div>
        {(hint || trend) && (
          <div className="mt-3 flex items-center justify-between gap-2 border-t border-[var(--pn-border-subtle)] pt-2.5 text-[11px]">
            <span className="truncate text-[var(--pn-text-muted)]">{hint}</span>
            {trend ? (
              <span
                className={cn(
                  "shrink-0 font-mono font-medium",
                  trendTone === "up"
                    ? "text-[var(--pn-success)]"
                    : trendTone === "down"
                      ? "text-[var(--pn-danger)]"
                      : "text-[var(--pn-text-secondary)]",
                )}
              >
                {trend}
              </span>
            ) : null}
          </div>
        )}
      </CardContent>
    </Card>
  );
}
