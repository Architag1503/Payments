"use client";

import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { notificationRepository } from "@/lib/repositories";
import { PageHeader } from "@/components/dashboard/PageHeader";
import { FeatureComingSoon } from "@/components/dashboard/StateCards";
import { PageFade } from "@/components/motion/MotionPrimitives";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { formatDateTimeUTC } from "@/lib/utils";
import { Bell, Check, ShieldAlert, Wallet } from "lucide-react";

export default function NotificationsPage() {
  const qc = useQueryClient();
  const [filter, setFilter] = useState<"all" | "unread" | "transaction" | "security" | "system">("all");
  const ntfQ = useQuery({ queryKey: ["notifications"], queryFn: () => notificationRepository.listNotifications() });

  const items = (ntfQ.data ?? []).filter((n) => {
    if (filter === "unread") return !n.read;
    if (filter === "transaction" || filter === "security" || filter === "system") {
      return n.category === filter;
    }
    return true;
  });

  const markRead = async (id: string) => {
    await notificationRepository.markRead(id);
    await qc.invalidateQueries({ queryKey: ["notifications"] });
  };

  return (
    <PageFade>
      <PageHeader
        title="Notification Center"
        description="Track security alerts, transaction settlements, and outbox dead-letter notifications."
        breadcrumbs={[{ label: "Paynest", href: "/dashboard" }, { label: "Notifications" }]}
      />

      <FeatureComingSoon
        moduleName="Notification REST Feed"
        backendStatus="Async NATS + SMTP Worker"
        notes="The Go notification service consumes NATS JetStream events and delivers emails via SMTP (:1025 Mailpit locally), storing dead-letters in PostgreSQL. This inbox uses demo feed items until a public read endpoint is added."
      />

      <div className="mb-5 flex flex-wrap gap-2">
        {(["all", "unread", "transaction", "security", "system"] as const).map((tab) => (
          <Button
            key={tab}
            type="button"
            size="sm"
            variant={filter === tab ? "default" : "secondary"}
            onClick={() => setFilter(tab)}
            className="capitalize"
          >
            {tab}
          </Button>
        ))}
      </div>

      <Card>
        <CardContent className="divide-y divide-slate-400/10 p-4">
          {items.map((n) => (
            <div key={n.id} className="flex flex-col justify-between gap-3 py-4 sm:flex-row sm:items-center">
              <div className="flex items-start gap-3">
                <div className="mt-0.5 flex h-9 w-9 shrink-0 items-center justify-center rounded-xl border border-slate-400/15 bg-[#0C1224] text-[#43D9F5]">
                  {n.category === "security" ? (
                    <ShieldAlert className="h-4 w-4 text-[#F5B95B]" />
                  ) : n.category === "transaction" ? (
                    <Wallet className="h-4 w-4 text-[#35D6A0]" />
                  ) : (
                    <Bell className="h-4 w-4" />
                  )}
                </div>
                <div>
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="text-sm font-medium text-[#F5F7FF]">{n.title}</span>
                    {!n.read && <Badge variant="cyan">Unread</Badge>}
                    <Badge variant="outline" className="capitalize text-[10px]">{n.category}</Badge>
                  </div>
                  <p className="mt-1 text-xs text-[#9AA8C4]">{n.body}</p>
                  <p className="mt-1 font-mono text-[10px] text-[#6F7F9E]">
                    {formatDateTimeUTC(n.created_at)}
                  </p>
                </div>
              </div>
              {!n.read && (
                <Button type="button" size="sm" variant="secondary" onClick={() => markRead(n.id)}>
                  <Check className="h-3.5 w-3.5" /> Mark Read
                </Button>
              )}
            </div>
          ))}
        </CardContent>
      </Card>
    </PageFade>
  );
}
