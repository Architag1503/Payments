"use client";

import type { ColumnDef } from "@tanstack/react-table";
import { DataTable } from "@/components/tables/DataTable";
import { CurrencyAmount } from "@/components/dashboard/CurrencyAmount";
import { StatusBadge } from "@/components/dashboard/StatusBadge";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { formatDateTimeUTC } from "@/lib/utils";
import type { LedgerEntry } from "@/types/paynest";
import { Eye } from "lucide-react";

export function TransactionTable({
  entries,
  onSelect,
}: {
  entries: LedgerEntry[];
  onSelect?: (entry: LedgerEntry) => void;
}) {
  const columns: ColumnDef<LedgerEntry, unknown>[] = [
    {
      accessorKey: "transaction_id",
      header: "Transaction ID",
      cell: ({ row }) => (
        <span className="font-mono text-xs text-[var(--pn-cyan)]">
          {row.original.transaction_id.slice(0, 14)}…
        </span>
      ),
    },
    {
      accessorKey: "reference",
      header: "Reference",
      cell: ({ row }) => (
        <div>
          <p className="font-medium text-[var(--pn-text)]">{row.original.reference || "Ledger Entry"}</p>
          <p className="text-xs text-[var(--pn-text-muted)] line-clamp-1">{row.original.description}</p>
        </div>
      ),
    },
    {
      accessorKey: "direction",
      header: "Type",
      cell: ({ row }) => (
        <Badge variant={row.original.direction === "credit" ? "success" : "outline"} className="capitalize">
          {row.original.direction}
        </Badge>
      ),
    },
    {
      accessorFn: (row) => row.amount.amount,
      id: "amount",
      header: "Amount",
      cell: ({ row }) => (
        <CurrencyAmount
          amountMinor={
            row.original.direction === "debit"
              ? -row.original.amount.amount
              : row.original.amount.amount
          }
          currency={row.original.amount.currency}
          signed
          className="tabular-money"
        />
      ),
    },
    {
      accessorFn: (row) => row.amount.currency,
      id: "currency",
      header: "Currency",
      cell: ({ row }) => <span className="font-mono text-xs text-[var(--pn-text-secondary)]">{row.original.amount.currency}</span>,
    },
    {
      accessorKey: "status",
      header: "Status",
      cell: ({ row }) => <StatusBadge status={row.original.status || "completed"} />,
    },
    {
      accessorKey: "created_at",
      header: "Date",
      cell: ({ row }) => (
        <span className="font-mono text-xs text-[var(--pn-text-secondary)]">
          {formatDateTimeUTC(row.original.created_at)}
        </span>
      ),
    },
    {
      id: "action",
      header: "Inspect",
      enableSorting: false,
      cell: ({ row }) => (
        <Button
          type="button"
          size="sm"
          variant="ghost"
          aria-label={`Inspect transaction ${row.original.reference || row.original.transaction_id}`}
          onClick={(e) => {
            e.stopPropagation();
            onSelect?.(row.original);
          }}
        >
          <Eye className="h-3.5 w-3.5" />
          View
        </Button>
      ),
    },
  ];

  return <DataTable columns={columns} data={entries} onRowClick={onSelect} />;
}
