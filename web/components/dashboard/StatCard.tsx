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
  blue: "text-[#4F8CFF] bg-[#4F8CFF]/12 border-[#4F8CFF]/25",
  violet: "text-[#815BFF] bg-[#815BFF]/12 border-[#815BFF]/25",
  cyan: "text-[#43D9F5] bg-[#43D9F5]/12 border-[#43D9F5]/25",
  emerald: "text-[#35D6A0] bg-[#35D6A0]/12 border-[#35D6A0]/25",
  amber: "text-[#F5B95B] bg-[#F5B95B]/12 border-[#F5B95B]/25",
  rose: "text-[#F16D83] bg-[#F16D83]/12 border-[#F16D83]/25",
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
        "group relative overflow-hidden transition-all duration-200 hover:border-[#4F8CFF]/35 hover:bg-[#141F39]",
        className,
      )}
    >
      <CardContent className="p-5">
        <div className="flex items-start justify-between gap-3">
          <div className="space-y-1.5">
            <p className="text-xs font-medium text-[#9AA8C4]">{label}</p>
            <div className="text-2xl font-semibold tracking-tight text-[#F5F7FF]">{value}</div>
          </div>
          {icon ? (
            <div
              className={cn(
                "flex h-9 w-9 shrink-0 items-center justify-center rounded-xl border",
                ACCENT_RING[accent],
              )}
            >
              {icon}
            </div>
          ) : null}
        </div>
        {(hint || trend) && (
          <div className="mt-3 flex items-center justify-between gap-2 text-xs">
            <span className="truncate text-[#6F7F9E]">{hint}</span>
            {trend ? (
              <span
                className={cn(
                  "font-mono font-medium",
                  trendTone === "up"
                    ? "text-[#35D6A0]"
                    : trendTone === "down"
                      ? "text-[#F16D83]"
                      : "text-[#9AA8C4]",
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
