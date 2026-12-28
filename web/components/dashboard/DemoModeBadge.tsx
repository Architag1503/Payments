import { Badge } from "@/components/ui/badge";
import { publicConfig } from "@/lib/config/env";
import { cn } from "@/lib/utils";
import { Radio, Sparkles } from "lucide-react";

export function DemoModeBadge({
  label,
  forceDemo = false,
  className,
}: {
  label?: string;
  forceDemo?: boolean;
  className?: string;
}) {
  const demo = forceDemo || publicConfig.dataMode === "mock";
  if (!demo && !label) {
    return (
      <Badge variant="success" className={cn("font-mono text-[10px] uppercase", className)}>
        <Radio className="h-3 w-3 animate-pulse" />
        LIVE GATEWAY
      </Badge>
    );
  }
  return (
    <Badge variant="warning" className={cn("font-mono text-[10px] uppercase", className)}>
      <Sparkles className="h-3 w-3" />
      {label ?? "DEMO DATA"}
    </Badge>
  );
}
