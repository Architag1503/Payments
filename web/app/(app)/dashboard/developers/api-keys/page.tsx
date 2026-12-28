"use client";

import { useState } from "react";
import { PageHeader } from "@/components/dashboard/PageHeader";
import { StatusBadge } from "@/components/dashboard/StatusBadge";
import { CopyButton } from "@/components/dashboard/ActionButtons";
import { ConfirmDialog, FeatureComingSoon } from "@/components/dashboard/StateCards";
import { PageFade } from "@/components/motion/MotionPrimitives";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input, Label } from "@/components/ui/input";
import { formatDateUTC } from "@/lib/utils";
import { Plus, Trash2 } from "lucide-react";
import { toast } from "sonner";

interface DemoKey {
  id: string;
  name: string;
  prefix: string;
  environment: "sandbox" | "production";
  createdAt: string;
  lastUsed: string;
  status: "active" | "canceled";
}

const INITIAL_KEYS: DemoKey[] = [
  {
    id: "key-demo-01",
    name: "Treasury Settlement Worker",
    prefix: "pk_demo_9f2a••••••8b11",
    environment: "sandbox",
    createdAt: "2026-12-12T10:00:00Z",
    lastUsed: "2026-12-28T09:12:00Z",
    status: "active",
  },
  {
    id: "key-demo-02",
    name: "Webhook Relay Verifier",
    prefix: "pk_demo_4c7e••••••2d04",
    environment: "production",
    createdAt: "2026-12-18T14:22:00Z",
    lastUsed: "2026-12-27T18:45:00Z",
    status: "active",
  },
];

export default function ApiKeysPage() {
  const [keys, setKeys] = useState<DemoKey[]>(INITIAL_KEYS);
  const [createOpen, setCreateOpen] = useState(false);
  const [keyName, setKeyName] = useState("");
  const [env, setEnv] = useState<"sandbox" | "production">("sandbox");
  const [revealedOnce, setRevealedOnce] = useState<string | null>(null);
  const [revokeId, setRevokeId] = useState<string | null>(null);

  const createDemoKey = () => {
    if (!keyName.trim()) {
      toast.error("Enter a descriptive key label");
      return;
    }
    const tokenOnce = `pn_demo_token_${Math.random().toString(36).slice(2, 14)}`;
    const newItem: DemoKey = {
      id: `key-demo-${Date.now().toString().slice(-4)}`,
      name: keyName.trim(),
      prefix: `${tokenOnce.slice(0, 12)}••••••`,
      environment: env,
      createdAt: new Date().toISOString(),
      lastUsed: "Never",
      status: "active",
    };
    setKeys((prev) => [newItem, ...prev]);
    setRevealedOnce(tokenOnce);
    setKeyName("");
    toast.success("Demo preview key generated (one-time view)");
  };

  const revokeKey = () => {
    if (!revokeId) return;
    setKeys((prev) => prev.map((k) => (k.id === revokeId ? { ...k, status: "canceled" } : k)));
    setRevokeId(null);
    toast.success("Demo key marked revoked");
  };

  return (
    <PageFade>
      <PageHeader
        title="API Keys & Access Credentials"
        description="View credential prefixes, environments, and revocation controls. Full keys never reappear after creation."
        breadcrumbs={[
          { label: "Paynest", href: "/dashboard" },
          { label: "Developers", href: "/dashboard/developers" },
          { label: "API Keys" },
        ]}
        badgeLabel="DEMO CREDENTIALS VIEW"
        forceDemo
        actions={
          <Button
            type="button"
            size="sm"
            onClick={() => {
              setRevealedOnce(null);
              setCreateOpen(true);
            }}
          >
            <Plus className="h-4 w-4" /> Create Preview Key
          </Button>
        }
      />

      <FeatureComingSoon
        moduleName="Go Auth Uses Ed25519 JWTs (/v1/auth/login)"
        backendStatus="Preview Key Management"
        notes="The Go Gateway authenticates API clients using short-lived Ed25519 JWTs rather than static merchant API keys. Key creation here demonstrates masked one-time display security in demo mode."
      />

      <Card>
        <CardHeader>
          <CardTitle>Workspace Keys</CardTitle>
          <CardDescription>Complete secret values are masked permanently after creation</CardDescription>
        </CardHeader>
        <CardContent className="divide-y divide-[var(--pn-border-subtle)]">
          {keys.map((k) => (
            <div key={k.id} className="flex flex-wrap items-center justify-between gap-4 py-3.5 text-xs">
              <div className="space-y-1">
                <div className="flex items-center gap-2">
                  <span className="font-medium text-[var(--pn-text)]">{k.name}</span>
                  <Badge variant={k.environment === "production" ? "warning" : "outline"} className="font-mono text-[10px]">
                    {k.environment}
                  </Badge>
                  <StatusBadge status={k.status} />
                </div>
                <p className="font-mono text-[var(--pn-cyan)]">{k.prefix}</p>
                <p className="font-mono text-[10px] text-[var(--pn-text-muted)]">
                  Created {formatDateUTC(k.createdAt)} • Last used: {k.lastUsed === "Never" ? "Never" : formatDateUTC(k.lastUsed)}
                </p>
              </div>
              {k.status === "active" && (
                <Button type="button" size="sm" variant="destructive" onClick={() => setRevokeId(k.id)}>
                  <Trash2 className="h-3.5 w-3.5" /> Revoke
                </Button>
              )}
            </div>
          ))}
        </CardContent>
      </Card>

      <Dialog open={createOpen} onOpenChange={setCreateOpen}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>Create Preview Key</DialogTitle>
            <DialogDescription>Demonstrates one-time token revelation without storing live secrets.</DialogDescription>
          </DialogHeader>
          {revealedOnce ? (
            <div className="space-y-4">
              <p className="text-xs text-[#F8CB6E]">Copy this preview key now — only its masked prefix remains visible afterward.</p>
              <div className="flex items-center justify-between gap-2 rounded-lg border border-[var(--pn-border-strong)] bg-[var(--pn-bg)] p-3 font-mono text-xs text-[var(--pn-cyan)]">
                <span className="truncate">{revealedOnce}</span>
                <CopyButton value={revealedOnce} />
              </div>
              <Button type="button" className="w-full" onClick={() => setCreateOpen(false)}>Done</Button>
            </div>
          ) : (
            <div className="space-y-4">
              <div className="space-y-1.5">
                <Label htmlFor="key-name" requiredMark>Key Name</Label>
                <Input id="key-name" placeholder="Analytics Reporter" value={keyName} onChange={(e) => setKeyName(e.target.value)} />
              </div>
              <div className="flex gap-2">
                {(["sandbox", "production"] as const).map((e) => (
                  <Button
                    key={e}
                    type="button"
                    size="sm"
                    variant={env === e ? "secondary" : "ghost"}
                    onClick={() => setEnv(e)}
                    className="capitalize"
                  >
                    {e}
                  </Button>
                ))}
              </div>
              <div className="flex justify-end gap-2">
                <Button type="button" variant="ghost" onClick={() => setCreateOpen(false)}>Cancel</Button>
                <Button type="button" onClick={createDemoKey}>Generate Preview</Button>
              </div>
            </div>
          )}
        </DialogContent>
      </Dialog>

      <ConfirmDialog
        open={!!revokeId}
        onOpenChange={(o) => !o && setRevokeId(null)}
        title="Revoke Preview Key"
        description="Revoking prevents future simulated calls with this demo credential. Continue?"
        confirmLabel="Revoke Key"
        confirmVariant="destructive"
        onConfirm={revokeKey}
      />
    </PageFade>
  );
}
