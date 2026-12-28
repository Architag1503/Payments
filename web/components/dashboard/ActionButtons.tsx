"use client";

import { useState } from "react";
import { Check, Copy, Download } from "lucide-react";
import { Button } from "@/components/ui/button";
import { toast } from "sonner";
import { cn } from "@/lib/utils";

export function CopyButton({
  value,
  label = "Copy",
  className,
}: {
  value: string;
  label?: string;
  className?: string;
}) {
  const [copied, setCopied] = useState(false);

  const handleCopy = async () => {
    try {
      await navigator.clipboard.writeText(value);
      setCopied(true);
      toast.success("Copied to clipboard");
      setTimeout(() => setCopied(false), 1800);
    } catch {
      toast.error("Unable to copy in this browser context");
    }
  };

  return (
    <Button
      type="button"
      size="sm"
      variant="ghost"
      onClick={handleCopy}
      className={cn("h-7 px-2 text-xs", className)}
      aria-label={label}
    >
      {copied ? <Check className="h-3.5 w-3.5 text-[#35D6A0]" /> : <Copy className="h-3.5 w-3.5" />}
      <span>{copied ? "Copied" : label}</span>
    </Button>
  );
}

export function ExportButton({
  onExport,
  label = "Export CSV",
  loading = false,
}: {
  onExport: () => void | Promise<void>;
  label?: string;
  loading?: boolean;
}) {
  return (
    <Button type="button" variant="secondary" size="sm" onClick={onExport} disabled={loading}>
      <Download className="h-3.5 w-3.5" />
      <span>{loading ? "Exporting…" : label}</span>
    </Button>
  );
}
