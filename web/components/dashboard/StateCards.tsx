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
import { AlertTriangle, CheckCircle2, Clock, Inbox, Info, XCircle } from "lucide-react";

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
    <Card className="border-dashed border-[var(--pn-border-strong)] bg-[var(--pn-bg-secondary)]/60">
      <CardContent className="flex flex-col items-center justify-center px-6 py-12 text-center">
        <div className="mb-3 flex h-11 w-11 items-center justify-center rounded-xl border border-[var(--pn-border-strong)] bg-[var(--pn-surface)] text-[var(--pn-cyan)]">
          {icon ?? <Inbox className="h-5 w-5" />}
        </div>
        <h4 className="text-sm font-semibold text-[var(--pn-text)]">{title}</h4>
        <p className="mt-1 max-w-md text-xs leading-relaxed text-[var(--pn-text-secondary)]">{description}</p>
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
    <Card className="border-[rgba(240,100,114,0.34)] bg-[rgba(240,100,114,0.06)]">
      <CardContent className="flex flex-col items-start justify-between gap-4 p-5 sm:flex-row sm:items-center">
        <div className="flex items-start gap-3">
          <AlertTriangle className="mt-0.5 h-5 w-5 shrink-0 text-[var(--pn-danger)]" />
          <div>
            <p className="text-sm font-semibold text-[var(--pn-text)]">{title}</p>
            <p className="text-xs text-[var(--pn-text-secondary)]">{message}</p>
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
    <div className="space-y-4">
      <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-4">
        {Array.from({ length: 4 }).map((_, i) => (
          <Skeleton key={i} className="h-28 w-full" />
        ))}
      </div>
      <div className="space-y-2 pt-1">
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
    <div className="mb-6 flex flex-col gap-2.5 rounded-xl border border-[var(--pn-border)] bg-[var(--pn-bg-secondary)] px-4 py-3 sm:flex-row sm:items-center sm:justify-between">
      <div className="flex items-start gap-3">
        <div className="mt-0.5 flex h-7 w-7 shrink-0 items-center justify-center rounded-lg border border-[var(--pn-border-strong)] bg-[var(--pn-surface)] text-[var(--pn-cyan)]">
          <Info className="h-3.5 w-3.5" />
        </div>
        <div>
          <div className="flex flex-wrap items-center gap-2">
            <span className="text-xs font-semibold text-[var(--pn-text)]">{moduleName}</span>
            <Badge variant="outline" className="font-mono text-[10px] uppercase">
              {backendStatus}
            </Badge>
          </div>
          <p className="mt-0.5 text-xs leading-relaxed text-[var(--pn-text-secondary)]">{notes}</p>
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
              <CheckCircle2 className="h-4.5 w-4.5 text-[var(--pn-success)]" />
            ) : step.status === "failed" ? (
              <XCircle className="h-4.5 w-4.5 text-[var(--pn-danger)]" />
            ) : (
              <Clock className={step.status === "active" ? "h-4.5 w-4.5 text-[var(--pn-cyan)] animate-pulse" : "h-4.5 w-4.5 text-[var(--pn-text-muted)]"} />
            )}
            {i < steps.length - 1 && <div className="mt-1 h-full w-px bg-[var(--pn-border)]" />}
          </div>
          <div className="pb-2">
            <div className="flex items-center gap-2">
              <span className="text-xs font-medium capitalize text-[var(--pn-text)] sm:text-sm">
                {step.name.replace(/_/g, " ")}
              </span>
              <span className="font-mono text-[11px] text-[var(--pn-text-muted)]">{step.timestamp}</span>
            </div>
            <p className="mt-0.5 text-xs text-[var(--pn-text-secondary)]">{step.detail}</p>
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
    <Card className="border-[var(--pn-border-strong)] bg-[var(--pn-bg-secondary)]">
      <CardContent className="flex flex-col items-center px-6 py-8 text-center">
        <div className="mb-4">
          {status === "success" ? (
            <div className="flex h-12 w-12 items-center justify-center rounded-xl border border-[rgba(34,197,139,0.3)] bg-[rgba(34,197,139,0.12)] text-[var(--pn-success)]">
              <CheckCircle2 className="h-6 w-6" />
            </div>
          ) : status === "failed" ? (
            <div className="flex h-12 w-12 items-center justify-center rounded-xl border border-[rgba(240,100,114,0.3)] bg-[rgba(240,100,114,0.12)] text-[var(--pn-danger)]">
              <XCircle className="h-6 w-6" />
            </div>
          ) : (
            <div className="flex h-12 w-12 items-center justify-center rounded-xl border border-[rgba(245,185,66,0.3)] bg-[rgba(245,185,66,0.12)] text-[var(--pn-warning)]">
              <Clock className="h-6 w-6" />
            </div>
          )}
        </div>
        <h3 className="text-lg font-semibold tracking-tight text-[var(--pn-text)]">{title}</h3>
        <p className="mt-1 max-w-md text-xs leading-relaxed text-[var(--pn-text-secondary)] sm:text-sm">{subtitle}</p>
        {reference ? (
          <p className="mt-3 rounded-lg border border-[var(--pn-border)] bg-[var(--pn-surface)] px-3 py-1.5 font-mono text-xs text-[var(--pn-cyan)]">
            {reference}
          </p>
        ) : null}
        {demoNotice ? (
          <p className="mt-3 rounded-lg border border-[rgba(245,185,66,0.3)] bg-[rgba(245,185,66,0.1)] px-3 py-1.5 text-xs font-medium text-[#F8CB6E]">
            {demoNotice}
          </p>
        ) : null}
        {actions ? <div className="mt-6 flex flex-wrap justify-center gap-2.5">{actions}</div> : null}
      </CardContent>
    </Card>
  );
}
