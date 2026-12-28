import { apiFetch } from "@/lib/api/client";
import { publicConfig } from "@/lib/config/env";
import { mockStore } from "@/mocks/handlers/mockStore";
import { SEED_MERCHANTS, SEED_RECONCILIATION } from "@/mocks";
import type {
  AssetCategory,
  DashboardMetrics,
  DepositResult,
  FXQuote,
  LedgerEntry,
  NotificationItem,
  PaymentAsset,
  PresignedDownload,
  RiskItem,
  Transfer,
  Wallet,
  WebhookDelivery,
  WebhookEndpoint,
} from "@/types/paynest";

const TRACKED_STORAGE_KEY = "paynest.tracked_ids.v1";

function readTrackedIds(): { wallets: string[]; transfers: string[] } {
  if (typeof window === "undefined") return { wallets: [], transfers: [] };
  try {
    const raw = window.localStorage.getItem(TRACKED_STORAGE_KEY);
    if (!raw) return { wallets: [], transfers: [] };
    const parsed = JSON.parse(raw) as Partial<{ wallets: string[]; transfers: string[] }>;
    return {
      wallets: Array.isArray(parsed.wallets) ? parsed.wallets : [],
      transfers: Array.isArray(parsed.transfers) ? parsed.transfers : [],
    };
  } catch {
    return { wallets: [], transfers: [] };
  }
}

function saveTrackedId(kind: "wallets" | "transfers", id: string): void {
  if (typeof window === "undefined") return;
  const current = readTrackedIds();
  if (!current[kind].includes(id)) {
    current[kind].unshift(id);
    window.localStorage.setItem(TRACKED_STORAGE_KEY, JSON.stringify(current));
  }
}

export interface WalletRepository {
  listWallets(): Promise<Wallet[]>;
  createWallet(currency: string): Promise<Wallet>;
  deposit(walletId: string, amountMinor: number, currency: string, idempotencyKey?: string): Promise<DepositResult>;
}

export interface TransactionRepository {
  listTransactions(): Promise<LedgerEntry[]>;
  exportStatementCsv(walletId: string, from: string, to: string): Promise<string>;
}

export interface TransferRepository {
  listTransfers(): Promise<Transfer[]>;
  createTransfer(input: { from: string; to: string; amount: number; currency: string; idempotencyKey: string }): Promise<Transfer>;
  getTransfer(id: string): Promise<Transfer | undefined>;
}

export interface FXRepository {
  listConversions(): Promise<FXQuote[]>;
  createQuote(input: { from: string; to: string; sell_amount?: number; buy_amount?: number }): Promise<FXQuote>;
  convertQuote(quote: FXQuote, idempotencyKey?: string): Promise<FXQuote>;
}

export interface WebhookRepository {
  listEndpoints(): Promise<WebhookEndpoint[]>;
  createEndpoint(url: string, eventTypes: string[]): Promise<WebhookEndpoint>;
  deleteEndpoint(id: string): Promise<void>;
  listDeliveries(endpointId: string): Promise<WebhookDelivery[]>;
  replayDelivery(id: string): Promise<{ id: string; state: string }>;
}

export interface RiskRepository {
  listRiskQueue(): Promise<RiskItem[]>;
  submitDemoVerdict(id: string, action: "approve" | "reject", note?: string): Promise<RiskItem[]>;
}

export interface NotificationRepository {
  listNotifications(): Promise<NotificationItem[]>;
  markRead(id: string): Promise<void>;
}

export interface ReportRepository {
  getDashboard(): Promise<DashboardMetrics>;
  listReconciliationRuns(): Promise<typeof SEED_RECONCILIATION>;
  listMerchants(): Promise<typeof SEED_MERCHANTS>;
}

export interface AssetRepository {
  listAssets(): Promise<PaymentAsset[]>;
  uploadAsset(input: { category: AssetCategory; resourceId: string; file: File }): Promise<PaymentAsset>;
  getDownloadUrl(id: string): Promise<PresignedDownload>;
  deleteAsset(id: string): Promise<void>;
}

const isMockMode = () => publicConfig.dataMode === "mock";

export const walletRepository: WalletRepository = {
  async listWallets() {
    if (isMockMode()) return mockStore.wallets.map((w) => ({ ...w }));
    const tracked = readTrackedIds().wallets;
    if (tracked.length === 0) return [];
    const results = await Promise.all(
      tracked.map(async (id) => {
        try {
          const [w, b] = await Promise.all([
            apiFetch<Wallet>(`/api/gateway/v1/wallets/${id}`),
            apiFetch<{ wallet_id: string; balance: { amount: number; currency: string } }>(
              `/api/gateway/v1/wallets/${id}/balance`,
            ),
          ]);
          return {
            ...w,
            availableMinor: b.balance.amount,
            heldMinor: 0,
            source: "live" as const,
          };
        } catch {
          return null;
        }
      }),
    );
    return results.filter((w): w is NonNullable<typeof w> => w !== null);
  },

  async createWallet(currency: string) {
    if (isMockMode()) {
      const created: Wallet = {
        id: `demo-wal-${Date.now().toString(16)}`,
        owner_id: "0195f100-0001-7000-8000-000000000001",
        currency,
        label: `Treasury ${currency}`,
        availableMinor: 0,
        heldMinor: 0,
        frozen: false,
        created_at: new Date().toISOString(),
        source: "demo",
      };
      mockStore.wallets.unshift(created);
      return created;
    }
    const created = await apiFetch<Wallet>("/api/gateway/v1/wallets", {
      method: "POST",
      body: { currency },
    });
    saveTrackedId("wallets", created.id);
    return { ...created, availableMinor: 0, heldMinor: 0, source: "live" };
  },

  async deposit(walletId, amountMinor, currency, idempotencyKey) {
    if (isMockMode()) {
      return mockStore.deposit(walletId, amountMinor, currency, idempotencyKey);
    }
    return apiFetch<DepositResult>(`/api/gateway/v1/wallets/${walletId}/deposits`, {
      method: "POST",
      idempotent: true,
      idempotencyKey,
      body: { amount: amountMinor, currency },
    });
  },
};

export const transactionRepository: TransactionRepository = {
  async listTransactions() {
    // Note: Gateway exposes /v1/wallets/{id}/statement.csv rather than a global /v1/transactions list.
    return mockStore.transactions.map((t) => ({ ...t }));
  },

  async exportStatementCsv(walletId, from, to) {
    if (isMockMode()) {
      const rows = [
        ["date", "description", "amount", "balance", "currency", "transaction_id"].join(","),
        ...mockStore.transactions
          .filter((t) => !walletId || t.wallet_id === walletId)
          .map((t) =>
            [
              t.created_at,
              `"${(t.description || t.reference || "Entry").replace(/"/g, '""')}"`,
              String(t.direction === "debit" ? -t.amount.amount : t.amount.amount),
              String(t.amount.amount),
              t.amount.currency,
              t.transaction_id,
            ].join(","),
          ),
      ];
      return rows.join("\n");
    }
    return apiFetch<string>(`/api/gateway/v1/wallets/${walletId}/statement.csv?from=${from}&to=${to}`);
  },
};

export const transferRepository: TransferRepository = {
  async listTransfers() {
    if (isMockMode()) return mockStore.transfers.map((t) => ({ ...t }));
    const tracked = readTrackedIds().transfers;
    if (tracked.length === 0) return [];
    const items = await Promise.all(
      tracked.map(async (id) => {
        try {
          const t = await apiFetch<Transfer>(`/api/gateway/v1/transfers/${id}`);
          return { ...t, source: "live" as const };
        } catch {
          return null;
        }
      }),
    );
    return items.filter((t): t is NonNullable<typeof t> => t !== null);
  },

  async createTransfer(input) {
    if (isMockMode()) return mockStore.createTransfer(input);
    const created = await apiFetch<Transfer>("/api/gateway/v1/transfers", {
      method: "POST",
      idempotent: true,
      idempotencyKey: input.idempotencyKey,
      body: {
        from: input.from,
        to: input.to,
        amount: input.amount,
        currency: input.currency,
      },
    });
    saveTrackedId("transfers", created.id);
    return { ...created, source: "live" };
  },

  async getTransfer(id) {
    if (isMockMode()) return mockStore.transfers.find((t) => t.id === id);
    const t = await apiFetch<Transfer>(`/api/gateway/v1/transfers/${id}`);
    return { ...t, source: "live" };
  },
};

export const fxRepository: FXRepository = {
  async listConversions() {
    return mockStore.fxQuotes.map((q) => ({ ...q }));
  },

  async createQuote(input) {
    if (isMockMode()) {
      const side = input.sell_amount ? "sell" : "buy";
      const amt = input.sell_amount ?? input.buy_amount ?? 0;
      return mockStore.quoteFX(input.from, input.to, side, amt);
    }
    const q = await apiFetch<FXQuote>("/api/gateway/v1/fx/quotes", {
      method: "POST",
      body: input,
    });
    return { ...q, source: "live" };
  },

  async convertQuote(quote, idempotencyKey) {
    if (isMockMode()) return mockStore.convertFX(quote);
    const converted = await apiFetch<FXQuote>("/api/gateway/v1/fx/conversions", {
      method: "POST",
      idempotent: true,
      idempotencyKey: idempotencyKey || quote.id,
      body: { quote_id: quote.id },
    });
    return { ...converted, source: "live" };
  },
};

export const webhookRepository: WebhookRepository = {
  async listEndpoints() {
    if (isMockMode()) return mockStore.endpoints.map((e) => ({ ...e }));
    const res = await apiFetch<{ endpoints: WebhookEndpoint[] }>("/api/gateway/v1/webhooks/endpoints");
    return (res.endpoints ?? []).map((e) => ({ ...e, source: "live" as const }));
  },

  async createEndpoint(url, eventTypes) {
    if (isMockMode()) return mockStore.registerEndpoint(url, eventTypes);
    const created = await apiFetch<WebhookEndpoint>("/api/gateway/v1/webhooks/endpoints", {
      method: "POST",
      body: { url, event_types: eventTypes },
    });
    return { ...created, source: "live" };
  },

  async deleteEndpoint(id) {
    if (isMockMode()) {
      mockStore.endpoints = mockStore.endpoints.filter((e) => e.id !== id);
      return;
    }
    await apiFetch<void>(`/api/gateway/v1/webhooks/endpoints/${id}`, { method: "DELETE" });
  },

  async listDeliveries(endpointId) {
    if (isMockMode()) {
      return mockStore.deliveries
        .filter((d) => !endpointId || d.endpoint_id === endpointId)
        .map((d) => ({ ...d }));
    }
    const res = await apiFetch<{ deliveries: WebhookDelivery[] }>(
      `/api/gateway/v1/webhooks/deliveries?endpoint=${encodeURIComponent(endpointId)}`,
    );
    return res.deliveries ?? [];
  },

  async replayDelivery(id) {
    if (isMockMode()) {
      mockStore.deliveries = mockStore.deliveries.map((d) =>
        d.id === id ? { ...d, state: "pending", attempts: d.attempts + 1 } : d,
      );
      return { id, state: "pending" };
    }
    return apiFetch<{ id: string; state: string }>(`/api/gateway/v1/webhooks/deliveries/${id}/replay`, {
      method: "POST",
    });
  },
};

export const riskRepository: RiskRepository = {
  async listRiskQueue() {
    // Public gateway does not expose /internal/transfers/{id}/approve|reject (mTLS reviewer only).
    return mockStore.riskItems.map((r) => ({ ...r }));
  },
  async submitDemoVerdict(id, action, note) {
    mockStore.riskItems = mockStore.riskItems.map((r) =>
      r.id === id
        ? {
            ...r,
            status: action === "approve" ? "approved" : "rejected",
            note: note || `Demo ${action} recorded in UI state`,
          }
        : r,
    );
    return mockStore.riskItems.map((r) => ({ ...r }));
  },
};

export const notificationRepository: NotificationRepository = {
  async listNotifications() {
    return mockStore.notifications.map((n) => ({ ...n }));
  },
  async markRead(id) {
    mockStore.notifications = mockStore.notifications.map((n) =>
      n.id === id ? { ...n, read: true } : n,
    );
  },
};

export const reportRepository: ReportRepository = {
  async getDashboard() {
    return mockStore.getDashboard();
  },
  async listReconciliationRuns() {
    return [...SEED_RECONCILIATION];
  },
  async listMerchants() {
    return [...SEED_MERCHANTS];
  },
};

export const assetRepository: AssetRepository = {
  async listAssets() {
    return mockStore.assets.map((a) => ({ ...a }));
  },

  async uploadAsset({ category, resourceId, file }) {
    if (isMockMode()) {
      const created = mockStore.addAsset(category, resourceId, file.name, file.type, file.size);
      return created;
    }
    const form = new FormData();
    form.set("category", category);
    form.set("resource_id", resourceId);
    form.set("file", file, file.name);
    const created = await apiFetch<PaymentAsset>("/api/gateway/v1/assets", {
      method: "POST",
      body: form,
    });
    mockStore.assets.unshift(created);
    return created;
  },

  async getDownloadUrl(id) {
    if (isMockMode()) {
      return {
        asset_id: id,
        download_url: "#demo-presigned-url",
        method: "GET",
        expires_at: new Date(Date.now() + 300_000).toISOString(),
      };
    }
    return apiFetch<PresignedDownload>(`/api/gateway/v1/assets/${id}/url`);
  },

  async deleteAsset(id) {
    if (!isMockMode()) {
      await apiFetch<void>(`/api/gateway/v1/assets/${id}`, { method: "DELETE" });
    }
    mockStore.assets = mockStore.assets.filter((a) => a.id !== id);
  },
};
