import Link from "next/link";
import { PaynestLogo } from "@/components/PaynestLogo";

const FOOTER_GROUPS = [
  {
    title: "Product",
    links: [
      { label: "Smart Wallets & Ledger", href: "/features#wallet" },
      { label: "Saga Transfers", href: "/features#transfers" },
      { label: "Multi-Currency FX", href: "/currencies" },
      { label: "Payment Links", href: "/payment-links" },
      { label: "Escrow & Splits", href: "/escrow" },
    ],
  },
  {
    title: "Solutions",
    links: [
      { label: "Dashboard Command", href: "/dashboard" },
      { label: "Risk & Velocity", href: "/risk" },
      { label: "Reconciliation", href: "/reconciliation" },
      { label: "Financial Reports", href: "/reports" },
      { label: "Smart Routing", href: "/routing" },
    ],
  },
  {
    title: "Developers",
    links: [
      { label: "Documentation", href: "/docs" },
      { label: "Developer Portal", href: "/developers" },
      { label: "Signed Webhooks", href: "/webhooks" },
      { label: "API Authentication", href: "/docs#authentication" },
      { label: "Repository (GitHub)", href: "https://github.com/Architag1503/Payments" },
    ],
  },
  {
    title: "Resources",
    links: [
      { label: "Pricing & Plans", href: "/pricing" },
      { label: "Security Architecture", href: "/security" },
      { label: "Onboarding Flow", href: "/onboarding" },
      { label: "Notification Center", href: "/notifications" },
    ],
  },
  {
    title: "Company",
    links: [
      { label: "About Paynest", href: "/about" },
      { label: "Contact Us", href: "/contact" },
      { label: "Merchant Operations", href: "/merchants" },
      { label: "Admin Governance", href: "/admin" },
    ],
  },
  {
    title: "Legal & Social",
    links: [
      { label: "Terms of Service", href: "/terms" },
      { label: "Privacy Policy", href: "/privacy" },
      { label: "GitHub Repository", href: "https://github.com/Architag1503/Payments" },
      { label: "Contact Security", href: "/contact" },
    ],
  },
];

export function MarketingFooter() {
  return (
    <footer className="border-t border-slate-400/[0.13] bg-[#060914] pt-16 pb-12">
      <div className="mx-auto max-w-7xl px-4 sm:px-6 lg:px-8">
        <div className="grid grid-cols-1 gap-10 lg:grid-cols-12">
          <div className="lg:col-span-4 space-y-4">
            <PaynestLogo />
            <p className="max-w-sm text-sm leading-relaxed text-[#9AA8C4]">
              Modern payment infrastructure built around double-entry ledger correctness,
              idempotent money movement, saga compensation, and real-time operational visibility.
            </p>
            <p className="font-mono text-xs text-[#6F7F9E]">
              Gateway Edge • Ed25519 JWT • mTLS • Postgres 18 • S3 Assets
            </p>
          </div>

          <div className="grid grid-cols-2 gap-8 sm:grid-cols-3 lg:col-span-8">
            {FOOTER_GROUPS.map((group) => (
              <div key={group.title}>
                <h3 className="text-xs font-semibold uppercase tracking-wider text-[#F5F7FF]">
                  {group.title}
                </h3>
                <ul className="mt-3 space-y-2.5">
                  {group.links.map((item) => {
                    const external = item.href.startsWith("http");
                    return (
                      <li key={item.label}>
                        {external ? (
                          <a
                            href={item.href}
                            target="_blank"
                            rel="noreferrer"
                            className="text-xs text-[#9AA8C4] transition-colors hover:text-[#43D9F5]"
                          >
                            {item.label}
                          </a>
                        ) : (
                          <Link
                            href={item.href}
                            className="text-xs text-[#9AA8C4] transition-colors hover:text-[#43D9F5]"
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

        <div className="mt-12 flex flex-col items-start justify-between gap-4 border-t border-slate-400/[0.1] pt-6 text-xs text-[#6F7F9E] sm:flex-row sm:items-center">
          <p>© {new Date().getFullYear()} Paynest Payment Infrastructure. Built on the Payments Go Microservices Platform.</p>
          <p className="font-mono">Deterministic Demo &amp; Live Gateway Modes</p>
        </div>
      </div>
    </footer>
  );
}
