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
  Layers,
  Menu,
  ShieldCheck,
  Sparkles,
  Wallet,
} from "lucide-react";

const PRODUCT_LINKS = [
  { href: "/product", label: "Product Overview", icon: Layers, desc: "Unified platform architecture & live flows" },
  { href: "/features#wallet", label: "Wallets & Double-Entry Ledger", icon: Wallet, desc: "Exact integer balances & CSV statements" },
  { href: "/features#transfers", label: "Saga-Orchestrated Transfers", icon: ArrowRight, desc: "Holds, risk screening & compensation" },
  { href: "/features#fx", label: "Multi-Currency FX Engine", icon: Globe, desc: "Expiring fixed-point conversion quotes" },
  { href: "/features#links", label: "Payment Links & Checkout", icon: CreditCard, desc: "Hosted checkout demos & link workflows" },
];

const SOLUTION_LINKS = [
  { href: "/dashboard", label: "Financial Command Center", icon: Sparkles, desc: "Treasury balances, analytics & operations" },
  { href: "/security", label: "Security & Architecture", icon: ShieldCheck, desc: "Ed25519 JWT, Argon2id & mTLS isolation" },
  { href: "/developers", label: "Developer Platform", icon: Code2, desc: "Gateway REST contracts & signed webhooks" },
];

export function MarketingNavbar() {
  const [scrolled, setScrolled] = useState(false);
  const [mobileOpen, setMobileOpen] = useState(false);
  const pathname = usePathname();

  useEffect(() => {
    const onScroll = () => setScrolled(window.scrollY > 16);
    onScroll();
    window.addEventListener("scroll", onScroll, { passive: true });
    return () => window.removeEventListener("scroll", onScroll);
  }, []);

  return (
    <header
      className={cn(
        "sticky top-0 z-40 w-full transition-all duration-200",
        scrolled
          ? "border-b border-[var(--pn-border)] bg-[var(--pn-bg)]/85 backdrop-blur-xl shadow-[0_10px_32px_-20px_rgba(0,0,0,0.9)]"
          : "border-b border-transparent bg-[var(--pn-bg)]/55 backdrop-blur-md",
      )}
    >
      <div className="mx-auto flex h-16 max-w-7xl items-center justify-between px-4 sm:px-6 lg:px-8">
        <Link href="/" aria-label="Paynest Home" className="focus-visible:outline-none">
          <PaynestLogo />
        </Link>

        {/* Desktop Navigation */}
        <nav className="hidden items-center gap-1 lg:flex" aria-label="Main Navigation">
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <button
                type="button"
                className="inline-flex items-center gap-1 rounded-lg px-3 py-2 text-sm text-[var(--pn-text-secondary)] transition-colors hover:bg-white/[0.05] hover:text-[var(--pn-text)] cursor-pointer"
              >
                Product <ChevronDown className="h-3.5 w-3.5" />
              </button>
            </DropdownMenuTrigger>
            <DropdownMenuContent className="w-80 p-2">
              {PRODUCT_LINKS.map((item) => (
                <DropdownMenuItem key={item.href} asChild>
                  <Link href={item.href} className="flex items-start gap-2.5 p-2">
                    <item.icon className="mt-0.5 h-4 w-4 text-[var(--pn-cyan)]" />
                    <div>
                      <p className="text-xs font-semibold text-[var(--pn-text)]">{item.label}</p>
                      <p className="text-[11px] text-[var(--pn-text-secondary)]">{item.desc}</p>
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
                className="inline-flex items-center gap-1 rounded-lg px-3 py-2 text-sm text-[var(--pn-text-secondary)] transition-colors hover:bg-white/[0.05] hover:text-[var(--pn-text)] cursor-pointer"
              >
                Solutions <ChevronDown className="h-3.5 w-3.5" />
              </button>
            </DropdownMenuTrigger>
            <DropdownMenuContent className="w-76 p-2">
              {SOLUTION_LINKS.map((item) => (
                <DropdownMenuItem key={item.href} asChild>
                  <Link href={item.href} className="flex items-start gap-2.5 p-2">
                    <item.icon className="mt-0.5 h-4 w-4 text-[var(--pn-primary)]" />
                    <div>
                      <p className="text-xs font-semibold text-[var(--pn-text)]">{item.label}</p>
                      <p className="text-[11px] text-[var(--pn-text-secondary)]">{item.desc}</p>
                    </div>
                  </Link>
                </DropdownMenuItem>
              ))}
            </DropdownMenuContent>
          </DropdownMenu>

          {[
            { href: "/developers", label: "Developers" },
            { href: "/docs", label: "Docs" },
            { href: "/pricing", label: "Pricing" },
          ].map((link) => (
            <Link
              key={link.href}
              href={link.href}
              className={cn(
                "rounded-lg px-3 py-2 text-sm transition-colors hover:bg-white/[0.05] hover:text-[var(--pn-text)]",
                pathname === link.href ? "font-medium text-[var(--pn-text)]" : "text-[var(--pn-text-secondary)]",
              )}
            >
              {link.label}
            </Link>
          ))}
        </nav>

        <div className="hidden items-center gap-2.5 lg:flex">
          <Button asChild variant="ghost" size="sm">
            <Link href="/login">Sign in</Link>
          </Button>
          <Button asChild variant="white" size="sm" className="rounded-full px-4">
            <Link href="/register">
              Get started <ArrowRight className="h-3.5 w-3.5" />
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
              <nav className="mt-2 flex flex-col gap-1" aria-label="Mobile Navigation">
                {[
                  { href: "/", label: "Overview" },
                  { href: "/product", label: "Product" },
                  { href: "/features", label: "Features" },
                  { href: "/developers", label: "Developers" },
                  { href: "/docs", label: "Documentation" },
                  { href: "/pricing", label: "Pricing" },
                  { href: "/security", label: "Security" },
                  { href: "/about", label: "About Paynest" },
                  { href: "/contact", label: "Contact" },
                  { href: "/dashboard", label: "Open Command Center" },
                ].map((item) => (
                  <Link
                    key={item.href}
                    href={item.href}
                    onClick={() => setMobileOpen(false)}
                    className={cn(
                      "rounded-lg px-3 py-2 text-sm font-medium transition-colors hover:bg-white/[0.06]",
                      pathname === item.href
                        ? "bg-[var(--pn-surface-elevated)] text-[var(--pn-text)]"
                        : "text-[var(--pn-text-secondary)]",
                    )}
                  >
                    {item.label}
                  </Link>
                ))}
              </nav>
              <div className="mt-auto flex flex-col gap-2.5 border-t border-[var(--pn-border)] pt-5">
                <Button asChild variant="secondary">
                  <Link href="/login" onClick={() => setMobileOpen(false)}>
                    Sign in
                  </Link>
                </Button>
                <Button asChild variant="white">
                  <Link href="/register" onClick={() => setMobileOpen(false)}>
                    Get started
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
