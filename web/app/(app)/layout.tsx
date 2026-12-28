import type { ReactNode } from "react";
import { AppSidebar } from "@/components/dashboard/AppSidebar";
import { AppHeader, CommandPalette } from "@/components/dashboard/AppHeader";

export default function AppShellLayout({ children }: { children: ReactNode }) {
  return (
    <div className="flex min-h-screen bg-[#070B18]">
      <AppSidebar />
      <div className="flex min-w-0 flex-1 flex-col">
        <AppHeader />
        <CommandPalette />
        <main className="flex-1 px-4 py-6 sm:px-6 lg:px-8">{children}</main>
      </div>
    </div>
  );
}
