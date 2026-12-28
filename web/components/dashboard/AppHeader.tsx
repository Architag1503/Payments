"use client";

import Link from "next/link";
import { useRouter } from "next/navigation";
import { useEffect } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Command } from "cmdk";
import { Dialog, DialogContent, DialogTitle } from "@/components/ui/dialog";
import { Button } from "@/components/ui/button";
import { DemoModeBadge } from "@/components/dashboard/DemoModeBadge";
import { DateRangePicker } from "@/components/forms/FinancialInputs";
import { NAV_GROUPS } from "@/components/dashboard/AppSidebar";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/overlays";
import { notificationRepository } from "@/lib/repositories";
import { useSession } from "@/hooks/useSession";
import { useUIStore } from "@/stores/uiStore";
import { Bell, LogOut, Menu, Search, Settings, ShieldCheck, User } from "lucide-react";
import { toast } from "sonner";

export function CommandPalette() {
  const router = useRouter();
  const open = useUIStore((s) => s.commandOpen);
  const setOpen = useUIStore((s) => s.setCommandOpen);

  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k") {
        e.preventDefault();
        setOpen(!open);
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [open, setOpen]);

  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogContent className="overflow-hidden p-0 max-w-xl">
        <DialogTitle className="sr-only">Paynest Command Palette</DialogTitle>
        <Command className="bg-[#111A30] text-[#F5F7FF]">
          <div className="flex items-center border-b border-slate-400/15 px-3">
            <Search className="mr-2 h-4 w-4 text-[#9AA8C4]" />
            <Command.Input
              placeholder="Jump to module, ledger, transfer, or settings…"
              className="h-12 w-full bg-transparent text-sm text-[#F5F7FF] placeholder:text-[#6F7F9E] focus:outline-none"
            />
          </div>
          <Command.List className="max-h-80 overflow-y-auto p-2">
            <Command.Empty className="py-8 text-center text-xs text-[#6F7F9E]">
              No matching Paynest modules found.
            </Command.Empty>
            {NAV_GROUPS.map((group) => (
              <Command.Group
                key={group.title}
                heading={group.title}
                className="px-2 py-1.5 text-[10px] font-semibold uppercase tracking-wider text-[#6F7F9E]"
              >
                {group.items.map((item) => (
                  <Command.Item
                    key={item.href}
                    value={`${group.title} ${item.label} ${item.href}`}
                    onSelect={() => {
                      setOpen(false);
                      router.push(item.href);
                    }}
                    className="flex cursor-pointer items-center gap-2.5 rounded-lg px-2.5 py-2 text-xs text-[#E2E8F8] aria-selected:bg-[#4F8CFF]/20 aria-selected:text-white"
                  >
                    <item.icon className="h-4 w-4 text-[#43D9F5]" />
                    <span>{item.label}</span>
                  </Command.Item>
                ))}
              </Command.Group>
            ))}
          </Command.List>
        </Command>
      </DialogContent>
    </Dialog>
  );
}

export function AppHeader() {
  const router = useRouter();
  const qc = useQueryClient();
  const setMobileOpen = useUIStore((s) => s.setMobileNavOpen);
  const setCommandOpen = useUIStore((s) => s.setCommandOpen);
  const demoRole = useUIStore((s) => s.demoRole);
  const { session, logout } = useSession();

  const { data: notifications = [] } = useQuery({
    queryKey: ["notifications"],
    queryFn: () => notificationRepository.listNotifications(),
  });
  const unreadCount = notifications.filter((n) => !n.read).length;

  const markRead = async (id: string) => {
    await notificationRepository.markRead(id);
    await qc.invalidateQueries({ queryKey: ["notifications"] });
  };

  const handleSignOut = async () => {
    await logout();
    toast.success("Signed out cleanly");
    router.push("/login");
  };

  const displayEmail = session?.user?.email || "alice@paynest.demo";
  const displayRole = session?.mode === "mock" ? demoRole : (session?.user?.roles[0] ?? "user");

  return (
    <header className="sticky top-0 z-30 flex h-16 w-full min-w-0 items-center justify-between gap-2 overflow-hidden border-b border-slate-400/[0.12] bg-[#070B18]/85 px-3 backdrop-blur-xl sm:gap-3 sm:px-6">
      <div className="flex min-w-0 flex-1 items-center gap-2 sm:gap-3">
        <Button
          type="button"
          variant="ghost"
          size="icon"
          className="shrink-0 lg:hidden"
          onClick={() => setMobileOpen(true)}
          aria-label="Open sidebar navigation"
        >
          <Menu className="h-5 w-5" />
        </Button>

        <button
          type="button"
          onClick={() => setCommandOpen(true)}
          className="flex h-9 w-full max-w-[140px] min-w-0 items-center justify-between rounded-xl border border-slate-400/20 bg-[#0C1224] px-2.5 text-xs text-[#9AA8C4] transition-colors hover:border-[#4F8CFF]/45 sm:max-w-[260px] sm:px-3 lg:max-w-xs cursor-pointer"
        >
          <span className="inline-flex min-w-0 items-center gap-1.5 truncate sm:gap-2">
            <Search className="h-3.5 w-3.5 shrink-0 text-[#6F7F9E]" />
            <span className="truncate">Search…</span>
          </span>
          <kbd className="hidden shrink-0 rounded border border-slate-400/20 px-1.5 py-0.5 font-mono text-[10px] text-[#6F7F9E] sm:inline">
            Ctrl K
          </kbd>
        </button>
      </div>

      <div className="flex shrink-0 items-center gap-1.5 sm:gap-3">
        <div className="hidden xl:block">
          <DateRangePicker />
        </div>

        <DemoModeBadge />

        {/* Notifications popover */}
        <Popover>
          <PopoverTrigger asChild>
            <Button type="button" variant="ghost" size="icon" aria-label="Open notifications" className="relative">
              <Bell className="h-4 w-4" />
              {unreadCount > 0 && (
                <span className="absolute right-1.5 top-1.5 h-2 w-2 rounded-full bg-[#43D9F5]" />
              )}
            </Button>
          </PopoverTrigger>
          <PopoverContent className="w-80 p-3">
            <div className="mb-2 flex items-center justify-between border-b border-slate-400/15 pb-2">
              <p className="text-xs font-semibold text-[#F5F7FF]">Notifications ({unreadCount} unread)</p>
              <Link href="/notifications" className="text-[11px] text-[#43D9F5] hover:underline">
                View all
              </Link>
            </div>
            <div className="space-y-2 max-h-64 overflow-y-auto">
              {notifications.slice(0, 4).map((n) => (
                <button
                  key={n.id}
                  type="button"
                  onClick={() => markRead(n.id)}
                  className="w-full rounded-xl border border-slate-400/10 bg-[#111A30] p-2.5 text-left transition-colors hover:border-[#4F8CFF]/40 cursor-pointer"
                >
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-xs font-medium text-[#F5F7FF]">{n.title}</span>
                    {!n.read && <span className="h-2 w-2 shrink-0 rounded-full bg-[#43D9F5]" />}
                  </div>
                  <p className="mt-0.5 text-[11px] text-[#9AA8C4] line-clamp-2">{n.body}</p>
                </button>
              ))}
            </div>
          </PopoverContent>
        </Popover>

        {/* User menu */}
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <Button type="button" variant="secondary" size="sm" className="gap-2">
              <span className="flex h-6 w-6 items-center justify-center rounded-full bg-gradient-to-br from-[#4F8CFF] to-[#815BFF] text-[11px] font-semibold text-white">
                {displayEmail.slice(0, 1).toUpperCase()}
              </span>
              <span className="hidden max-w-[120px] truncate text-xs sm:inline">{displayEmail}</span>
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent className="w-56">
            <div className="px-2.5 py-2">
              <p className="truncate text-xs font-semibold text-[#F5F7FF]">{displayEmail}</p>
              <p className="font-mono text-[10px] uppercase text-[#43D9F5]">Role: {displayRole}</p>
            </div>
            <DropdownMenuSeparator />
            <DropdownMenuItem asChild>
              <Link href="/settings">
                <Settings className="h-3.5 w-3.5" /> Settings &amp; Profile
              </Link>
            </DropdownMenuItem>
            <DropdownMenuItem asChild>
              <Link href="/admin">
                <ShieldCheck className="h-3.5 w-3.5" /> Admin Governance
              </Link>
            </DropdownMenuItem>
            <DropdownMenuItem asChild>
              <Link href="/onboarding">
                <User className="h-3.5 w-3.5" /> Onboarding Wizard
              </Link>
            </DropdownMenuItem>
            <DropdownMenuSeparator />
            <DropdownMenuItem onClick={handleSignOut} className="text-[#F698A7] focus:text-[#F698A7]">
              <LogOut className="h-3.5 w-3.5" /> Sign Out
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      </div>
    </header>
  );
}
