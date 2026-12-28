import { randomIdempotencyKey } from "@/lib/utils";
import type { ApiErrorDetail, ApiErrorEnvelope } from "@/types/paynest";

export class PaynestApiError extends Error {
  status: number;
  code: string;
  requestId?: string;
  fields?: Record<string, string>;

  constructor(status: number, detail: ApiErrorDetail) {
    super(detail.message || "Request failed");
    this.name = "PaynestApiError";
    this.status = status;
    this.code = detail.code || "api_error";
    this.requestId = detail.request_id;
    this.fields = detail.fields;
  }
}

export interface ApiRequestOptions {
  method?: "GET" | "POST" | "PUT" | "DELETE";
  body?: unknown;
  headers?: Record<string, string>;
  idempotent?: boolean;
  idempotencyKey?: string;
  signal?: AbortSignal;
  timeoutMs?: number;
  retries?: number;
}

const DEFAULT_TIMEOUT_MS = 12_000;

export async function apiFetch<T>(path: string, opts: ApiRequestOptions = {}): Promise<T> {
  const method = opts.method ?? "GET";
  const maxRetries = opts.retries ?? (method === "GET" ? 1 : 0);
  const timeoutMs = opts.timeoutMs ?? DEFAULT_TIMEOUT_MS;
  const idempotencyKey = opts.idempotent ? opts.idempotencyKey || randomIdempotencyKey() : undefined;

  let lastError: unknown;
  for (let attempt = 0; attempt <= maxRetries; attempt++) {
    const controller = new AbortController();
    const timer = setTimeout(() => controller.abort(new Error("Request timed out")), timeoutMs);

    const onExternalAbort = () => controller.abort(opts.signal?.reason);
    opts.signal?.addEventListener("abort", onExternalAbort, { once: true });

    try {
      const headers = new Headers(opts.headers);
      if (idempotencyKey) {
        headers.set("Idempotency-Key", idempotencyKey);
      }
      let payload: BodyInit | undefined;
      if (opts.body instanceof FormData) {
        payload = opts.body;
      } else if (opts.body !== undefined) {
        headers.set("Content-Type", "application/json");
        payload = JSON.stringify(opts.body);
      }

      const response = await fetch(path, {
        method,
        headers,
        body: payload,
        signal: controller.signal,
        credentials: "same-origin",
        cache: "no-store",
      });

      if (response.status === 204) {
        return undefined as T;
      }

      const contentType = response.headers.get("content-type") || "";
      if (!response.ok) {
        let detail: ApiErrorDetail = {
          code: `http_${response.status}`,
          message: response.statusText || "Unexpected response",
        };
        if (contentType.includes("application/json")) {
          const json = (await response.json().catch(() => null)) as Partial<ApiErrorEnvelope> | null;
          if (json?.error) {
            detail = json.error;
          }
        }
        throw new PaynestApiError(response.status, detail);
      }

      if (contentType.includes("text/csv") || contentType.includes("application/octet-stream")) {
        return (await response.text()) as T;
      }

      return (await response.json()) as T;
    } catch (err) {
      lastError = err;
      const isRetryable =
        attempt < maxRetries &&
        !(err instanceof PaynestApiError && err.status >= 400 && err.status < 500) &&
        !opts.signal?.aborted;
      if (!isRetryable) {
        throw err;
      }
      await new Promise((r) => setTimeout(r, 250 * (attempt + 1)));
    } finally {
      clearTimeout(timer);
      opts.signal?.removeEventListener("abort", onExternalAbort);
    }
  }
  throw lastError;
}
