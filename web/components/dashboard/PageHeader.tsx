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
    <nav aria-label="Breadcrumb" className="flex items-center gap-1.5 text-xs text-[#6F7F9E]">
      {items.map((item, idx) => (
        <span key={`${item.label}-${idx}`} className="inline-flex items-center gap-1.5">
          {idx > 0 && <ChevronRight className="h-3.5 w-3.5 text-[#6F7F9E]" aria-hidden="true" />}
          {item.href ? (
            <Link href={item.href} className="hover:text-[#F5F7FF] transition-colors">
              {item.label}
            </Link>
          ) : (
            <span className="text-[#9AA8C4]">{item.label}</span>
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
    <div className="mb-6 flex flex-col gap-4 border-b border-slate-400/[0.12] pb-5 md:flex-row md:items-end md:justify-between">
      <div className="space-y-1.5">
        {breadcrumbs && breadcrumbs.length > 0 && <Breadcrumbs items={breadcrumbs} />}
        <div className="flex flex-wrap items-center gap-2.5">
          <h1 className="text-2xl font-semibold tracking-tight text-[#F5F7FF] sm:text-3xl">
            {title}
          </h1>
          <DemoModeBadge label={badgeLabel} forceDemo={forceDemo} />
        </div>
        <p className="max-w-2xl text-sm text-[#9AA8C4]">{description}</p>
      </div>
      {actions ? <div className="flex flex-wrap items-center gap-2.5">{actions}</div> : null}
    </div>
  );
}
