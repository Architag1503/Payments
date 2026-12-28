"use client";

import { create } from "zustand";
import type { UserRole } from "@/types/paynest";

export type DateRangePreset = "24h" | "7d" | "30d" | "90d" | "custom";

interface UIStore {
  sidebarCollapsed: boolean;
  mobileNavOpen: boolean;
  commandOpen: boolean;
  dateRange: DateRangePreset;
  demoRole: UserRole;
  toggleSidebar: () => void;
  setMobileNavOpen: (open: boolean) => void;
  setCommandOpen: (open: boolean) => void;
  setDateRange: (range: DateRangePreset) => void;
  setDemoRole: (role: UserRole) => void;
}

export const useUIStore = create<UIStore>((set) => ({
  sidebarCollapsed: false,
  mobileNavOpen: false,
  commandOpen: false,
  dateRange: "7d",
  demoRole: "admin",
  toggleSidebar: () => set((s) => ({ sidebarCollapsed: !s.sidebarCollapsed })),
  setMobileNavOpen: (mobileNavOpen) => set({ mobileNavOpen }),
  setCommandOpen: (commandOpen) => set({ commandOpen }),
  setDateRange: (dateRange) => set({ dateRange }),
  setDemoRole: (demoRole) => set({ demoRole }),
}));
