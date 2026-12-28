"use client";

import Link from "next/link";
import { usePathname } from "next/navigation";
import { PaynestLogo } from "@/components/PaynestLogo";
import { Sheet, SheetContent, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { useUIStore } from "@/stores/uiStore";
import { cn } from "@/lib/utils";
import {
  Activity,
  ArrowLeftRight,
  Bell,
  Building2,
  CheckSquare,
  Code2,
  CreditCard,
  FileBarChart2,
  GitBranch,
  Globe,
  LayoutDashboard,
  Lock,
  PanelLeftClose,
  PanelLeftOpen,
  ReceiptText,
  RefreshCw,
  Scale,
  Settings,
  ShieldAlert,
  ShieldCheck,
  Split,
  Wallet,
  Webhook,
} from "lucide-react";

export const NAV_GROUPS = [
  {
    title: "Overview",
    items: [{ href: "/dashboard", label: "Dashboard", icon: LayoutDashboard }],
  },
  {
    title: "Money & Ledger",
    items: [
      { href: "/wallet", label: "Wallet", icon: Wallet },
      { href: "/transactions", label: "Transactions", icon: ReceiptText },
      { href: "/transfers", label: "Transfers", icon: ArrowLeftRight },
      { href: "/currencies", label: "Currencies (FX)", icon: Globe },
    ],
  },
  {
    title: "Payment Modules",
    items: [
      { href: "/payment-links", label: "Payment Links", icon: CreditCard },
      { href: "/subscriptions", label: "Subscriptions", icon: RefreshCw },
      { href: "/routing", label: "Smart Routing", icon: GitBranch },
      { href: "/escrow", label: "Escrow", icon: Lock },
      { href: "/splits", label: "Splits", icon: Split },
      { href: "/approvals", label: "Approvals", icon: CheckSquare },
    ],
  },
  {
    title: "Risk & Finance",
    items: [
      { href: "/risk", label: "Risk Management", icon: ShieldAlert },
      { href: "/disputes", label: "Disputes", icon: Activity },
      { href: "/reconciliation", label: "Reconciliation", icon: Scale },
      { href: "/merchants", label: "Merchants", icon: Building2 },
      { href: "/reports", label: "Reports", icon: FileBarChart2 },
    ],
  },
  {
    title: "Platform",
    items: [
      { href: "/developers", label: "Developers", icon: Code2 },
      { href: "/webhooks", label: "Webhooks", icon: Webhook },
      { href: "/notifications", label: "Notifications", icon: Bell },
      { href: "/settings", label: "Settings", icon: Settings },
      { href: "/admin", label: "Admin Console", icon: ShieldCheck },
    ],
  },
];

function SidebarLinks({ collapsed, onNavigate }: { collapsed: boolean; onNavigate?: () => void }) {
  const pathname = usePathname();

  return (
    <nav className="flex-1 space-y-5 overflow-y-auto px-2.5 py-4" aria-label="Dashboard Navigation">
      {NAV_GROUPS.map((group) => (
        <div key={group.title} className="space-y-1">
          {!collapsed && (
            <p className="px-2.5 pb-1 text-[10px] font-semibold uppercase tracking-wider text-[#6F7F9E]">
              {group.title}
            </p>
          )}
          {group.items.map((item) => {
            const active = pathname === item.href || pathname.startsWith(item.href + "/");
            return (
              <Link
                key={item.href}
                href={item.href}
                onClick={onNavigate}
                title={collapsed ? item.label : undefined}
                className={cn(
                  "flex items-center gap-3 rounded-xl px-2.5 py-2 text-xs font-medium transition-colors",
                  collapsed && "justify-center px-0",
                  active
                    ? "bg-gradient-to-r from-[#4F8CFF]/20 to-[#815BFF]/10 text-[#F5F7FF] border border-[#4F8CFF]/30"
                    : "text-[#9AA8C4] hover:bg-white/[0.05] hover:text-[#F5F7FF] border border-transparent",
                )}
              >
                <item.icon className={cn("h-4 w-4 shrink-0", active ? "text-[#43D9F5]" : "text-[#9AA8C4]")} />
                {!collapsed && <span className="truncate">{item.label}</span>}
              </Link>
            );
          })}
        </div>
      ))}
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
      {/* Desktop rail */}
      <aside
        className={cn(
          "hidden shrink-0 flex-col border-r border-slate-400/[0.13] bg-[#0A0F20] transition-all duration-200 lg:flex",
          collapsed ? "w-[72px]" : "w-64",
        )}
      >
        <div className="flex h-16 items-center justify-between border-b border-slate-400/[0.12] px-3.5">
          <Link href="/dashboard" aria-label="Paynest Dashboard">
            <PaynestLogo collapsed={collapsed} size="sm" />
          </Link>
          <button
            type="button"
            onClick={toggleSidebar}
            aria-label={collapsed ? "Expand sidebar" : "Collapse sidebar"}
            className="rounded-lg p-1.5 text-[#9AA8C4] hover:bg-white/[0.06] hover:text-white cursor-pointer"
          >
            {collapsed ? <PanelLeftOpen className="h-4 w-4" /> : <PanelLeftClose className="h-4 w-4" />}
          </button>
        </div>

        <SidebarLinks collapsed={collapsed} />
      </aside>

      {/* Mobile slide-over drawer */}
      <Sheet open={mobileOpen} onOpenChange={setMobileOpen}>
        <SheetContent side="left" className="p-0">
          <SheetHeader className="border-b border-slate-400/[0.12] px-4 py-4 mb-0">
            <SheetTitle>
              <PaynestLogo size="sm" />
            </SheetTitle>
          </SheetHeader>
          <SidebarLinks collapsed={false} onNavigate={() => setMobileOpen(false)} />
        </SheetContent>
      </Sheet>
    </>
  );
}
