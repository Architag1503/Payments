import { currencyExponent, parseMinorUnits } from "@/lib/formatters/money";
import { randomIdempotencyKey } from "@/lib/utils";
import {
  SEED_DASHBOARD,
  SEED_DEV_RATES,
  SEED_FX_QUOTES,
  SEED_NOTIFICATIONS,
  SEED_PAYMENT_LINKS,
  SEED_RISK_ITEMS,
  SEED_TRANSACTIONS,
  SEED_TRANSFERS,
  SEED_WALLETS,
  SEED_WEBHOOK_DELIVERIES,
  SEED_WEBHOOK_ENDPOINTS,
} from "@/mocks";
import type {
  AssetCategory,
  DashboardMetrics,
  DepositResult,
  FXQuote,
  LedgerEntry,
  NotificationItem,
  PaymentAsset,
  RiskItem,
  Transfer,
  Wallet,
  WebhookDelivery,
  WebhookEndpoint,
} from "@/types/paynest";

class MockPaynestStore {
  wallets: Wallet[] = structuredClone(SEED_WALLETS);
  transactions: LedgerEntry[] = structuredClone(SEED_TRANSACTIONS);
  transfers: Transfer[] = structuredClone(SEED_TRANSFERS);
  fxQuotes: FXQuote[] = structuredClone(SEED_FX_QUOTES);
  endpoints: WebhookEndpoint[] = structuredClone(SEED_WEBHOOK_ENDPOINTS);
  deliveries: WebhookDelivery[] = structuredClone(SEED_WEBHOOK_DELIVERIES);
  riskItems: RiskItem[] = structuredClone(SEED_RISK_ITEMS);
  notifications: NotificationItem[] = structuredClone(SEED_NOTIFICATIONS);
  paymentLinks = structuredClone(SEED_PAYMENT_LINKS);
  assets: PaymentAsset[] = [
    {
      id: "0195f800-0001-7000-8000-000000000001",
      owner_id: "0195f100-0001-7000-8000-000000000001",
      category: "receipts",
      resource_id: "STL-2026-9841",
      bucket: "payment-assets",
      object_key: "receipts/STL-2026-9841/0195f800-receipt.pdf",
      filename: "settlement-9841.pdf",
      content_type: "application/pdf",
      size_bytes: 184220,
      sha256: "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
      status: "ready",
      created_at: "2026-12-28T09:42:10Z",
      uploaded_at: "2026-12-28T09:42:11Z",
    },
    {
      id: "0195f800-0002-7000-8000-000000000002",
      owner_id: "0195f100-0001-7000-8000-000000000001",
      category: "disputes",
      resource_id: "dsp-2026-019",
      bucket: "payment-assets",
      object_key: "disputes/dsp-2026-019/0195f800-invoice.pdf",
      filename: "shipping-manifest-409.pdf",
      content_type: "application/pdf",
      size_bytes: 342190,
      sha256: "8f434346648f6b96df89dda901c5176b10a6d83961dd3c1ac88b59b2dc327aa4",
      status: "ready",
      created_at: "2026-12-24T10:20:00Z",
      uploaded_at: "2026-12-24T10:20:02Z",
    },
  ];
  private seenIdempotency = new Map<string, Transfer | DepositResult>();

  getDashboard(): DashboardMetrics {
    return {
      ...SEED_DASHBOARD,
      pendingCount: this.transfers.filter((t) => t.state === "pending" || t.state === "in_review" || t.state === "funds_held").length + 4,
      successfulCount: SEED_DASHBOARD.successfulCount + Math.max(0, this.transfers.length - SEED_TRANSFERS.length),
    };
  }

  deposit(walletId: string, amountMinor: number, currency: string, idempotencyKey?: string): DepositResult {
    const cacheKey = idempotencyKey ? `dep:${walletId}:${idempotencyKey}` : "";
    if (cacheKey && this.seenIdempotency.has(cacheKey)) {
      return this.seenIdempotency.get(cacheKey) as DepositResult;
    }

    const wallet = this.wallets.find((w) => w.id === walletId);
    if (!wallet) throw new Error("Wallet not found");
    if (wallet.currency !== currency) throw new Error("Currency mismatch");

    wallet.availableMinor = (wallet.availableMinor ?? 0) + amountMinor;
    const now = new Date().toISOString();
    const txId = `demo-tx-${randomIdempotencyKey().slice(0, 8)}`;

    this.transactions.unshift({
      id: Date.now(),
      transaction_id: txId,
      wallet_id: wallet.id,
      reference: `DEP-${txId.slice(-4).toUpperCase()}`,
      description: `Demo deposit to ${wallet.label || wallet.currency}`,
      direction: "credit",
      amount: { amount: amountMinor, currency },
      status: "completed",
      idempotency_key: idempotencyKey || randomIdempotencyKey(),
      created_at: now,
      source: "demo",
    });

    const result: DepositResult = {
      transaction_id: txId,
      wallet_id: walletId,
      amount: { amount: amountMinor, currency },
      created_at: now,
    };
    if (cacheKey) this.seenIdempotency.set(cacheKey, result);
    return result;
  }

  createTransfer(input: {
    from: string;
    to: string;
    amount: number;
    currency: string;
    idempotencyKey: string;
  }): Transfer {
    const cacheKey = `trf:${input.idempotencyKey}`;
    if (this.seenIdempotency.has(cacheKey)) {
      return this.seenIdempotency.get(cacheKey) as Transfer;
    }

    const src = this.wallets.find((w) => w.id === input.from);
    const dst = this.wallets.find((w) => w.id === input.to);
    if (!src) throw new Error("Source wallet not found");
    if ((src.availableMinor ?? 0) < input.amount) throw new Error("Insufficient available funds");

    const now = new Date().toISOString();
    const highValue = input.amount >= 100_000;
    const nextState: Transfer["state"] = highValue ? "in_review" : "completed";

    src.availableMinor = (src.availableMinor ?? 0) - input.amount;
    if (highValue) {
      src.heldMinor = (src.heldMinor ?? 0) + input.amount;
    } else if (dst && dst.currency === input.currency) {
      dst.availableMinor = (dst.availableMinor ?? 0) + input.amount;
    }

    const transfer: Transfer = {
      id: `demo-trf-${randomIdempotencyKey().slice(0, 8)}`,
      from: input.from,
      to: input.to,
      recipient_label: dst?.label ?? `Wallet ${input.to.slice(0, 8)}`,
      amount: input.amount,
      currency: input.currency,
      state: nextState,
      idempotency_key: input.idempotencyKey,
      created_at: now,
      updated_at: now,
      steps: [
        { name: "hold", status: "done", timestamp: now.slice(11, 19) + "Z", detail: "Demo hold placed cleanly" },
        {
          name: "risk_screen",
          status: highValue ? "active" : "done",
          timestamp: now.slice(11, 19) + "Z",
          detail: highValue ? "Amount exceeds review threshold; queued for review" : "Velocity & rule checks cleared",
        },
        {
          name: "capture",
          status: highValue ? "pending" : "done",
          timestamp: highValue ? "—" : now.slice(11, 19) + "Z",
          detail: highValue ? "Awaiting manual reviewer verdict" : "Demo transaction completed — no real money was moved",
        },
      ],
      source: "demo",
    };

    this.transfers.unshift(transfer);
    this.transactions.unshift({
      id: Date.now(),
      transaction_id: `demo-tx-${transfer.id.slice(-8)}`,
      wallet_id: src.id,
      reference: `TRF-${transfer.id.slice(-4).toUpperCase()}`,
      description: `Demo transfer to ${transfer.recipient_label}`,
      direction: "debit",
      amount: { amount: input.amount, currency: input.currency },
      status: highValue ? "pending" : "completed",
      idempotency_key: input.idempotencyKey,
      related_transfer_id: transfer.id,
      created_at: now,
      source: "demo",
    });

    this.seenIdempotency.set(cacheKey, transfer);
    return transfer;
  }

  quoteFX(from: string, to: string, side: "sell" | "buy", amountMinor: number): FXQuote {
    const rateStr = SEED_DEV_RATES[`${from}/${to}`];
    if (!rateStr) throw new Error(`No demonstration rate available for ${from}/${to}`);

    const rateScaled = parseMinorUnits(rateStr, "USD") ?? 100;
    const fromExp = currencyExponent(from);
    const toExp = currencyExponent(to);
    const expDiff = toExp - fromExp;

    let sellAmount = amountMinor;
    let buyAmount = amountMinor;
    if (side === "sell") {
      const scaled = (BigInt(amountMinor) * BigInt(Math.round(Number(rateStr) * 10000))) / 10000n;
      const adjusted = expDiff >= 0 ? scaled * 10n ** BigInt(expDiff) : scaled / 10n ** BigInt(-expDiff);
      buyAmount = Math.max(1, Number(adjusted));
    } else {
      const inv = (BigInt(amountMinor) * 10000n) / BigInt(Math.max(1, Math.round(Number(rateStr) * 10000)));
      const adjusted = expDiff >= 0 ? inv / 10n ** BigInt(expDiff) : inv * 10n ** BigInt(-expDiff);
      sellAmount = Math.max(1, Number(adjusted));
      void rateScaled;
    }

    const fee = Math.ceil((sellAmount * 50) / 10000);
    const quote: FXQuote = {
      id: `demo-fx-${randomIdempotencyKey().slice(0, 8)}`,
      sell: { amount: sellAmount, currency: from },
      buy: { amount: buyAmount, currency: to },
      fee: { amount: fee, currency: from },
      rate: rateStr,
      expires_at: new Date(Date.now() + 30_000).toISOString(),
      source: "demo",
    };
    return quote;
  }

  convertFX(quote: FXQuote): FXQuote {
    const txId = `demo-tx-${randomIdempotencyKey().slice(0, 8)}`;
    const converted: FXQuote = { ...quote, transaction_id: txId, source: "demo" };
    this.fxQuotes.unshift(converted);
    return converted;
  }

  registerEndpoint(url: string, eventTypes: string[]): WebhookEndpoint {
    const ep: WebhookEndpoint = {
      id: `demo-ep-${randomIdempotencyKey().slice(0, 8)}`,
      user_id: "0195f100-0001-7000-8000-000000000001",
      url,
      event_types: eventTypes,
      secret: `whsec_demo_${btoa(randomIdempotencyKey()).slice(0, 28)}`,
      created_at: new Date().toISOString(),
      source: "demo",
    };
    this.endpoints.unshift(ep);
    return ep;
  }

  addAsset(category: AssetCategory, resourceId: string, filename: string, contentType: string, sizeBytes: number): PaymentAsset {
    const asset: PaymentAsset = {
      id: `demo-ast-${randomIdempotencyKey().slice(0, 8)}`,
      owner_id: "0195f100-0001-7000-8000-000000000001",
      category,
      resource_id: resourceId,
      bucket: "payment-assets",
      object_key: `${category}/${resourceId}/${randomIdempotencyKey().slice(0, 8)}-${filename}`,
      filename,
      content_type: contentType || "application/octet-stream",
      size_bytes: sizeBytes,
      sha256: randomIdempotencyKey().replace(/-/g, "").padEnd(64, "0").slice(0, 64),
      status: "ready",
      created_at: new Date().toISOString(),
      uploaded_at: new Date().toISOString(),
    };
    this.assets.unshift(asset);
    return asset;
  }
}

export const mockStore = new MockPaynestStore();
