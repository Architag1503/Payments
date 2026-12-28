import Link from "next/link";
import type { ReactNode } from "react";
import { PaynestLogo } from "@/components/PaynestLogo";
import { DemoModeBadge } from "@/components/dashboard/DemoModeBadge";
import { Lock, ShieldCheck, Zap } from "lucide-react";

export function AuthSplitFrame({
  title,
  subtitle,
  children,
}: {
  title: string;
  subtitle: string;
  children: ReactNode;
}) {
  return (
    <div className="grid min-h-screen bg-[#070B18] lg:grid-cols-12">
      {/* Left geometric ambient brand surface */}
      <div className="relative hidden flex-col justify-between overflow-hidden border-r border-slate-400/[0.13] bg-gradient-to-br from-[#0C1530] via-[#091024] to-[#070B18] p-10 lg:col-span-5 lg:flex">
        <div className="pointer-events-none absolute -left-24 top-16 h-72 w-72 rounded-full bg-[#4F8CFF]/20 blur-3xl" />
        <div className="pointer-events-none absolute -bottom-16 right-8 h-64 w-64 rounded-full bg-[#815BFF]/20 blur-3xl" />

        <div className="relative flex items-center justify-between">
          <Link href="/">
            <PaynestLogo />
          </Link>
          <DemoModeBadge />
        </div>

        <div className="relative my-auto space-y-6 py-8">
          <div className="rounded-3xl border border-slate-400/15 bg-[#111A30]/80 p-6 shadow-2xl backdrop-blur-md">
            <svg viewBox="0 0 320 120" className="mb-4 h-24 w-full" aria-hidden="true">
              <defs>
                <linearGradient id="auth-wave" x1="0" y1="0" x2="1" y2="0">
                  <stop offset="0%" stopColor="#43D9F5" />
                  <stop offset="50%" stopColor="#4F8CFF" />
                  <stop offset="100%" stopColor="#815BFF" />
                </linearGradient>
              </defs>
              <path
                d="M10 85 C 70 25, 130 95, 190 45 C 235 10, 275 55, 310 25"
                fill="none"
                stroke="url(#auth-wave)"
                strokeWidth="2.5"
              />
              <circle cx="190" cy="45" r="5" fill="#43D9F5" />
              <circle cx="310" cy="25" r="5" fill="#35D6A0" />
            </svg>
            <p className="text-sm font-semibold text-[#F5F7FF]">Zero-Trust Session Pipeline</p>
            <p className="mt-1 text-xs leading-relaxed text-[#9AA8C4]">
              Backed by Go Auth (`Ed25519` JWTs, Argon2id credentials, and HttpOnly BFF refresh cookies).
            </p>
          </div>

          <div className="space-y-3 text-xs text-[#C2CCE0]">
            <p className="flex items-center gap-2.5">
              <Lock className="h-4 w-4 text-[#43D9F5]" /> Refresh tokens never stored in browser localStorage
            </p>
            <p className="flex items-center gap-2.5">
              <ShieldCheck className="h-4 w-4 text-[#35D6A0]" /> Token reuse detection revokes compromised families
            </p>
            <p className="flex items-center gap-2.5">
              <Zap className="h-4 w-4 text-[#815BFF]" /> Toggle mock demo or live Go Gateway cleanly
            </p>
          </div>
        </div>

        <p className="relative font-mono text-[11px] text-[#6F7F9E]">
          Paynest Financial Infrastructure • Gateway :8080
        </p>
      </div>

      {/* Right form container */}
      <div className="flex flex-col justify-center px-4 py-10 sm:px-8 lg:col-span-7">
        <div className="mx-auto w-full max-w-md space-y-6">
          <div className="flex items-center justify-between lg:hidden">
            <Link href="/">
              <PaynestLogo size="sm" />
            </Link>
            <DemoModeBadge />
          </div>

          <div className="space-y-1.5">
            <h1 className="text-2xl font-semibold tracking-tight text-[#F5F7FF] sm:text-3xl">
              {title}
            </h1>
            <p className="text-sm text-[#9AA8C4]">{subtitle}</p>
          </div>

          <div className="rounded-2xl border border-slate-400/[0.15] bg-[#111A30]/90 p-6 shadow-2xl sm:p-7">
            {children}
          </div>
        </div>
      </div>
    </div>
  );
}
