"use client";

import Link from "next/link";
import { usePathname } from "next/navigation";
import { PaynestLogo } from "@/components/PaynestLogo";
import { Sheet, SheetContent, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { useSession } from "@/hooks/useSession";
import { useUIStore, type WorkspaceId } from "@/stores/uiStore";
import { cn } from "@/lib/utils";
import type { LucideIcon } from "lucide-react";
import {
  Activity,
  ArrowLeftRight,
  Bell,
  Building2,
  CheckSquare,
  Code2,
  CreditCard,
  FileBarChart2,
  FileText,
  GitBranch,
  Globe,
  KeyRound,
  LayoutDashboard,
  Lock,
  PanelLeftClose,
  PanelLeftOpen,
  Radio,
  ReceiptText,
  RefreshCw,
  Scale,
  Settings,
  ShieldAlert,
  ShieldCheck,
  Split,
  Users,
  Wallet,
  Webhook,
} from "lucide-react";

export interface NavItem {
  href: string;
  label: string;
  icon: LucideIcon;
  matchPrefixes?: string[];
  adminOnly?: boolean;
}

export interface NavGroup {
  title: string;
  items: NavItem[];
}

export const NAV_GROUPS: NavGroup[] = [
  {
    title: "Overview",
    items: [{ href: "/dashboard", label: "Dashboard", icon: LayoutDashboard }],
  },
  {
    title: "Money",
    items: [
      { href: "/dashboard/wallets", label: "Wallets", icon: Wallet, matchPrefixes: ["/dashboard/wallets", "/wallet"] },
      { href: "/dashboard/transactions", label: "Transactions", icon: ReceiptText, matchPrefixes: ["/dashboard/transactions", "/transactions"] },
      { href: "/dashboard/transfers", label: "Transfers", icon: ArrowLeftRight, matchPrefixes: ["/dashboard/transfers", "/transfers"] },
      { href: "/currencies", label: "Currencies (FX)", icon: Globe },
      { href: "/dashboard/payment-links", label: "Payment Links", icon: CreditCard, matchPrefixes: ["/dashboard/payment-links", "/payment-links"] },
    ],
  },
  {
    title: "Customers",
    items: [
      { href: "/dashboard/customers", label: "Customers", icon: Users },
      { href: "/dashboard/merchants", label: "Merchants", icon: Building2, matchPrefixes: ["/dashboard/merchants", "/merchants"] },
    ],
  },
  {
    title: "Billing",
    items: [
      { href: "/dashboard/subscriptions", label: "Subscriptions", icon: RefreshCw, matchPrefixes: ["/dashboard/subscriptions", "/subscriptions"] },
      { href: "/dashboard/invoices", label: "Invoices", icon: FileText },
    ],
  },
  {
    title: "Operations",
    items: [
      { href: "/dashboard/disputes", label: "Disputes", icon: Activity, matchPrefixes: ["/dashboard/disputes", "/disputes"] },
      { href: "/dashboard/reconciliation", label: "Reconciliation", icon: Scale, matchPrefixes: ["/dashboard/reconciliation", "/reconciliation"] },
      { href: "/dashboard/risk", label: "Risk Monitoring", icon: ShieldAlert, matchPrefixes: ["/dashboard/risk", "/risk"] },
      { href: "/approvals", label: "Approvals", icon: CheckSquare },
      { href: "/escrow", label: "Escrow", icon: Lock },
      { href: "/splits", label: "Splits", icon: Split },
      { href: "/routing", label: "Smart Routing", icon: GitBranch },
      { href: "/reports", label: "Reports", icon: FileBarChart2 },
    ],
  },
  {
    title: "Developers",
    items: [
      { href: "/dashboard/developers", label: "Developer Hub", icon: Code2 },
      { href: "/dashboard/developers/api-keys", label: "API Keys", icon: KeyRound },
      { href: "/dashboard/developers/webhooks", label: "Webhooks", icon: Webhook, matchPrefixes: ["/dashboard/developers/webhooks", "/webhooks"] },
      { href: "/dashboard/developers/events", label: "Events", icon: Radio },
    ],
  },
  {
    title: "Preferences",
    items: [
      { href: "/dashboard/settings", label: "Settings", icon: Settings, matchPrefixes: ["/dashboard/settings", "/settings"] },
      { href: "/notifications", label: "Notifications", icon: Bell },
      { href: "/admin", label: "Admin Console", icon: ShieldCheck, adminOnly: true },
    ],
  },
];

function WorkspaceSwitcher({ collapsed }: { collapsed: boolean }) {
  const activeWorkspace = useUIStore((s) => s.activeWorkspace);
  const setActiveWorkspace = useUIStore((s) => s.setActiveWorkspace);

  if (collapsed) {
    return (
      <div className="border-b border-[var(--pn-border-subtle)] px-2.5 py-2.5 text-center">
        <span className="inline-flex h-8 w-8 items-center justify-center rounded-lg border border-[var(--pn-border-strong)] bg-[var(--pn-surface)] font-mono text-[11px] font-semibold text-[var(--pn-cyan)]">
          PN
        </span>
      </div>
    );
  }

  return (
    <div className="border-b border-[var(--pn-border-subtle)] px-3 py-2.5">
      <Select value={activeWorkspace} onValueChange={(v) => setActiveWorkspace(v as WorkspaceId)}>
        <SelectTrigger aria-label="Select workspace" className="h-8 bg-[var(--pn-surface)] text-xs">
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          <SelectItem value="paynest-core">Paynest Core (USD)</SelectItem>
          <SelectItem value="paynest-eu">Paynest Europe (EUR)</SelectItem>
          <SelectItem value="paynest-apac">Paynest APAC (Demo)</SelectItem>
        </SelectContent>
      </Select>
    </div>
  );
}

function SidebarLinks({ collapsed, onNavigate }: { collapsed: boolean; onNavigate?: () => void }) {
  const pathname = usePathname();
  const { session } = useSession();
  const demoRole = useUIStore((s) => s.demoRole);
  const roles = session?.mode === "mock" ? [demoRole] : (session?.user?.roles ?? ["user"]);
  const canViewAdmin = roles.includes("admin") || roles.includes("reviewer");

  return (
    <nav className="flex-1 divide-y divide-[var(--pn-border-subtle)] overflow-y-auto px-2.5 py-3" aria-label="Dashboard Navigation">
      {NAV_GROUPS.map((group) => {
        const visibleItems = group.items.filter((it) => !it.adminOnly || canViewAdmin);
        if (visibleItems.length === 0) return null;

        return (
          <div key={group.title} className="space-y-0.5 py-2.5 first:pt-1">
            {!collapsed && (
              <p className="px-2.5 pb-1.5 font-mono text-[10px] font-semibold uppercase tracking-[0.1em] text-[var(--pn-text-muted)]">
                {group.title}
              </p>
            )}
            {visibleItems.map((item) => {
              const prefixes = item.matchPrefixes ?? [item.href];
              const active =
                item.href === "/dashboard" || item.href === "/dashboard/developers"
                  ? pathname === item.href
                  : prefixes.some((p) => pathname === p || pathname.startsWith(p + "/"));

              return (
                <Link
                  key={item.href}
                  href={item.href}
                  onClick={onNavigate}
                  title={collapsed ? item.label : undefined}
                  className={cn(
                    "relative flex items-center gap-2.5 rounded-lg px-2.5 py-2 text-xs font-medium transition-colors duration-150",
                    collapsed && "justify-center px-0",
                    active
                      ? "bg-[var(--pn-surface-elevated)] text-[var(--pn-text)]"
                      : "text-[var(--pn-text-secondary)] hover:bg-white/[0.045] hover:text-[var(--pn-text)]",
                  )}
                >
                  {active && !collapsed && (
                    <span className="absolute left-0 top-1.5 bottom-1.5 w-[2px] rounded-full bg-[var(--pn-primary)]" aria-hidden="true" />
                  )}
                  <item.icon className={cn("h-4 w-4 shrink-0", active ? "text-[var(--pn-cyan)]" : "text-[var(--pn-text-muted)]")} />
                  {!collapsed && <span className="truncate">{item.label}</span>}
                </Link>
              );
            })}
          </div>
        );
      })}
    </nav>
  );
}

export function AppSidebar() {
  const collapsed = useUIStore((s) => s.sidebarCollapsed);
  const toggleSidebar = useUIStore((s) => s.toggleSidebar);
  const mobileOpen = useUIStore((s) => s.mobileNavOpen);
  const setMobileOpen = useUIStore((s) => s.setMobileNavOpen);

  return (
    <>
      {/* Desktop Sticky Rail */}
      <aside
        className={cn(
          "sticky top-0 hidden h-screen shrink-0 flex-col border-r border-[var(--pn-border)] bg-[var(--pn-bg-secondary)] transition-all duration-200 lg:flex",
          collapsed ? "w-[72px]" : "w-64",
        )}
      >
        <div className="flex h-16 shrink-0 items-center justify-between border-b border-[var(--pn-border)] px-3.5">
          <Link href="/dashboard" aria-label="Paynest Dashboard">
            <PaynestLogo collapsed={collapsed} size="sm" />
          </Link>
          <button
            type="button"
            onClick={toggleSidebar}
            aria-label={collapsed ? "Expand sidebar" : "Collapse sidebar"}
            className="rounded-lg p-1.5 text-[var(--pn-text-secondary)] transition-colors hover:bg-white/[0.06] hover:text-white cursor-pointer"
          >
            {collapsed ? <PanelLeftOpen className="h-4 w-4" /> : <PanelLeftClose className="h-4 w-4" />}
          </button>
        </div>

        <WorkspaceSwitcher collapsed={collapsed} />
        <SidebarLinks collapsed={collapsed} />
      </aside>

      {/* Mobile Drawer Navigation */}
      <Sheet open={mobileOpen} onOpenChange={setMobileOpen}>
        <SheetContent side="left" className="p-0">
          <SheetHeader className="mb-0 border-b border-[var(--pn-border)] px-4 py-4">
            <SheetTitle>
              <PaynestLogo size="sm" />
            </SheetTitle>
          </SheetHeader>
          <WorkspaceSwitcher collapsed={false} />
          <SidebarLinks collapsed={false} onNavigate={() => setMobileOpen(false)} />
        </SheetContent>
      </Sheet>
    </>
  );
}
