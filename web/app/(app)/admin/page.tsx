"use client";

import Link from "next/link";
import { useQuery } from "@tanstack/react-query";
import { PageHeader } from "@/components/dashboard/PageHeader";
import { StatusBadge } from "@/components/dashboard/StatusBadge";
import { FeatureComingSoon } from "@/components/dashboard/StateCards";
import { PageFade } from "@/components/motion/MotionPrimitives";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { useSession } from "@/hooks/useSession";
import { reportRepository, riskRepository } from "@/lib/repositories";
import { SEED_USERS } from "@/mocks";
import { useUIStore } from "@/stores/uiStore";
import { ShieldAlert, ShieldCheck } from "lucide-react";

export default function AdminPage() {
  const { session } = useSession();
  const demoRole = useUIStore((s) => s.demoRole);
  const effectiveRoles = session?.mode === "mock" ? [demoRole] : (session?.user?.roles ?? ["user"]);
  const hasAdminClearance = effectiveRoles.includes("admin") || effectiveRoles.includes("reviewer");

  const merchantsQ = useQuery({ queryKey: ["merchants"], queryFn: () => reportRepository.listMerchants() });
  const riskQ = useQuery({ queryKey: ["risk"], queryFn: () => riskRepository.listRiskQueue() });

  if (!hasAdminClearance) {
    return (
      <PageFade>
        <div className="mx-auto max-w-lg py-16 text-center space-y-4">
          <div className="mx-auto flex h-14 w-14 items-center justify-center rounded-2xl bg-[#F16D83]/15 text-[#F16D83]">
            <ShieldAlert className="h-7 w-7" />
          </div>
          <h1 className="text-2xl font-semibold text-[#F5F7FF]">Admin / Reviewer Clearance Required</h1>
          <p className="text-sm text-[#9AA8C4]">
            Current role (<span className="font-mono text-[#F16D83]">{effectiveRoles.join(", ")}</span>) does not permit access to Admin Governance views. Real authorization is enforced by backend JWT claims and PostgreSQL RBAC.
          </p>
          <div className="flex justify-center gap-3">
            <Button asChild variant="secondary">
              <Link href="/dashboard">Return to Dashboard</Link>
            </Button>
            <Button asChild>
              <Link href="/dashboard/settings">Switch Demo Role</Link>
            </Button>
          </div>
        </div>
      </PageFade>
    );
  }

  return (
    <PageFade>
      <PageHeader
        title="Platform Governance & Admin Console"
        description="Role-aware oversight of platform health, users, merchants, DB least-privilege isolation, and audit logs."
        breadcrumbs={[{ label: "Paynest", href: "/dashboard" }, { label: "Admin" }]}
      />

      <FeatureComingSoon
        moduleName="Admin User & Audit Management APIs"
        backendStatus="Governance Demo + Backend RBAC Spec"
        notes="Users table stores reviewer roles (auth/000003 migration), and transfer stores immutable audit_log rows (transfer/000005). Admin UI renders governance previews cleanly until dedicated /v1/admin endpoints are added."
      />

      <div className="grid gap-6 lg:grid-cols-2">
        <Card>
          <CardHeader>
            <CardTitle className="flex items-center gap-2"><ShieldCheck className="h-4 w-4 text-[#35D6A0]" /> Users &amp; Roles Matrix</CardTitle>
          </CardHeader>
          <CardContent className="divide-y divide-slate-400/10">
            {SEED_USERS.map((u) => (
              <div key={u.id} className="flex items-center justify-between py-3 text-xs">
                <div>
                  <p className="font-medium text-[#F5F7FF]">{u.name} ({u.email})</p>
                  <p className="font-mono text-[10px] text-[#6F7F9E]">{u.id}</p>
                </div>
                <div className="flex gap-1.5">
                  {u.roles.map((r) => (
                    <Badge key={r} variant={r === "admin" ? "cyan" : r === "reviewer" ? "secondary" : "outline"}>
                      {r}
                    </Badge>
                  ))}
                </div>
              </div>
            ))}
          </CardContent>
        </Card>

        <Card>
          <CardHeader>
            <CardTitle>Microservice Health &amp; DB Least Privilege</CardTitle>
          </CardHeader>
          <CardContent className="space-y-2.5 text-xs">
            {[
              { svc: "gateway :8080", db: "stateless + Redis rate limit", status: "active" },
              { svc: "auth :8082", db: "auth (auth_app — no UPDATE on users)", status: "active" },
              { svc: "wallet :8081/:9081", db: "wallet (wallet_app — append-only ledger)", status: "active" },
              { svc: "transfer :8083", db: "transfer (transfer_app — append-only audit)", status: "active" },
              { svc: "notification :8084", db: "notification (notification_app)", status: "active" },
              { svc: "webhook :8085", db: "webhook (webhook_app)", status: "active" },
            ].map((row) => (
              <div key={row.svc} className="flex items-center justify-between rounded-lg border border-[var(--pn-border)] bg-[var(--pn-bg-secondary)] px-3 py-2">
                <div>
                  <p className="font-mono font-semibold text-[var(--pn-text)]">{row.svc}</p>
                  <p className="text-[11px] text-[var(--pn-text-secondary)]">{row.db}</p>
                </div>
                <StatusBadge status={row.status} />
              </div>
            ))}
          </CardContent>
        </Card>
      </div>

      <div className="mt-6 grid gap-6 lg:grid-cols-2">
        <Card>
          <CardHeader>
            <CardTitle>Merchant Oversight ({merchantsQ.data?.length ?? 0})</CardTitle>
          </CardHeader>
          <CardContent className="divide-y divide-slate-400/10">
            {(merchantsQ.data ?? []).map((m) => (
              <div key={m.id} className="flex items-center justify-between py-2.5 text-xs">
                <span className="text-[#F5F7FF]">{m.name}</span>
                <StatusBadge status={m.kybStatus} />
              </div>
            ))}
          </CardContent>
        </Card>

        <Card>
          <CardHeader>
            <CardTitle>Recent Risk Escalations ({riskQ.data?.length ?? 0})</CardTitle>
          </CardHeader>
          <CardContent className="divide-y divide-slate-400/10">
            {(riskQ.data ?? []).map((r) => (
              <div key={r.id} className="flex items-center justify-between py-2.5 text-xs">
                <span className="text-[#9AA8C4]">{r.account_label}</span>
                <StatusBadge status={r.status} />
              </div>
            ))}
          </CardContent>
        </Card>
      </div>
    </PageFade>
  );
}
