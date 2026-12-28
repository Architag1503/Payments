/**
 * Integer minor-unit currency utilities matching backend internal/fx/convert.go.
 * Floating-point arithmetic is never used for monetary values.
 */

export const BACKEND_CURRENCIES = ["USD", "EUR", "GBP", "JPY", "KWD"] as const;
export const DISPLAY_CURRENCIES = ["USD", "INR", "EUR", "GBP", "JPY", "KWD"] as const;

export type BackendCurrency = (typeof BACKEND_CURRENCIES)[number];
export type CurrencyCode = (typeof DISPLAY_CURRENCIES)[number] | (string & {});

export interface CurrencyMeta {
  code: string;
  name: string;
  symbol: string;
  exponent: number;
  backendSupported: boolean;
}

export const CURRENCY_META: Record<string, CurrencyMeta> = {
  USD: { code: "USD", name: "US Dollar", symbol: "$", exponent: 2, backendSupported: true },
  EUR: { code: "EUR", name: "Euro", symbol: "€", exponent: 2, backendSupported: true },
  GBP: { code: "GBP", name: "British Pound", symbol: "£", exponent: 2, backendSupported: true },
  JPY: { code: "JPY", name: "Japanese Yen", symbol: "¥", exponent: 0, backendSupported: true },
  KWD: { code: "KWD", name: "Kuwaiti Dinar", symbol: "KWD ", exponent: 3, backendSupported: true },
  INR: { code: "INR", name: "Indian Rupee", symbol: "₹", exponent: 2, backendSupported: false },
};

export function currencyExponent(currency: string): number {
  return CURRENCY_META[currency.toUpperCase()]?.exponent ?? 2;
}

/**
 * Parses a decimal string like "15.50" into exact integer minor units without floats.
 * Returns null if invalid, negative, or exceeds decimal places for currency.
 */
export function parseMinorUnits(input: string, currency: string): number | null {
  const trimmed = input.trim().replace(/,/g, "");
  if (!trimmed || !/^\d+(\.\d+)?$/.test(trimmed)) {
    return null;
  }
  const exp = currencyExponent(currency);
  const [wholePart, fracPart = ""] = trimmed.split(".");
  if (fracPart.length > exp) {
    return null;
  }
  const scaled = BigInt(wholePart) * 10n ** BigInt(exp) + BigInt(fracPart.padEnd(exp, "0") || "0");
  if (scaled > BigInt(Number.MAX_SAFE_INTEGER)) {
    return null;
  }
  return Number(scaled);
}

/**
 * Formats integer minor units into an exact localized string with symbol.
 */
export function formatMinorUnits(
  amountMinor: number,
  currency: string,
  options?: { signed?: boolean; includeCode?: boolean },
): string {
  const cur = currency.toUpperCase();
  const meta = CURRENCY_META[cur];
  const exp = meta?.exponent ?? 2;
  const safe = Math.trunc(amountMinor);
  const negative = safe < 0;
  const abs = Math.abs(safe);

  const divisor = 10 ** exp;
  const whole = Math.floor(abs / divisor);
  const frac = exp > 0 ? String(abs % divisor).padStart(exp, "0") : "";
  const groupedWhole = whole.toLocaleString("en-US");
  const numeric = exp > 0 ? `${groupedWhole}.${frac}` : groupedWhole;

  const prefixSign = negative ? "-" : options?.signed && safe > 0 ? "+" : "";
  const symbol = meta?.symbol ?? `${cur} `;
  const suffix = options?.includeCode && meta?.symbol.length === 1 ? ` ${cur}` : "";
  return `${prefixSign}${symbol}${numeric}${suffix}`;
}

export function formatPlainDecimal(amountMinor: number, currency: string): string {
  const exp = currencyExponent(currency);
  const safe = Math.trunc(amountMinor);
  const negative = safe < 0;
  const abs = Math.abs(safe);
  const divisor = 10 ** exp;
  const whole = Math.floor(abs / divisor);
  const frac = exp > 0 ? "." + String(abs % divisor).padStart(exp, "0") : "";
  return `${negative ? "-" : ""}${whole}${frac}`;
}
