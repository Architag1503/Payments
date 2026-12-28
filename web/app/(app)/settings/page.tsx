"use client";

import { useRouter } from "next/navigation";
import { PageHeader } from "@/components/dashboard/PageHeader";
import { DemoModeBadge } from "@/components/dashboard/DemoModeBadge";
import { PageFade } from "@/components/motion/MotionPrimitives";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/overlays";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { useSession } from "@/hooks/useSession";
import { useUIStore } from "@/stores/uiStore";
import type { UserRole } from "@/types/paynest";
import { LogOut, ShieldCheck } from "lucide-react";
import { toast } from "sonner";

export default function SettingsPage() {
  const router = useRouter();
  const { session, logout } = useSession();
  const demoRole = useUIStore((s) => s.demoRole);
  const setDemoRole = useUIStore((s) => s.setDemoRole);

  const handleLogout = async () => {
    await logout();
    toast.success("Session revoked and cookies cleared");
    router.push("/login");
  };

  return (
    <PageFade>
      <PageHeader
        title="Workspace Settings"
        description="Manage operator profile, EdDSA session cookies, preferences, and role-preview controls."
        breadcrumbs={[{ label: "Paynest", href: "/dashboard" }, { label: "Settings" }]}
      />

      <Tabs defaultValue="profile" className="w-full">
        <TabsList className="flex-wrap h-auto">
          <TabsTrigger value="profile">Profile</TabsTrigger>
          <TabsTrigger value="security">Security</TabsTrigger>
          <TabsTrigger value="sessions">Sessions</TabsTrigger>
          <TabsTrigger value="notifications">Notifications</TabsTrigger>
          <TabsTrigger value="preferences">Preferences</TabsTrigger>
        </TabsList>

        <TabsContent value="profile">
          <Card>
            <CardHeader>
              <CardTitle>Operator Identity (`/v1/auth/me`)</CardTitle>
              <CardDescription>Verified profile returned by Auth service or active demo workspace</CardDescription>
            </CardHeader>
            <CardContent className="space-y-3 text-xs">
              <div className="flex items-center gap-3">
                <DemoModeBadge />
                <Badge variant="outline" className="font-mono">ID: {session?.user?.id || "demo-user"}</Badge>
              </div>
              <p><span className="text-[#6F7F9E]">Email:</span> <span className="text-[#F5F7FF]">{session?.user?.email || "alice@paynest.demo"}</span></p>
              <p><span className="text-[#6F7F9E]">Roles:</span> <span className="font-mono text-[#43D9F5]">{(session?.user?.roles ?? [demoRole]).join(", ")}</span></p>
            </CardContent>
          </Card>
        </TabsContent>

        <TabsContent value="security">
          <Card>
            <CardHeader>
              <CardTitle className="flex items-center gap-2"><ShieldCheck className="h-4 w-4 text-[#35D6A0]" /> Cryptographic Session Security</CardTitle>
            </CardHeader>
            <CardContent className="space-y-3 text-xs text-[#9AA8C4]">
              <p>• Access JWT TTL: 15 minutes (`Ed25519`), stored solely in server HttpOnly BFF cookie in live API mode.</p>
              <p>• Refresh token rotation revokes entire token families automatically on reuse detection.</p>
            </CardContent>
          </Card>
        </TabsContent>

        <TabsContent value="sessions">
          <Card>
            <CardHeader>
              <CardTitle>Active Session Control</CardTitle>
              <CardDescription>Calls POST /api/auth/logout -&gt; Gateway POST /v1/auth/logout</CardDescription>
            </CardHeader>
            <CardContent className="space-y-4 text-xs">
              <p className="text-[#9AA8C4]">Signing out revokes the active refresh token family in Auth PostgreSQL and clears BFF cookies.</p>
              <Button type="button" variant="destructive" onClick={handleLogout}>
                <LogOut className="h-4 w-4" /> Sign Out &amp; Revoke Session
              </Button>
            </CardContent>
          </Card>
        </TabsContent>

        <TabsContent value="notifications">
          <Card>
            <CardHeader>
              <CardTitle>Alert Routing Preferences</CardTitle>
              <CardDescription>Notification dispatch uses NATS JetStream + SMTP (`cmd/notification`)</CardDescription>
            </CardHeader>
            <CardContent className="space-y-2 text-xs text-[#9AA8C4]">
              <p>• Transfer completions &amp; failures: Delivered asynchronously via outbox + SMTP.</p>
              <p>• Webhook retries &amp; dead-letter replays: Logged under `dead_letters` table.</p>
            </CardContent>
          </Card>
        </TabsContent>

        <TabsContent value="preferences">
          <Card>
            <CardHeader>
              <CardTitle>Demo RBAC Role Previewer</CardTitle>
              <CardDescription>Test how role-aware routes like `/admin` enforce authorization cleanly (demo mode only)</CardDescription>
            </CardHeader>
            <CardContent className="space-y-3 max-w-sm">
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
        </TabsContent>
      </Tabs>
    </PageFade>
  );
}
