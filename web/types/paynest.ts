export type UserRole = "user" | "reviewer" | "admin";

export interface AuthUser {
  id: string;
  email: string;
  name?: string;
  roles: UserRole[];
  created_at: string;
}

export interface SessionState {
  authenticated: boolean;
  user: AuthUser | null;
  mode: "mock" | "api";
  expiresAt?: string;
}

export interface ApiErrorDetail {
  code: string;
  message: string;
  request_id?: string;
  fields?: Record<string, string>;
}

export interface ApiErrorEnvelope {
  error: ApiErrorDetail;
}

export interface Money {
  amount: number; // integer minor units
  currency: string;
}

export interface Wallet {
  id: string;
  owner_id: string | null;
  currency: string;
  created_at: string;
  // Extended UI/demo fields (clearly badged when seeded/mock):
  label?: string;
  availableMinor?: number;
  heldMinor?: number;
  frozen?: boolean;
  source?: "live" | "demo";
}

export interface WalletBalance {
  wallet_id: string;
  balance: Money;
}

export interface DepositResult {
  transaction_id: string;
  wallet_id: string;
  amount: Money;
  created_at: string;
}

export interface LedgerEntry {
  id: number | string;
  transaction_id: string;
  wallet_id?: string;
  reference?: string;
  description?: string;
  direction: "debit" | "credit";
  amount: Money;
  status?: "completed" | "pending" | "failed";
  idempotency_key?: string;
  related_transfer_id?: string;
  created_at: string;
  source?: "live" | "demo";
}

export type TransferState =
  | "pending"
  | "in_review"
  | "funds_held"
  | "completed"
  | "compensating"
  | "failed"
  | "reversed";

export interface Transfer {
  id: string;
  from: string;
  to: string;
  recipient_label?: string;
  amount: number; // minor units
  currency: string;
  state: TransferState;
  failure_reason?: string;
  idempotency_key?: string;
  created_at: string;
  updated_at: string;
  steps?: { name: string; status: "done" | "active" | "pending" | "failed"; timestamp: string; detail: string }[];
  source?: "live" | "demo";
}

export interface FXQuote {
  id: string;
  sell: Money;
  buy: Money;
  fee: Money;
  rate: string; // exact decimal string from Go fx.Rate
  expires_at: string;
  transaction_id?: string;
  source?: "live" | "demo";
}

export type AssetCategory =
  | "disputes"
  | "invoices"
  | "receipts"
  | "merchant-documents"
  | "attachments";

export interface PaymentAsset {
  id: string;
  owner_id: string;
  category: AssetCategory;
  resource_id: string;
  bucket: string;
  object_key: string;
  filename: string;
  content_type: string;
  size_bytes: number;
  sha256?: string;
  status: "pending" | "ready" | "failed" | "deleted";
  created_at: string;
  uploaded_at?: string;
}

export interface PresignedUpload {
  asset: PaymentAsset;
  upload_url: string;
  method: string;
  expires_at: string;
}

export interface PresignedDownload {
  asset_id: string;
  download_url: string;
  method: string;
  expires_at: string;
}

export type WebhookEventType =
  | "transfer.completed.v1"
  | "transfer.failed.v1"
  | "transfer.review_required.v1";

export interface WebhookEndpoint {
  id: string;
  user_id: string;
  url: string;
  event_types: string[];
  secret?: string; // returned only on creation
  created_at: string;
  source?: "live" | "demo";
}

export interface WebhookDelivery {
  id: string;
  endpoint_id: string;
  event_id: string;
  event_type: string;
  payload?: string;
  state: "pending" | "succeeded" | "failed";
  attempts: number;
  next_attempt_at: string;
  last_status: number;
  last_error: string;
  last_response_ms: number;
  created_at: string;
}

export interface RiskItem {
  id: string;
  transfer_id: string;
  account_label: string;
  amount: Money;
  score: number;
  rule: string;
  status: "in_review" | "approved" | "rejected";
  velocity_count: number;
  velocity_window: string;
  created_at: string;
  note?: string;
}

export interface NotificationItem {
  id: string;
  category: "transaction" | "security" | "system";
  title: string;
  body: string;
  read: boolean;
  created_at: string;
}

export interface DashboardMetrics {
  totalBalanceMinor: number;
  availableBalanceMinor: number;
  heldBalanceMinor: number;
  incomingMinor: number;
  outgoingMinor: number;
  successfulCount: number;
  failedCount: number;
  pendingCount: number;
  volumeSeries: { date: string; volume: number; incoming: number; outgoing: number; successRate: number }[];
  statusDistribution: { name: string; value: number; color: string }[];
  currencyDistribution: { currency: string; share: number; minor: number; color: string }[];
}
