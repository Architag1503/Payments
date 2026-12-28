"use client";

import { useState } from "react";
import { useForm } from "react-hook-form";
import { zodResolver } from "@hookform/resolvers/zod";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import type { z } from "zod";
import { webhookEndpointSchema } from "@/lib/validation/schemas";
import { webhookRepository } from "@/lib/repositories";
import { PageHeader } from "@/components/dashboard/PageHeader";
import { StatusBadge } from "@/components/dashboard/StatusBadge";
import { CopyButton } from "@/components/dashboard/ActionButtons";
import { ConfirmDialog, LoadingSkeleton } from "@/components/dashboard/StateCards";
import { PageFade } from "@/components/motion/MotionPrimitives";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input, Label } from "@/components/ui/input";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import type { WebhookDelivery, WebhookEventType } from "@/types/paynest";
import { Plus, RefreshCw, ShieldCheck, Trash2 } from "lucide-react";
import { toast } from "sonner";

type EndpointForm = z.infer<typeof webhookEndpointSchema>;

const ALL_EVENTS: WebhookEventType[] = [
  "transfer.completed.v1",
  "transfer.failed.v1",
  "transfer.review_required.v1",
];

export function WebhooksView() {
  const qc = useQueryClient();
  const [selectedEndpointId, setSelectedEndpointId] = useState<string>("");
  const [createOpen, setCreateOpen] = useState(false);
  const [createdSecret, setCreatedSecret] = useState<string | null>(null);
  const [deleteId, setDeleteId] = useState<string | null>(null);
  const [selectedDelivery, setSelectedDelivery] = useState<WebhookDelivery | null>(null);

  const endpointsQ = useQuery({
    queryKey: ["webhook-endpoints"],
    queryFn: () => webhookRepository.listEndpoints(),
  });

  const endpoints = endpointsQ.data ?? [];
  const activeEndpoint = selectedEndpointId || endpoints[0]?.id || "";

  const deliveriesQ = useQuery({
    queryKey: ["webhook-deliveries", activeEndpoint],
    queryFn: () => webhookRepository.listDeliveries(activeEndpoint),
    enabled: !!activeEndpoint,
  });

  const form = useForm<EndpointForm>({
    resolver: zodResolver(webhookEndpointSchema),
    defaultValues: { url: "", event_types: ["transfer.completed.v1", "transfer.failed.v1"] },
  });

  const toggleEvent = (ev: WebhookEventType) => {
    const cur = form.getValues("event_types");
    const next = cur.includes(ev) ? cur.filter((x) => x !== ev) : [...cur, ev];
    form.setValue("event_types", next, { shouldValidate: true });
  };

  const onCreate = async (values: EndpointForm) => {
    try {
      const ep = await webhookRepository.createEndpoint(values.url, values.event_types);
      setCreatedSecret(ep.secret ?? null);
      setSelectedEndpointId(ep.id);
      await qc.invalidateQueries({ queryKey: ["webhook-endpoints"] });
      toast.success("Webhook endpoint registered");
      if (!ep.secret) setCreateOpen(false);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Failed to register endpoint");
    }
  };

  const handleDelete = async () => {
    if (!deleteId) return;
    await webhookRepository.deleteEndpoint(deleteId);
    setDeleteId(null);
    await qc.invalidateQueries({ queryKey: ["webhook-endpoints"] });
    toast.success("Webhook endpoint removed");
  };

  const handleReplay = async (deliveryId: string) => {
    try {
      await webhookRepository.replayDelivery(deliveryId);
      await qc.invalidateQueries({ queryKey: ["webhook-deliveries", activeEndpoint] });
      toast.success("Delivery queued for immediate replay");
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Replay failed");
    }
  };

  if (endpointsQ.isLoading) return <LoadingSkeleton rows={4} />;

  return (
    <PageFade>
      <PageHeader
        title="Signed Outbound Webhooks"
        description="Register endpoints, capture one-time whsec_ secrets, inspect delivery logs, and replay failed events."
        breadcrumbs={[{ label: "Paynest", href: "/dashboard" }, { label: "Webhooks" }]}
        actions={
          <Button
            type="button"
            size="sm"
            onClick={() => {
              setCreatedSecret(null);
              form.reset({ url: "", event_types: ["transfer.completed.v1", "transfer.failed.v1"] });
              setCreateOpen(true);
            }}
          >
            <Plus className="h-4 w-4" /> Register Endpoint
          </Button>
        }
      />

      <div className="grid gap-6 lg:grid-cols-12">
        {/* Endpoints list */}
        <Card className="lg:col-span-5">
          <CardHeader>
            <CardTitle>Registered Endpoints</CardTitle>
            <CardDescription>SSRF-safe HTTP(S) destinations subscribed to Transfer events</CardDescription>
          </CardHeader>
          <CardContent className="space-y-3">
            {endpoints.map((ep) => {
              const active = ep.id === activeEndpoint;
              return (
                <div
                  key={ep.id}
                  onClick={() => setSelectedEndpointId(ep.id)}
                  className={`cursor-pointer rounded-xl border p-3.5 text-xs transition-all ${
                    active
                      ? "border-[#43D9F5] bg-[#17223B]"
                      : "border-slate-400/15 bg-[#0C1224] hover:border-[#4F8CFF]/40"
                  }`}
                >
                  <div className="flex items-start justify-between gap-2">
                    <p className="font-mono text-[#F5F7FF] break-all">{ep.url}</p>
                    <Button
                      type="button"
                      size="icon"
                      variant="ghost"
                      aria-label={`Delete endpoint ${ep.url}`}
                      onClick={(e) => {
                        e.stopPropagation();
                        setDeleteId(ep.id);
                      }}
                    >
                      <Trash2 className="h-3.5 w-3.5 text-[#F16D83]" />
                    </Button>
                  </div>
                  <div className="mt-2 flex flex-wrap gap-1.5">
                    {ep.event_types.map((t) => (
                      <Badge key={t} variant="outline" className="font-mono text-[10px]">
                        {t}
                      </Badge>
                    ))}
                  </div>
                </div>
              );
            })}
          </CardContent>
        </Card>

        {/* Deliveries log */}
        <Card className="lg:col-span-7">
          <CardHeader>
            <CardTitle>Delivery Log &amp; Exponential Retries</CardTitle>
            <CardDescription>Attempts, response latency, HTTP status, and manual replay</CardDescription>
          </CardHeader>
          <CardContent className="divide-y divide-slate-400/10">
            {(deliveriesQ.data ?? []).map((d) => (
              <div key={d.id} className="flex flex-wrap items-center justify-between gap-3 py-3 text-xs">
                <div className="space-y-1">
                  <div className="flex items-center gap-2">
                    <span className="font-mono font-semibold text-[#43D9F5]">{d.event_type}</span>
                    <StatusBadge status={d.state} />
                  </div>
                  <p className="text-[#9AA8C4]">
                    Attempt #{d.attempts} • Status {d.last_status || "—"} • {d.last_response_ms}ms
                  </p>
                  {d.last_error && <p className="text-[11px] text-[#F698A7]">{d.last_error}</p>}
                </div>
                <div className="flex items-center gap-2">
                  <Button type="button" size="sm" variant="ghost" onClick={() => setSelectedDelivery(d)}>
                    Payload
                  </Button>
                  <Button type="button" size="sm" variant="secondary" onClick={() => handleReplay(d.id)}>
                    <RefreshCw className="h-3.5 w-3.5" /> Replay
                  </Button>
                </div>
              </div>
            ))}
          </CardContent>
        </Card>
      </div>

      {/* Standard Webhooks HMAC Verification Guide */}
      <Card className="mt-6">
        <CardHeader>
          <CardTitle className="flex items-center gap-2">
            <ShieldCheck className="h-4 w-4 text-[#35D6A0]" /> Standard Webhooks Signature Verification (`internal/webhook/signature`)
          </CardTitle>
          <CardDescription>
            Every delivery carries `Webhook-Id`, `Webhook-Timestamp` (±5m tolerance), and `Webhook-Signature` (`v1,&lt;base64 HMAC-SHA256(id.timestamp.body)&gt;`).
          </CardDescription>
        </CardHeader>
        <CardContent>
          <pre className="overflow-x-auto rounded-xl border border-slate-400/15 bg-[#070B18] p-4 font-mono text-xs text-[#E2E8F8]">
            <code>{`// Constant-time HMAC verification against raw body bytes:
const message = \`\${headers['webhook-id']}.\${headers['webhook-timestamp']}.\${rawBody}\`;
const key = Buffer.from(secret.replace(/^whsec_/, ''), 'base64');
const digest = 'v1,' + crypto.createHmac('sha256', key).update(message).digest('base64');`}</code>
          </pre>
        </CardContent>
      </Card>

      {/* Register modal */}
      <Dialog open={createOpen} onOpenChange={setCreateOpen}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>Register Webhook Endpoint</DialogTitle>
            <DialogDescription>
              Endpoint secrets are shown once on creation (`whsec_...`) and never returned by list queries.
            </DialogDescription>
          </DialogHeader>
          {createdSecret ? (
            <div className="space-y-4">
              <div className="rounded-xl border border-[#35D6A0]/35 bg-[#35D6A0]/10 p-4 text-xs space-y-2">
                <p className="font-semibold text-[#5CE8BA]">Store this signing secret now:</p>
                <div className="flex items-center justify-between gap-2 rounded-lg bg-[#070B18] p-2.5 font-mono text-[#43D9F5]">
                  <span className="break-all">{createdSecret}</span>
                  <CopyButton value={createdSecret} label="Copy" />
                </div>
              </div>
              <Button type="button" className="w-full" onClick={() => setCreateOpen(false)}>Done</Button>
            </div>
          ) : (
            <form onSubmit={form.handleSubmit(onCreate)} className="space-y-4">
              <div className="space-y-1.5">
                <Label htmlFor="wh-url">Endpoint URL</Label>
                <Input id="wh-url" placeholder="https://hooks.merchant.example/paynest" {...form.register("url")} />
                {form.formState.errors.url && (
                  <p className="text-xs text-[#F16D83]">{form.formState.errors.url.message}</p>
                )}
              </div>
              <div className="space-y-2">
                <Label>Subscribed Events</Label>
                <div className="space-y-2">
                  {ALL_EVENTS.map((ev) => {
                    const checked = form.watch("event_types").includes(ev);
                    return (
                      <label key={ev} className="flex items-center gap-2.5 rounded-lg border border-slate-400/15 bg-[#0C1224] px-3 py-2 text-xs cursor-pointer">
                        <input
                          type="checkbox"
                          checked={checked}
                          onChange={() => toggleEvent(ev)}
                          className="accent-[#4F8CFF]"
                        />
                        <span className="font-mono text-[#E2E8F8]">{ev}</span>
                      </label>
                    );
                  })}
                </div>
              </div>
              <div className="flex justify-end gap-2">
                <Button type="button" variant="ghost" onClick={() => setCreateOpen(false)}>Cancel</Button>
                <Button type="submit" disabled={form.formState.isSubmitting}>Create Endpoint</Button>
              </div>
            </form>
          )}
        </DialogContent>
      </Dialog>

      <ConfirmDialog
        open={!!deleteId}
        onOpenChange={(o) => !o && setDeleteId(null)}
        title="Delete Webhook Endpoint?"
        description="Outbound deliveries for this endpoint will stop immediately."
        confirmLabel="Delete Endpoint"
        confirmVariant="destructive"
        onConfirm={handleDelete}
      />

      <Sheet open={!!selectedDelivery} onOpenChange={(o) => !o && setSelectedDelivery(null)}>
        <SheetContent>
          <SheetHeader>
            <SheetTitle>Webhook Delivery Payload</SheetTitle>
            <SheetDescription>Event {selectedDelivery?.event_type}</SheetDescription>
          </SheetHeader>
          {selectedDelivery && (
            <pre className="overflow-x-auto rounded-xl border border-slate-400/15 bg-[#111A30] p-4 font-mono text-xs text-[#E2E8F8]">
              <code>{selectedDelivery.payload || "{}"}</code>
            </pre>
          )}
        </SheetContent>
      </Sheet>
    </PageFade>
  );
}
