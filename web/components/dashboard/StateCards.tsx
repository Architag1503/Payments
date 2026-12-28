"use client";

import type { ReactNode } from "react";
import { Card, CardContent } from "@/components/ui/card";
import { Button } from "@/components/ui/button";
import { Badge } from "@/components/ui/badge";
import { Skeleton } from "@/components/ui/primitives";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { AlertTriangle, CheckCircle2, Clock, Inbox, Sparkles, XCircle } from "lucide-react";

export function EmptyState({
  title,
  description,
  action,
  icon,
}: {
  title: string;
  description: string;
  action?: ReactNode;
  icon?: ReactNode;
}) {
  return (
    <Card className="border-dashed border-slate-400/20 bg-[#0C1224]/70">
      <CardContent className="flex flex-col items-center justify-center px-6 py-12 text-center">
        <div className="mb-3 flex h-12 w-12 items-center justify-center rounded-2xl border border-[#4F8CFF]/25 bg-[#4F8CFF]/10 text-[#4F8CFF]">
          {icon ?? <Inbox className="h-5 w-5" />}
        </div>
        <h4 className="text-base font-semibold text-[#F5F7FF]">{title}</h4>
        <p className="mt-1 max-w-md text-xs text-[#9AA8C4]">{description}</p>
        {action ? <div className="mt-4">{action}</div> : null}
      </CardContent>
    </Card>
  );
}

export function ErrorState({
  title = "Unable to load data",
  message,
  onRetry,
}: {
  title?: string;
  message: string;
  onRetry?: () => void;
}) {
  return (
    <Card className="border-[#F16D83]/30 bg-[#F16D83]/5">
      <CardContent className="flex flex-col items-start justify-between gap-4 p-5 sm:flex-row sm:items-center">
        <div className="flex items-start gap-3">
          <AlertTriangle className="mt-0.5 h-5 w-5 shrink-0 text-[#F16D83]" />
          <div>
            <p className="text-sm font-semibold text-[#F5F7FF]">{title}</p>
            <p className="text-xs text-[#9AA8C4]">{message}</p>
          </div>
        </div>
        {onRetry ? (
          <Button type="button" variant="secondary" size="sm" onClick={onRetry}>
            Retry
          </Button>
        ) : null}
      </CardContent>
    </Card>
  );
}

export function LoadingSkeleton({ rows = 4 }: { rows?: number }) {
  return (
    <div className="space-y-3">
      <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-4">
        {Array.from({ length: 4 }).map((_, i) => (
          <Skeleton key={i} className="h-28 w-full" />
        ))}
      </div>
      <div className="space-y-2 pt-2">
        {Array.from({ length: rows }).map((_, i) => (
          <Skeleton key={i} className="h-12 w-full" />
        ))}
      </div>
    </div>
  );
}

export function FeatureComingSoon({
  moduleName,
  backendStatus,
  notes,
}: {
  moduleName: string;
  backendStatus: string;
  notes: string;
}) {
  return (
    <div className="mb-6 flex flex-col gap-3 rounded-2xl border border-[#815BFF]/30 bg-gradient-to-r from-[#815BFF]/10 via-[#111A30] to-[#4F8CFF]/10 p-4 sm:flex-row sm:items-center sm:justify-between">
      <div className="flex items-start gap-3">
        <div className="mt-0.5 flex h-8 w-8 shrink-0 items-center justify-center rounded-xl bg-[#815BFF]/20 text-[#C3B1FF]">
          <Sparkles className="h-4 w-4" />
        </div>
        <div>
          <div className="flex flex-wrap items-center gap-2">
            <span className="text-xs font-semibold text-[#F5F7FF]">{moduleName}</span>
            <Badge variant="secondary" className="font-mono text-[10px] uppercase">
              {backendStatus}
            </Badge>
          </div>
          <p className="mt-1 text-xs text-[#9AA8C4]">{notes}</p>
        </div>
      </div>
    </div>
  );
}

export function ConfirmDialog({
  open,
  onOpenChange,
  title,
  description,
  confirmLabel = "Confirm",
  confirmVariant = "default",
  loading = false,
  onConfirm,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  description: string;
  confirmLabel?: string;
  confirmVariant?: "default" | "destructive";
  loading?: boolean;
  onConfirm: () => void | Promise<void>;
}) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{title}</DialogTitle>
          <DialogDescription>{description}</DialogDescription>
        </DialogHeader>
        <div className="flex justify-end gap-2.5 pt-2">
          <Button type="button" variant="ghost" onClick={() => onOpenChange(false)} disabled={loading}>
            Cancel
          </Button>
          <Button type="button" variant={confirmVariant} onClick={onConfirm} disabled={loading}>
            {loading ? "Processing…" : confirmLabel}
          </Button>
        </div>
      </DialogContent>
    </Dialog>
  );
}

export function ActivityTimeline({
  steps,
}: {
  steps: { name: string; status: "done" | "active" | "pending" | "failed"; timestamp: string; detail: string }[];
}) {
  return (
    <ol className="space-y-4">
      {steps.map((step, i) => (
        <li key={`${step.name}-${i}`} className="relative flex gap-3 pl-1">
          <div className="flex flex-col items-center">
            {step.status === "done" ? (
              <CheckCircle2 className="h-5 w-5 text-[#35D6A0]" />
            ) : step.status === "failed" ? (
              <XCircle className="h-5 w-5 text-[#F16D83]" />
            ) : (
              <Clock className={step.status === "active" ? "h-5 w-5 text-[#43D9F5] animate-pulse" : "h-5 w-5 text-[#6F7F9E]"} />
            )}
            {i < steps.length - 1 && <div className="mt-1 h-full w-px bg-slate-400/20" />}
          </div>
          <div className="pb-2">
            <div className="flex items-center gap-2">
              <span className="text-sm font-medium capitalize text-[#F5F7FF]">
                {step.name.replace(/_/g, " ")}
              </span>
              <span className="font-mono text-[11px] text-[#6F7F9E]">{step.timestamp}</span>
            </div>
            <p className="mt-0.5 text-xs text-[#9AA8C4]">{step.detail}</p>
          </div>
        </li>
      ))}
    </ol>
  );
}

export function PaymentResult({
  status,
  title,
  subtitle,
  reference,
  demoNotice,
  actions,
}: {
  status: "success" | "pending" | "failed";
  title: string;
  subtitle: string;
  reference?: string;
  demoNotice?: string;
  actions?: ReactNode;
}) {
  return (
    <Card className="border-slate-400/20 bg-[#0C1224]">
      <CardContent className="flex flex-col items-center px-6 py-8 text-center">
        <div className="mb-4">
          {status === "success" ? (
            <div className="flex h-14 w-14 items-center justify-center rounded-2xl bg-[#35D6A0]/15 text-[#35D6A0]">
              <CheckCircle2 className="h-8 w-8" />
            </div>
          ) : status === "failed" ? (
            <div className="flex h-14 w-14 items-center justify-center rounded-2xl bg-[#F16D83]/15 text-[#F16D83]">
              <XCircle className="h-8 w-8" />
            </div>
          ) : (
            <div className="flex h-14 w-14 items-center justify-center rounded-2xl bg-[#F5B95B]/15 text-[#F5B95B]">
              <Clock className="h-8 w-8" />
            </div>
          )}
        </div>
        <h3 className="text-xl font-semibold text-[#F5F7FF]">{title}</h3>
        <p className="mt-1 max-w-md text-sm text-[#9AA8C4]">{subtitle}</p>
        {reference ? (
          <p className="mt-3 rounded-lg border border-slate-400/15 bg-[#111A30] px-3 py-1.5 font-mono text-xs text-[#43D9F5]">
            {reference}
          </p>
        ) : null}
        {demoNotice ? (
          <p className="mt-3 rounded-lg border border-[#F5B95B]/30 bg-[#F5B95B]/10 px-3 py-1.5 text-xs font-medium text-[#F8CD84]">
            {demoNotice}
          </p>
        ) : null}
        {actions ? <div className="mt-6 flex flex-wrap justify-center gap-2.5">{actions}</div> : null}
      </CardContent>
    </Card>
  );
}
