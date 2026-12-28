import Link from "next/link";
import type { ReactNode } from "react";
import { ChevronRight } from "lucide-react";
import { DemoModeBadge } from "@/components/dashboard/DemoModeBadge";

export interface Crumb {
  label: string;
  href?: string;
}

export function Breadcrumbs({ items }: { items: Crumb[] }) {
  return (
    <nav aria-label="Breadcrumb" className="flex items-center gap-1.5 text-xs text-[var(--pn-text-muted)]">
      {items.map((item, idx) => (
        <span key={`${item.label}-${idx}`} className="inline-flex items-center gap-1.5">
          {idx > 0 && <ChevronRight className="h-3 w-3 text-[var(--pn-text-muted)]" aria-hidden="true" />}
          {item.href ? (
            <Link href={item.href} className="transition-colors hover:text-[var(--pn-text)]">
              {item.label}
            </Link>
          ) : (
            <span className="text-[var(--pn-text-secondary)]">{item.label}</span>
          )}
        </span>
      ))}
    </nav>
  );
}

export function PageHeader({
  title,
  description,
  breadcrumbs,
  badgeLabel,
  forceDemo,
  actions,
}: {
  title: string;
  description: string;
  breadcrumbs?: Crumb[];
  badgeLabel?: string;
  forceDemo?: boolean;
  actions?: ReactNode;
}) {
  return (
    <div className="mb-6 flex flex-col gap-4 border-b border-[var(--pn-border)] pb-5 md:flex-row md:items-end md:justify-between">
      <div className="space-y-1.5">
        {breadcrumbs && breadcrumbs.length > 0 && <Breadcrumbs items={breadcrumbs} />}
        <div className="flex flex-wrap items-center gap-2.5">
          <h1 className="text-2xl font-semibold tracking-[-0.02em] text-[var(--pn-text)] sm:text-[1.75rem]">
            {title}
          </h1>
          <DemoModeBadge label={badgeLabel} forceDemo={forceDemo} />
        </div>
        <p className="max-w-2xl text-xs leading-relaxed text-[var(--pn-text-secondary)] sm:text-sm">
          {description}
        </p>
      </div>
      {actions ? <div className="flex flex-wrap items-center gap-2.5">{actions}</div> : null}
    </div>
  );
}
