"use client";

import Link from "next/link";
import { useEffect, useState } from "react";
import { usePathname } from "next/navigation";
import { PaynestLogo } from "@/components/PaynestLogo";
import { Button } from "@/components/ui/button";
import { Sheet, SheetContent, SheetHeader, SheetTitle, SheetTrigger } from "@/components/ui/sheet";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/overlays";
import { cn } from "@/lib/utils";
import {
  ArrowRight,
  ChevronDown,
  Code2,
  CreditCard,
  Globe,
  Menu,
  ShieldCheck,
  Sparkles,
  Wallet,
} from "lucide-react";

const PRODUCT_LINKS = [
  { href: "/features#wallet", label: "Smart Wallet & Ledger", icon: Wallet, desc: "Double-entry integer accounting" },
  { href: "/features#transfers", label: "Saga Transfers", icon: ArrowRight, desc: "Holds, risk screening & compensation" },
  { href: "/features#fx", label: "Multi-Currency FX", icon: Globe, desc: "Expiring quotes across 5+ currencies" },
  { href: "/features#links", label: "Payment Links (Preview)", icon: CreditCard, desc: "Hosted checkout demos & links" },
];

const SOLUTION_LINKS = [
  { href: "/dashboard", label: "Financial Command Center", icon: Sparkles, desc: "Real-time treasury analytics" },
  { href: "/security", label: "Zero-Trust Security", icon: ShieldCheck, desc: "EdDSA, Argon2id & mTLS isolation" },
  { href: "/developers", label: "API & Webhook Platform", icon: Code2, desc: "Idempotent REST & HMAC events" },
];

export function MarketingNavbar() {
  const [scrolled, setScrolled] = useState(false);
  const [mobileOpen, setMobileOpen] = useState(false);
  const pathname = usePathname();

  useEffect(() => {
    const onScroll = () => setScrolled(window.scrollY > 18);
    onScroll();
    window.addEventListener("scroll", onScroll, { passive: true });
    return () => window.removeEventListener("scroll", onScroll);
  }, []);

  return (
    <header
      className={cn(
        "sticky top-0 z-40 w-full transition-all duration-300",
        scrolled
          ? "border-b border-slate-400/[0.14] bg-[#070B18]/85 backdrop-blur-xl shadow-[0_12px_40px_-20px_rgba(3,7,18,0.9)]"
          : "border-b border-transparent bg-[#070B18]/40 backdrop-blur-md",
      )}
    >
      <div className="mx-auto flex h-16 max-w-7xl items-center justify-between px-4 sm:px-6 lg:px-8">
        <Link href="/" aria-label="Paynest Home" className="focus:outline-none">
          <PaynestLogo />
        </Link>

        {/* Desktop navigation */}
        <nav className="hidden items-center gap-1 lg:flex" aria-label="Main Navigation">
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <button
                type="button"
                className="inline-flex items-center gap-1 rounded-lg px-3 py-2 text-sm text-[#9AA8C4] transition-colors hover:bg-white/[0.05] hover:text-[#F5F7FF] cursor-pointer"
              >
                Product <ChevronDown className="h-3.5 w-3.5" />
              </button>
            </DropdownMenuTrigger>
            <DropdownMenuContent className="w-72 p-2">
              {PRODUCT_LINKS.map((item) => (
                <DropdownMenuItem key={item.href} asChild>
                  <Link href={item.href} className="flex items-start gap-2.5 p-2">
                    <item.icon className="mt-0.5 h-4 w-4 text-[#4F8CFF]" />
                    <div>
                      <p className="text-xs font-semibold text-[#F5F7FF]">{item.label}</p>
                      <p className="text-[11px] text-[#9AA8C4]">{item.desc}</p>
                    </div>
                  </Link>
                </DropdownMenuItem>
              ))}
            </DropdownMenuContent>
          </DropdownMenu>

          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <button
                type="button"
                className="inline-flex items-center gap-1 rounded-lg px-3 py-2 text-sm text-[#9AA8C4] transition-colors hover:bg-white/[0.05] hover:text-[#F5F7FF] cursor-pointer"
              >
                Solutions <ChevronDown className="h-3.5 w-3.5" />
              </button>
            </DropdownMenuTrigger>
            <DropdownMenuContent className="w-72 p-2">
              {SOLUTION_LINKS.map((item) => (
                <DropdownMenuItem key={item.href} asChild>
                  <Link href={item.href} className="flex items-start gap-2.5 p-2">
                    <item.icon className="mt-0.5 h-4 w-4 text-[#43D9F5]" />
                    <div>
                      <p className="text-xs font-semibold text-[#F5F7FF]">{item.label}</p>
                      <p className="text-[11px] text-[#9AA8C4]">{item.desc}</p>
                    </div>
                  </Link>
                </DropdownMenuItem>
              ))}
            </DropdownMenuContent>
          </DropdownMenu>

          {[
            { href: "/docs", label: "Developers" },
            { href: "/security", label: "Resources" },
            { href: "/pricing", label: "Pricing" },
          ].map((link) => (
            <Link
              key={link.href}
              href={link.href}
              className={cn(
                "rounded-lg px-3 py-2 text-sm transition-colors hover:bg-white/[0.05] hover:text-[#F5F7FF]",
                pathname === link.href ? "text-[#F5F7FF] font-medium" : "text-[#9AA8C4]",
              )}
            >
              {link.label}
            </Link>
          ))}
        </nav>

        <div className="hidden items-center gap-3 lg:flex">
          <Button asChild variant="ghost" size="sm">
            <Link href="/login">Login</Link>
          </Button>
          <Button asChild size="sm">
            <Link href="/signup">
              Get Started <ArrowRight className="h-3.5 w-3.5" />
            </Link>
          </Button>
        </div>

        {/* Mobile menu trigger */}
        <div className="flex items-center gap-2 lg:hidden">
          <Sheet open={mobileOpen} onOpenChange={setMobileOpen}>
            <SheetTrigger asChild>
              <Button type="button" variant="ghost" size="icon" aria-label="Open mobile navigation">
                <Menu className="h-5 w-5" />
              </Button>
            </SheetTrigger>
            <SheetContent side="right">
              <SheetHeader>
                <SheetTitle>
                  <PaynestLogo size="sm" />
                </SheetTitle>
              </SheetHeader>
              <nav className="mt-4 flex flex-col gap-1.5" aria-label="Mobile Navigation">
                {[
                  { href: "/", label: "Home" },
                  { href: "/features", label: "Product & Capabilities" },
                  { href: "/pricing", label: "Pricing" },
                  { href: "/security", label: "Security & Architecture" },
                  { href: "/docs", label: "Developer Docs" },
                  { href: "/about", label: "About Paynest" },
                  { href: "/contact", label: "Contact Sales" },
                  { href: "/dashboard", label: "Open Console" },
                ].map((item) => (
                  <Link
                    key={item.href}
                    href={item.href}
                    onClick={() => setMobileOpen(false)}
                    className="rounded-xl px-3 py-2.5 text-sm font-medium text-[#E5ECFA] hover:bg-white/[0.06]"
                  >
                    {item.label}
                  </Link>
                ))}
              </nav>
              <div className="mt-auto flex flex-col gap-2.5 border-t border-slate-400/15 pt-5">
                <Button asChild variant="secondary">
                  <Link href="/login" onClick={() => setMobileOpen(false)}>
                    Login
                  </Link>
                </Button>
                <Button asChild>
                  <Link href="/signup" onClick={() => setMobileOpen(false)}>
                    Get Started
                  </Link>
                </Button>
              </div>
            </SheetContent>
          </Sheet>
        </div>
      </div>
    </header>
  );
}
