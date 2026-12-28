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
    <div className="grid min-h-screen bg-[var(--pn-bg)] lg:grid-cols-12">
      {/* Left obsidian visual panel */}
      <div className="relative hidden flex-col justify-between overflow-hidden border-r border-[var(--pn-border)] bg-[var(--pn-bg-secondary)] paynest-arch-grid p-10 lg:col-span-5 lg:flex">
        <div className="relative flex items-center justify-between">
          <Link href="/">
            <PaynestLogo />
          </Link>
          <DemoModeBadge />
        </div>

        <div className="relative my-auto space-y-6 py-8">
          <div className="paynest-glass rounded-2xl p-6">
            <svg viewBox="0 0 320 110" className="mb-4 h-24 w-full" aria-hidden="true">
              <path
                d="M12 82 C 74 26, 134 92, 192 46 C 238 14, 276 54, 308 24"
                fill="none"
                stroke="#27C5FF"
                strokeWidth="2.2"
              />
              <path
                d="M12 82 L 308 82"
                stroke="rgba(255,255,255,0.08)"
                strokeWidth="1"
              />
              <circle cx="192" cy="46" r="4.5" fill="#635BFF" />
              <circle cx="308" cy="24" r="4.5" fill="#22C58B" />
            </svg>
            <p className="text-sm font-semibold text-[var(--pn-text)]">Zero-Trust BFF Session Pipeline</p>
            <p className="mt-1 text-xs leading-relaxed text-[var(--pn-text-secondary)]">
              Backed by Go Auth (`Ed25519` JWTs, Argon2id hashing, and server-managed HttpOnly refresh cookies).
            </p>
          </div>

          <div className="space-y-3 text-xs text-[var(--pn-text-secondary)]">
            <p className="flex items-center gap-2.5">
              <Lock className="h-4 w-4 shrink-0 text-[var(--pn-cyan)]" /> Refresh tokens never exposed to browser localStorage
            </p>
            <p className="flex items-center gap-2.5">
              <ShieldCheck className="h-4 w-4 shrink-0 text-[var(--pn-success)]" /> Family revocation triggered automatically on token reuse
            </p>
            <p className="flex items-center gap-2.5">
              <Zap className="h-4 w-4 shrink-0 text-[var(--pn-primary)]" /> Instant switching between Demo &amp; Live Gateway modes
            </p>
          </div>
        </div>

        <p className="relative font-mono text-[11px] text-[var(--pn-text-muted)]">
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
            <h1 className="text-2xl font-semibold tracking-[-0.02em] text-[var(--pn-text)] sm:text-3xl">
              {title}
            </h1>
            <p className="text-sm leading-relaxed text-[var(--pn-text-secondary)]">{subtitle}</p>
          </div>

          <div className="rounded-xl border border-[var(--pn-border)] bg-[var(--pn-surface)] p-6 shadow-[var(--pn-shadow-surface)] sm:p-7">
            {children}
          </div>
        </div>
      </div>
    </div>
  );
}
