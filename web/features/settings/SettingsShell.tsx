"use client";

import Link from "next/link";
import { usePathname, useRouter } from "next/navigation";
import { useState, type ReactNode } from "react";
import { PageHeader } from "@/components/dashboard/PageHeader";
import { DemoModeBadge } from "@/components/dashboard/DemoModeBadge";
import { PageFade } from "@/components/motion/MotionPrimitives";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input, Label } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { useSession } from "@/hooks/useSession";
import { SEED_USERS } from "@/mocks";
import { useUIStore } from "@/stores/uiStore";
import { cn } from "@/lib/utils";
import type { UserRole } from "@/types/paynest";
import { Bell, CreditCard, LogOut, ShieldCheck, User, Users } from "lucide-react";
import { toast } from "sonner";

const SETTINGS_NAV = [
  { href: "/dashboard/settings/profile", label: "Profile", icon: User },
  { href: "/dashboard/settings/security", label: "Security & Sessions", icon: ShieldCheck },
  { href: "/dashboard/settings/notifications", label: "Notifications", icon: Bell },
  { href: "/dashboard/settings/team", label: "Team & Roles", icon: Users },
  { href: "/dashboard/settings/billing", label: "Billing & Plan", icon: CreditCard },
];

export function SettingsShell({ children }: { children?: ReactNode }) {
  const pathname = usePathname();

  return (
    <PageFade>
      <PageHeader
        title="Workspace Settings"
        description="Manage operator profile, EdDSA session cookies, notification routing, team access, and role preview controls."
        breadcrumbs={[{ label: "Paynest", href: "/dashboard" }, { label: "Settings" }]}
      />

      <div className="grid gap-6 lg:grid-cols-12">
        <aside className="lg:col-span-3">
          <nav
            aria-label="Settings sections"
            className="flex gap-1 overflow-x-auto rounded-xl border border-[var(--pn-border)] bg-[var(--pn-bg-secondary)] p-1.5 lg:flex-col"
          >
            {SETTINGS_NAV.map((item) => {
              const active =
                pathname === item.href ||
                (pathname === "/dashboard/settings" && item.href.endsWith("/profile")) ||
                (pathname === "/settings" && item.href.endsWith("/profile"));
              return (
                <Link
                  key={item.href}
                  href={item.href}
                  className={cn(
                    "flex shrink-0 items-center gap-2.5 rounded-lg px-3 py-2 text-xs font-medium transition-colors",
                    active
                      ? "bg-[var(--pn-surface-elevated)] text-[var(--pn-text)]"
                      : "text-[var(--pn-text-secondary)] hover:bg-white/[0.045] hover:text-[var(--pn-text)]",
                  )}
                >
                  <item.icon className={cn("h-4 w-4 shrink-0", active ? "text-[var(--pn-cyan)]" : "text-[var(--pn-text-muted)]")} />
                  <span>{item.label}</span>
                </Link>
              );
            })}
          </nav>
        </aside>

        <div className="space-y-6 lg:col-span-9">{children ?? <SettingsProfilePanel />}</div>
      </div>
    </PageFade>
  );
}

export function SettingsProfilePanel() {
  const { session } = useSession();
  const demoRole = useUIStore((s) => s.demoRole);
  const setDemoRole = useUIStore((s) => s.setDemoRole);
  const [displayName, setDisplayName] = useState(session?.user?.name || "Alice Mercer");

  return (
    <div className="space-y-6">
      <Card>
        <CardHeader>
          <CardTitle>Operator Identity (`/v1/auth/me`)</CardTitle>
          <CardDescription>Verified profile returned by Auth service or active demo workspace</CardDescription>
        </CardHeader>
        <CardContent className="space-y-4 text-xs">
          <div className="flex flex-wrap items-center gap-3">
            <DemoModeBadge />
            <Badge variant="outline" className="font-mono">ID: {session?.user?.id || "demo-user"}</Badge>
            <Badge variant="cyan" className="font-mono">
              Roles: {(session?.user?.roles ?? [demoRole]).join(", ")}
            </Badge>
          </div>
          <div className="grid max-w-lg gap-4 sm:grid-cols-2">
            <div className="space-y-1.5">
              <Label htmlFor="prof-name">Display Name</Label>
              <Input id="prof-name" value={displayName} onChange={(e) => setDisplayName(e.target.value)} />
            </div>
            <div className="space-y-1.5">
              <Label htmlFor="prof-email">Work Email</Label>
              <Input id="prof-email" disabled value={session?.user?.email || "alice@paynest.demo"} />
            </div>
          </div>
          <Button type="button" size="sm" onClick={() => toast.success("Display name saved in local UI preview")}>
            Save Preferences
          </Button>
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle>Demo RBAC Role Previewer</CardTitle>
          <CardDescription>Test how role-aware routes like `/admin` enforce authorization cleanly (demo mode only)</CardDescription>
        </CardHeader>
        <CardContent className="max-w-sm space-y-3">
          <Select value={demoRole} onValueChange={(v) => setDemoRole(v as UserRole)}>
            <SelectTrigger aria-label="Demo role switcher">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="admin">admin (Full governance access)</SelectItem>
              <SelectItem value="reviewer">reviewer (Risk &amp; audit access)</SelectItem>
              <SelectItem value="user">user (Standard operator — /admin denied)</SelectItem>
            </SelectContent>
          </Select>
        </CardContent>
      </Card>
    </div>
  );
}

export function SettingsSecurityPanel() {
  const router = useRouter();
  const { logout } = useSession();

  const handleLogout = async () => {
    await logout();
    toast.success("Session revoked and cookies cleared");
    router.push("/login");
  };

  return (
    <div className="space-y-6">
      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2">
            <ShieldCheck className="h-4 w-4 text-[var(--pn-success)]" /> Cryptographic Session Security
          </CardTitle>
        </CardHeader>
        <CardContent className="space-y-2.5 text-xs leading-relaxed text-[var(--pn-text-secondary)]">
          <p>• Access JWT TTL: 15 minutes (`Ed25519`), managed inside server HttpOnly BFF cookies when in live API mode.</p>
          <p>• Refresh token rotation automatically invalidates entire token chains upon reuse detection.</p>
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle>Active Session Control</CardTitle>
          <CardDescription>Calls POST /api/auth/logout -&gt; Gateway POST /v1/auth/logout</CardDescription>
        </CardHeader>
        <CardContent>
          <Button type="button" variant="destructive" onClick={handleLogout}>
            <LogOut className="h-4 w-4" /> Sign Out &amp; Revoke Session
          </Button>
        </CardContent>
      </Card>
    </div>
  );
}

export function SettingsNotificationsPanel() {
  return (
    <Card>
      <CardHeader>
        <CardTitle>Alert Routing Preferences</CardTitle>
        <CardDescription>Dispatched by NATS JetStream + SMTP (`cmd/notification`)</CardDescription>
      </CardHeader>
      <CardContent className="space-y-3 text-xs text-[var(--pn-text-secondary)]">
        <p>• Transfer completions, risk escalations, and failed reversals emit transactional outbox events to NATS.</p>
        <p>• Failed webhook retries &amp; dead-letter replays log directly into PostgreSQL `dead_letters`.</p>
        <Button asChild size="sm" variant="secondary">
          <Link href="/notifications">Open Notification Center</Link>
        </Button>
      </CardContent>
    </Card>
  );
}

export function SettingsTeamPanel() {
  return (
    <Card>
      <CardHeader>
        <CardTitle>Team Members &amp; Database Roles</CardTitle>
        <CardDescription>Preview of seeded demo operators &amp; PostgreSQL reviewer scopes</CardDescription>
      </CardHeader>
      <CardContent className="divide-y divide-[var(--pn-border-subtle)] text-xs">
        {SEED_USERS.map((u) => (
          <div key={u.id} className="flex flex-wrap items-center justify-between gap-2 py-3">
            <div>
              <p className="font-medium text-[var(--pn-text)]">{u.name} ({u.email})</p>
              <p className="font-mono text-[10px] text-[var(--pn-text-muted)]">{u.id}</p>
            </div>
            <div className="flex gap-1.5">
              {u.roles.map((r) => (
                <Badge key={r} variant={r === "admin" ? "cyan" : "outline"}>{r}</Badge>
              ))}
            </div>
          </div>
        ))}
      </CardContent>
    </Card>
  );
}

export function SettingsBillingPanel() {
  return (
    <Card>
      <CardHeader>
        <CardTitle>Infrastructure Plan &amp; Metering</CardTitle>
        <CardDescription>Honest architectural deployment overview (no fabricated billing invoices)</CardDescription>
      </CardHeader>
      <CardContent className="space-y-3 text-xs text-[var(--pn-text-secondary)]">
        <div className="rounded-lg border border-[var(--pn-border)] bg-[var(--pn-bg-secondary)] p-4">
          <p className="font-semibold text-[var(--pn-text)]">Active Architecture Mode: MIT / Local + Neon Ready</p>
          <p className="mt-1">Connect your own Neon organization, Postgres branches, and S3 bucket without SaaS platform surcharges.</p>
        </div>
        <Button asChild size="sm" variant="secondary">
          <Link href="/pricing">Compare Deployment Topologies</Link>
        </Button>
      </CardContent>
    </Card>
  );
}
