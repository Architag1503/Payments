"use client";

import { useMemo, useState } from "react";
import { SEED_CUSTOMERS, SEED_TRANSACTIONS, type SeedCustomer } from "@/mocks";
import { PageHeader } from "@/components/dashboard/PageHeader";
import { CurrencyAmount } from "@/components/dashboard/CurrencyAmount";
import { StatusBadge } from "@/components/dashboard/StatusBadge";
import { FeatureComingSoon } from "@/components/dashboard/StateCards";
import { FilterBar, SearchInput } from "@/components/forms/FinancialInputs";
import { DataTable } from "@/components/tables/DataTable";
import { PageFade } from "@/components/motion/MotionPrimitives";
import { Badge } from "@/components/ui/badge";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { formatDateUTC } from "@/lib/utils";
import type { ColumnDef } from "@tanstack/react-table";

export function CustomersView() {
  const [search, setSearch] = useState("");
  const [selected, setSelected] = useState<SeedCustomer | null>(null);

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    if (!q) return SEED_CUSTOMERS;
    return SEED_CUSTOMERS.filter(
      (c) =>
        c.name.toLowerCase().includes(q) ||
        c.company.toLowerCase().includes(q) ||
        c.email.toLowerCase().includes(q) ||
        c.id.toLowerCase().includes(q),
    );
  }, [search]);

  const relatedTx = useMemo(() => {
    if (!selected) return [];
    return SEED_TRANSACTIONS.filter((t) => t.wallet_id === selected.walletId);
  }, [selected]);

  const columns: ColumnDef<SeedCustomer, unknown>[] = [
    {
      accessorKey: "name",
      header: "Customer",
      cell: ({ row }) => (
        <div>
          <p className="font-medium text-[var(--pn-text)]">{row.original.name}</p>
          <p className="text-xs text-[var(--pn-text-secondary)]">{row.original.company}</p>
        </div>
      ),
    },
    {
      accessorKey: "email",
      header: "Contact",
      cell: ({ row }) => <span className="font-mono text-xs text-[var(--pn-text-secondary)]">{row.original.email}</span>,
    },
    {
      accessorKey: "country",
      header: "Corridor",
      cell: ({ row }) => (
        <Badge variant="outline" className="font-mono">
          {row.original.country} • {row.original.currency}
        </Badge>
      ),
    },
    {
      accessorKey: "lifetimeVolumeMinor",
      header: "Lifetime Volume",
      cell: ({ row }) => (
        <CurrencyAmount
          amountMinor={row.original.lifetimeVolumeMinor}
          currency={row.original.currency}
          includeCode
          className="tabular-money"
        />
      ),
    },
    {
      accessorKey: "status",
      header: "Verification",
      cell: ({ row }) => <StatusBadge status={row.original.status} />,
    },
    {
      accessorKey: "lastPaymentAt",
      header: "Last Activity",
      cell: ({ row }) => (
        <span className="font-mono text-xs text-[var(--pn-text-muted)]">
          {formatDateUTC(row.original.lastPaymentAt)}
        </span>
      ),
    },
  ];

  return (
    <PageFade>
      <PageHeader
        title="Customers & Counterparties"
        description="Search customer organizations, inspect verified payout corridors, and view linked wallet ledger activity."
        breadcrumbs={[
          { label: "Paynest", href: "/dashboard" },
          { label: "Customers" },
        ]}
        badgeLabel="DEMO DIRECTORY MODULE"
        forceDemo
      />

      <FeatureComingSoon
        moduleName="Customer Profiles API"
        backendStatus="Auth + Wallet Owner Demo Directory"
        notes="Paynest Auth stores verified user identities and Wallet associates owner_id UUIDs. This unified customer directory previews CRM rollups in demo mode until dedicated customer endpoints are exposed."
      />

      <FilterBar className="mb-5">
        <SearchInput
          value={search}
          onChange={setSearch}
          placeholder="Search customer name, company, email, or ID…"
          className="min-w-[260px] flex-1"
        />
      </FilterBar>

      <DataTable columns={columns} data={filtered} onRowClick={setSelected} />

      <Sheet open={!!selected} onOpenChange={(o) => !o && setSelected(null)}>
        <SheetContent>
          <SheetHeader>
            <SheetTitle>{selected?.company}</SheetTitle>
            <SheetDescription>Counterparty contact metadata &amp; linked ledger activity</SheetDescription>
          </SheetHeader>
          {selected && (
            <div className="space-y-5 overflow-y-auto pr-1 text-xs">
              <div className="rounded-xl border border-[var(--pn-border)] bg-[var(--pn-surface)] p-4 space-y-2">
                <div className="flex items-center justify-between">
                  <span className="font-mono text-[var(--pn-cyan)]">{selected.id}</span>
                  <StatusBadge status={selected.status} />
                </div>
                <p className="text-base font-semibold text-[var(--pn-text)]">{selected.name}</p>
                <p className="text-[var(--pn-text-secondary)]">{selected.email}</p>
              </div>

              <dl className="space-y-2.5 rounded-xl border border-[var(--pn-border)] bg-[var(--pn-surface)] p-4">
                <div className="flex justify-between">
                  <dt className="text-[var(--pn-text-muted)]">Corridor</dt>
                  <dd className="font-mono text-[var(--pn-text)]">{selected.country} ({selected.currency})</dd>
                </div>
                <div className="flex justify-between">
                  <dt className="text-[var(--pn-text-muted)]">Linked Wallet UUID</dt>
                  <dd className="font-mono text-[var(--pn-cyan)]">{selected.walletId.slice(0, 18)}…</dd>
                </div>
                <div className="flex justify-between">
                  <dt className="text-[var(--pn-text-muted)]">Total Settled Volume</dt>
                  <dd className="font-mono font-semibold text-[var(--pn-success)]">
                    <CurrencyAmount amountMinor={selected.lifetimeVolumeMinor} currency={selected.currency} includeCode />
                  </dd>
                </div>
              </dl>

              <div className="space-y-2.5">
                <h4 className="font-semibold text-[var(--pn-text)]">Related Ledger Records ({relatedTx.length})</h4>
                {relatedTx.map((t) => (
                  <div key={t.id} className="flex items-center justify-between rounded-lg border border-[var(--pn-border)] bg-[var(--pn-surface)] p-3">
                    <div>
                      <p className="font-medium text-[var(--pn-text)]">{t.reference}</p>
                      <p className="text-[11px] text-[var(--pn-text-muted)]">{t.description}</p>
                    </div>
                    <CurrencyAmount amountMinor={t.amount.amount} currency={t.amount.currency} includeCode />
                  </div>
                ))}
              </div>
            </div>
          )}
        </SheetContent>
      </Sheet>
    </PageFade>
  );
}
