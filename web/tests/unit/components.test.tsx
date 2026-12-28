import React from "react";
import { describe, expect, it, vi, beforeEach } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { PaynestLogo } from "@/components/PaynestLogo";
import { DemoModeBadge } from "@/components/dashboard/DemoModeBadge";
import { StatusBadge } from "@/components/dashboard/StatusBadge";
import { BalanceCard } from "@/components/dashboard/BalanceCard";
import { TransactionTable } from "@/components/tables/TransactionTable";
import AdminPage from "@/app/(app)/admin/page";
import { useUIStore } from "@/stores/uiStore";
import type { LedgerEntry, Wallet } from "@/types/paynest";

vi.mock("next/link", () => ({
  default: ({ href, children, ...props }: React.AnchorHTMLAttributes<HTMLAnchorElement> & { href: string }) => (
    <a href={href} {...props}>
      {children}
    </a>
  ),
}));

vi.mock("motion/react", () => ({
  motion: new Proxy(
    {},
    {
      get:
        (_target, prop: string) =>
        ({ children, ...rest }: React.HTMLAttributes<HTMLElement>) =>
          React.createElement(prop === "div" || prop === "section" ? prop : "div", rest, children),
    },
  ),
  useReducedMotion: () => true,
}));

vi.mock("@/hooks/useSession", () => ({
  useSession: () => ({
    session: {
      authenticated: true,
      mode: "mock",
      user: {
        id: "usr-demo-1",
        email: "ops@paynest.io",
        name: "Paynest Ops",
        roles: ["admin"],
        created_at: "2026-01-01T00:00:00Z",
      },
    },
    isLoading: false,
    logout: vi.fn(),
  }),
}));

function renderWithQuery(ui: React.ReactElement) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(<QueryClientProvider client={client}>{ui}</QueryClientProvider>);
}

describe("Paynest core UI & financial components", () => {
  beforeEach(() => {
    useUIStore.setState({ demoRole: "admin" });
  });

  it("renders PaynestLogo wordmark by default and hides wordmark when collapsed", () => {
    const { rerender } = render(<PaynestLogo />);
    expect(screen.getByText("Paynest")).toBeInTheDocument();

    rerender(<PaynestLogo collapsed />);
    expect(screen.queryByText("Paynest")).not.toBeInTheDocument();
  });

  it("displays DEMO DATA indicator in mock mode", () => {
    render(<DemoModeBadge />);
    expect(screen.getByText("DEMO DATA")).toBeInTheDocument();
  });

  it("maps transfer & review statuses to crisp badges", () => {
    const { rerender } = render(<StatusBadge status="in_review" />);
    expect(screen.getByText("In Review")).toBeInTheDocument();

    rerender(<StatusBadge status="funds_held" />);
    expect(screen.getByText("Funds Held")).toBeInTheDocument();
  });

  it("renders BalanceCard with exact integer ledger total, available, and held figures", () => {
    const wallet: Wallet = {
      id: "0195f100-0001-7000-8000-000000000001",
      owner_id: "usr-1",
      currency: "USD",
      label: "Operating Treasury",
      availableMinor: 125_000,
      heldMinor: 25_000,
      frozen: false,
      created_at: "2026-03-01T10:00:00Z",
      source: "demo",
    };

    render(<BalanceCard wallet={wallet} />);
    expect(screen.getByText("Operating Treasury")).toBeInTheDocument();
    expect(screen.getByText("$1,500.00")).toBeInTheDocument();
    expect(screen.getByText("$1,250.00")).toBeInTheDocument();
    expect(screen.getByText("$250.00")).toBeInTheDocument();
  });

  it("renders TransactionTable rows and fires selection callback", () => {
    const onSelect = vi.fn();
    const entries: LedgerEntry[] = [
      {
        id: 1,
        transaction_id: "0195f999-aaaa-7000-8000-000000000001",
        reference: "SETTLE-8812",
        description: "Merchant disbursement",
        direction: "debit",
        amount: { amount: 42_500, currency: "USD" },
        status: "completed",
        created_at: "2026-03-20T12:00:00Z",
      },
    ];

    render(<TransactionTable entries={entries} onSelect={onSelect} />);
    expect(screen.getByText("SETTLE-8812")).toBeInTheDocument();
    expect(screen.getByText("-$425.00")).toBeInTheDocument();

    fireEvent.click(screen.getByText("SETTLE-8812"));
    expect(onSelect).toHaveBeenCalledTimes(1);
  });

  it("enforces role-aware access on AdminPage for user vs admin role", async () => {
    useUIStore.setState({ demoRole: "user" });
    const { rerender } = renderWithQuery(<AdminPage />);
    expect(screen.getByText("Admin / Reviewer Clearance Required")).toBeInTheDocument();

    useUIStore.setState({ demoRole: "admin" });
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    rerender(
      <QueryClientProvider client={client}>
        <AdminPage />
      </QueryClientProvider>,
    );
    expect(screen.getByText("Platform Governance & Admin Console")).toBeInTheDocument();
    await waitFor(() => {
      expect(screen.getByText(/Users & Roles Matrix/i)).toBeInTheDocument();
    });
  });
});
