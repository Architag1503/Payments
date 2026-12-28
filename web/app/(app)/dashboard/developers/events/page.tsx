"use client";

import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { webhookRepository } from "@/lib/repositories";
import { PageHeader } from "@/components/dashboard/PageHeader";
import { StatusBadge } from "@/components/dashboard/StatusBadge";
import { CopyButton } from "@/components/dashboard/ActionButtons";
import { LoadingSkeleton } from "@/components/dashboard/StateCards";
import { DataTable } from "@/components/tables/DataTable";
import { PageFade } from "@/components/motion/MotionPrimitives";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { formatDateTimeUTC } from "@/lib/utils";
import type { WebhookDelivery } from "@/types/paynest";
import type { ColumnDef } from "@tanstack/react-table";
import { RefreshCw } from "lucide-react";
import { toast } from "sonner";

export default function DeveloperEventsPage() {
  const qc = useQueryClient();
  const [selected, setSelected] = useState<WebhookDelivery | null>(null);

  const endpointsQ = useQuery({ queryKey: ["webhook-endpoints"], queryFn: () => webhookRepository.listEndpoints() });
  const activeId = endpointsQ.data?.[0]?.id ?? "";

  const deliveriesQ = useQuery({
    queryKey: ["webhook-deliveries", activeId || "all"],
    queryFn: () => webhookRepository.listDeliveries(activeId),
  });

  if (endpointsQ.isLoading) return <LoadingSkeleton rows={4} />;

  const replay = async (id: string) => {
    await webhookRepository.replayDelivery(id);
    await qc.invalidateQueries({ queryKey: ["webhook-deliveries"] });
    toast.success("Delivery queued for retry replay");
  };

  const columns: ColumnDef<WebhookDelivery, unknown>[] = [
    {
      accessorKey: "id",
      header: "Event / Delivery ID",
      cell: ({ row }) => <span className="font-mono text-xs text-[var(--pn-cyan)]">{row.original.id.slice(0, 14)}…</span>,
    },
    {
      accessorKey: "event_type",
      header: "Event Type",
      cell: ({ row }) => <Badge variant="outline" className="font-mono">{row.original.event_type}</Badge>,
    },
    {
      accessorKey: "state",
      header: "Delivery Status",
      cell: ({ row }) => <StatusBadge status={row.original.state} />,
    },
    {
      accessorKey: "attempts",
      header: "Retries",
      cell: ({ row }) => (
        <span className="font-mono text-xs text-[var(--pn-text-secondary)]">
          Attempt #{row.original.attempts} ({row.original.last_status || "—"})
        </span>
      ),
    },
    {
      accessorKey: "created_at",
      header: "Timestamp",
      cell: ({ row }) => (
        <span className="font-mono text-xs text-[var(--pn-text-muted)]">
          {formatDateTimeUTC(row.original.created_at)}
        </span>
      ),
    },
    {
      id: "replay",
      header: "Actions",
      enableSorting: false,
      cell: ({ row }) => (
        <Button
          type="button"
          size="sm"
          variant="secondary"
          onClick={(e) => {
            e.stopPropagation();
            replay(row.original.id);
          }}
        >
          <RefreshCw className="h-3 w-3" /> Replay
        </Button>
      ),
    },
  ];

  const events = deliveriesQ.data ?? [];

  return (
    <PageFade>
      <PageHeader
        title="Platform Event Stream"
        description="Inspect domain events published via transactional outbox, preview signed JSON payloads, and retry deliveries."
        breadcrumbs={[
          { label: "Paynest", href: "/dashboard" },
          { label: "Developers", href: "/dashboard/developers" },
          { label: "Events" },
        ]}
      />

      <DataTable columns={columns} data={events} onRowClick={setSelected} />

      <Sheet open={!!selected} onOpenChange={(o) => !o && setSelected(null)}>
        <SheetContent>
          <SheetHeader>
            <SheetTitle>Event Payload Preview</SheetTitle>
            <SheetDescription>{selected?.event_type}</SheetDescription>
          </SheetHeader>
          {selected && (
            <div className="space-y-4 text-xs">
              <div className="flex items-center justify-between">
                <StatusBadge status={selected.state} />
                <CopyButton value={JSON.stringify(selected.payload ?? { id: selected.id, event: selected.event_type }, null, 2)} label="Copy JSON" />
              </div>
              <pre className="overflow-x-auto rounded-lg border border-[var(--pn-border)] bg-[var(--pn-bg)] p-4 font-mono text-[11px] text-[var(--pn-text)]">
                <code>
                  {JSON.stringify(
                    selected.payload ?? {
                      id: selected.id,
                      event_type: selected.event_type,
                      attempts: selected.attempts,
                      last_status: selected.last_status,
                      last_error: selected.last_error,
                    },
                    null,
                    2,
                  )}
                </code>
              </pre>
            </div>
          )}
        </SheetContent>
      </Sheet>
    </PageFade>
  );
}
