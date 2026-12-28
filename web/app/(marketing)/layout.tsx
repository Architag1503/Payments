import type { ReactNode } from "react";
import { LenisProvider } from "@/components/motion/LenisProvider";
import { MarketingNavbar } from "@/components/marketing/MarketingNavbar";
import { MarketingFooter } from "@/components/marketing/MarketingFooter";

export default function MarketingLayout({ children }: { children: ReactNode }) {
  return (
    <LenisProvider>
      <div className="flex min-h-screen flex-col bg-[#070B18]">
        <MarketingNavbar />
        <main className="flex-1">{children}</main>
        <MarketingFooter />
      </div>
    </LenisProvider>
  );
}
