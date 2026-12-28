import Link from "next/link";
import { PaynestLogo } from "@/components/PaynestLogo";

const FOOTER_GROUPS = [
  {
    title: "Product",
    links: [
      { label: "Platform Overview", href: "/product" },
      { label: "Wallets & Ledger", href: "/features#wallet" },
      { label: "Saga Transfers", href: "/features#transfers" },
      { label: "Multi-Currency FX", href: "/features#fx" },
      { label: "Payment Links", href: "/dashboard/payment-links" },
    ],
  },
  {
    title: "Operations",
    links: [
      { label: "Command Center", href: "/dashboard" },
      { label: "Transactions", href: "/dashboard/transactions" },
      { label: "Risk Monitoring", href: "/dashboard/risk" },
      { label: "Reconciliation", href: "/dashboard/reconciliation" },
      { label: "Disputes & Evidence", href: "/dashboard/disputes" },
    ],
  },
  {
    title: "Developers",
    links: [
      { label: "Developer Platform", href: "/developers" },
      { label: "API Documentation", href: "/docs" },
      { label: "Webhook Relays", href: "/dashboard/developers/webhooks" },
      { label: "Gateway Events", href: "/dashboard/developers/events" },
      { label: "GitHub Repository", href: "https://github.com/Architag1503/Payments" },
    ],
  },
  {
    title: "Company",
    links: [
      { label: "About Paynest", href: "/about" },
      { label: "Security Architecture", href: "/security" },
      { label: "Pricing & Models", href: "/pricing" },
      { label: "Contact", href: "/contact" },
    ],
  },
  {
    title: "Legal & Access",
    links: [
      { label: "Terms of Service", href: "/terms" },
      { label: "Privacy Policy", href: "/privacy" },
      { label: "Sign in", href: "/login" },
      { label: "Create Account", href: "/register" },
    ],
  },
];

export function MarketingFooter() {
  return (
    <footer className="border-t border-[var(--pn-border)] bg-[var(--pn-bg)] pt-16 pb-12">
      <div className="mx-auto max-w-7xl px-4 sm:px-6 lg:px-8">
        <div className="grid grid-cols-1 gap-10 lg:grid-cols-12">
          <div className="space-y-4 lg:col-span-4">
            <PaynestLogo />
            <p className="max-w-sm text-xs leading-relaxed text-[var(--pn-text-secondary)] sm:text-sm">
              Paynest brings payments, transaction visibility, and double-entry financial workflows
              together in one disciplined platform.
            </p>
            <p className="font-mono text-[11px] text-[var(--pn-text-muted)]">
              Go Microservices • Ed25519 JWT • mTLS • Postgres • S3
            </p>
          </div>

          <div className="grid grid-cols-2 gap-8 sm:grid-cols-3 lg:col-span-8 lg:grid-cols-5">
            {FOOTER_GROUPS.map((group) => (
              <div key={group.title}>
                <h3 className="text-[11px] font-semibold uppercase tracking-[0.08em] text-[var(--pn-text)]">
                  {group.title}
                </h3>
                <ul className="mt-3.5 space-y-2.5">
                  {group.links.map((item) => {
                    const external = item.href.startsWith("http");
                    return (
                      <li key={item.label}>
                        {external ? (
                          <a
                            href={item.href}
                            target="_blank"
                            rel="noreferrer"
                            className="text-xs text-[var(--pn-text-secondary)] transition-colors hover:text-[var(--pn-text)]"
                          >
                            {item.label}
                          </a>
                        ) : (
                          <Link
                            href={item.href}
                            className="text-xs text-[var(--pn-text-secondary)] transition-colors hover:text-[var(--pn-text)]"
                          >
                            {item.label}
                          </Link>
                        )}
                      </li>
                    );
                  })}
                </ul>
              </div>
            ))}
          </div>
        </div>

        <div className="mt-12 flex flex-col items-start justify-between gap-4 border-t border-[var(--pn-border-subtle)] pt-7 text-xs text-[var(--pn-text-muted)] sm:flex-row sm:items-center">
          <p>© {new Date().getFullYear()} Paynest Financial Infrastructure. Built cleanly on open microservices architecture.</p>
          <p className="font-mono text-[11px]">Precision ledger • Verified API contracts</p>
        </div>
      </div>
    </footer>
  );
}
