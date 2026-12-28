"use client";

import { useMemo, useState } from "react";
import { SEED_INVOICES, type SeedInvoice } from "@/mocks";
import { PageHeader } from "@/components/dashboard/PageHeader";
import { CurrencyAmount } from "@/components/dashboard/CurrencyAmount";
import { StatusBadge } from "@/components/dashboard/StatusBadge";
import { ExportButton } from "@/components/dashboard/ActionButtons";
import { FeatureComingSoon } from "@/components/dashboard/StateCards";
import { FilterBar, SearchInput } from "@/components/forms/FinancialInputs";
import { DataTable } from "@/components/tables/DataTable";
import { PageFade } from "@/components/motion/MotionPrimitives";
import { Button } from "@/components/ui/button";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { formatDateUTC } from "@/lib/utils";
import type { ColumnDef } from "@tanstack/react-table";
import { toast } from "sonner";

export function InvoicesView() {
  const [search, setSearch] = useState("");
  const [status, setStatus] = useState("ALL");
  const [selected, setSelected] = useState<SeedInvoice | null>(null);

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    return SEED_INVOICES.filter((inv) => {
      if (status !== "ALL" && inv.status !== status) return false;
      if (q) {
        const hay = `${inv.invoiceNumber} ${inv.customerName} ${inv.customerEmail}`.toLowerCase();
        if (!hay.includes(q)) return false;
      }
      return true;
    });
  }, [search, status]);

  const downloadInvoiceCsv = (inv: SeedInvoice) => {
    const rows = [
      "invoice_number,customer,currency,amount_minor,status,due_date",
      `${inv.invoiceNumber},"${inv.customerName}",${inv.currency},${inv.amountMinor},${inv.status},${inv.dueDate}`,
    ].join("\n");
    const blob = new Blob([rows], { type: "text/csv;charset=utf-8" });
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = `${inv.invoiceNumber}.csv`;
    a.click();
    URL.revokeObjectURL(url);
    toast.success(`Exported ${inv.invoiceNumber}.csv`);
  };

  const columns: ColumnDef<SeedInvoice, unknown>[] = [
    {
      accessorKey: "invoiceNumber",
      header: "Invoice",
      cell: ({ row }) => <span className="font-mono font-semibold text-[var(--pn-cyan)]">{row.original.invoiceNumber}</span>,
    },
    {
      accessorKey: "customerName",
      header: "Customer",
      cell: ({ row }) => (
        <div>
          <p className="font-medium text-[var(--pn-text)]">{row.original.customerName}</p>
          <p className="text-xs text-[var(--pn-text-muted)]">{row.original.customerEmail}</p>
        </div>
      ),
    },
    {
      accessorKey: "amountMinor",
      header: "Amount",
      cell: ({ row }) => (
        <CurrencyAmount amountMinor={row.original.amountMinor} currency={row.original.currency} includeCode className="tabular-money" />
      ),
    },
    {
      accessorKey: "status",
      header: "Status",
      cell: ({ row }) => <StatusBadge status={row.original.status} />,
    },
    {
      accessorKey: "dueDate",
      header: "Due Date",
      cell: ({ row }) => (
        <span className="font-mono text-xs text-[var(--pn-text-secondary)]">
          {formatDateUTC(row.original.dueDate)}
        </span>
      ),
    },
    {
      id: "actions",
      header: "Preview",
      enableSorting: false,
      cell: ({ row }) => (
        <Button
          type="button"
          size="sm"
          variant="ghost"
          onClick={(e) => {
            e.stopPropagation();
            setSelected(row.original);
          }}
        >
          Inspect
        </Button>
      ),
    },
  ];

  return (
    <PageFade>
      <PageHeader
        title="Invoices & Billing Statements"
        description="Track customer invoices, due windows, line-item breakdowns, and private receipt vault uploads."
        breadcrumbs={[{ label: "Paynest", href: "/dashboard" }, { label: "Invoices" }]}
        badgeLabel="DEMO BILLING PREVIEW"
        forceDemo
      />

      <FeatureComingSoon
        moduleName="Billing Invoices State Machine"
        backendStatus="Preview UI / Asset Vault Ready"
        notes="Invoice attachments store cleanly via /v1/assets (`invoices/{invoice_id}/`) in Neon private storage, while billing cycle generation renders demo invoices cleanly."
      />

      <FilterBar className="mb-5">
        <SearchInput
          value={search}
          onChange={setSearch}
          placeholder="Search invoice # or customer…"
          className="min-w-[240px] flex-1"
        />
        <Select value={status} onValueChange={setStatus}>
          <SelectTrigger className="w-40" aria-label="Filter invoice status">
            <SelectValue placeholder="Status" />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value="ALL">All Statuses</SelectItem>
            <SelectItem value="paid">Paid</SelectItem>
            <SelectItem value="pending">Pending</SelectItem>
            <SelectItem value="overdue">Overdue</SelectItem>
          </SelectContent>
        </Select>
      </FilterBar>

      <DataTable columns={columns} data={filtered} onRowClick={setSelected} />

      <Sheet open={!!selected} onOpenChange={(o) => !o && setSelected(null)}>
        <SheetContent>
          <SheetHeader>
            <SheetTitle>Invoice {selected?.invoiceNumber}</SheetTitle>
            <SheetDescription>Itemized minor-unit breakdown &amp; customer details</SheetDescription>
          </SheetHeader>
          {selected && (
            <div className="space-y-5 text-xs">
              <div className="rounded-xl border border-[var(--pn-border)] bg-[var(--pn-surface)] p-4 space-y-2">
                <div className="flex items-center justify-between">
                  <span className="text-[var(--pn-text-secondary)]">{selected.customerName}</span>
                  <StatusBadge status={selected.status} />
                </div>
                <p className="tabular-money text-2xl font-semibold text-[var(--pn-text)]">
                  <CurrencyAmount amountMinor={selected.amountMinor} currency={selected.currency} includeCode />
                </p>
                <p className="font-mono text-[11px] text-[var(--pn-text-muted)]">
                  Issued {formatDateUTC(selected.issuedAt)} • Due {formatDateUTC(selected.dueDate)}
                </p>
              </div>

              <div className="space-y-2 rounded-xl border border-[var(--pn-border)] bg-[var(--pn-surface)] p-4">
                <p className="font-semibold text-[var(--pn-text)]">Line Items</p>
                {selected.lineItems.map((li) => (
                  <div key={li.label} className="flex items-center justify-between border-t border-[var(--pn-border-subtle)] pt-2">
                    <span className="text-[var(--pn-text-secondary)]">{li.quantity} × {li.label}</span>
                    <CurrencyAmount amountMinor={li.unitMinor * li.quantity} currency={selected.currency} />
                  </div>
                ))}
              </div>

              <ExportButton onExport={() => downloadInvoiceCsv(selected)} label="Download Summary CSV" />
            </div>
          )}
        </SheetContent>
      </Sheet>
    </PageFade>
  );
}
