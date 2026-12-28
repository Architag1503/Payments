import { Badge } from "@/components/ui/badge";
import { cn } from "@/lib/utils";

const STATUS_STYLE: Record<
  string,
  { variant: "success" | "warning" | "danger" | "default" | "secondary" | "cyan" | "outline"; label: string }
> = {
  completed: { variant: "success", label: "Completed" },
  successful: { variant: "success", label: "Successful" },
  succeeded: { variant: "success", label: "Succeeded" },
  verified: { variant: "success", label: "Verified" },
  active: { variant: "success", label: "Active" },
  ready: { variant: "success", label: "Ready" },
  approved: { variant: "success", label: "Approved" },
  paid: { variant: "success", label: "Paid" },
  captured: { variant: "success", label: "Captured" },
  settled: { variant: "success", label: "Settled" },

  pending: { variant: "warning", label: "Pending" },
  in_review: { variant: "warning", label: "In Review" },
  under_review: { variant: "warning", label: "Under Review" },
  funds_held: { variant: "cyan", label: "Funds Held" },
  held: { variant: "cyan", label: "Held" },
  open: { variant: "cyan", label: "Open" },
  pending_review: { variant: "warning", label: "Pending Review" },
  paused: { variant: "warning", label: "Paused" },
  evidence_submitted: { variant: "default", label: "Evidence Submitted" },
  compensating: { variant: "secondary", label: "Compensating" },

  failed: { variant: "danger", label: "Failed" },
  rejected: { variant: "danger", label: "Rejected" },
  reversed: { variant: "danger", label: "Reversed" },
  refunded: { variant: "secondary", label: "Refunded" },
  overdue: { variant: "danger", label: "Overdue" },
  canceled: { variant: "outline", label: "Canceled" },
  cancelled: { variant: "outline", label: "Cancelled" },
  expired: { variant: "outline", label: "Expired" },
  exception: { variant: "danger", label: "Exception" },
  action_required: { variant: "danger", label: "Action Required" },
};

export function StatusBadge({ status, className }: { status: string; className?: string }) {
  const key = status.toLowerCase();
  const cfg = STATUS_STYLE[key] ?? { variant: "outline" as const, label: status };
  return (
    <Badge variant={cfg.variant} className={cn("capitalize whitespace-nowrap", className)}>
      <span className="h-1.5 w-1.5 rounded-full bg-current" aria-hidden="true" />
      {cfg.label}
    </Badge>
  );
}

export const TransactionStatus = StatusBadge;
