import { describe, expect, it } from "vitest";
import {
  BACKEND_CURRENCIES,
  DISPLAY_CURRENCIES,
  currencyExponent,
  formatMinorUnits,
  formatPlainDecimal,
  parseMinorUnits,
} from "@/lib/formatters/money";

describe("integer minor-unit currency utilities", () => {
  it("matches backend currency lists and decimal exponents", () => {
    expect(BACKEND_CURRENCIES).toEqual(["USD", "EUR", "GBP", "JPY", "KWD"]);
    expect(DISPLAY_CURRENCIES).toEqual(["USD", "INR", "EUR", "GBP", "JPY", "KWD"]);
    expect(currencyExponent("USD")).toBe(2);
    expect(currencyExponent("INR")).toBe(2);
    expect(currencyExponent("JPY")).toBe(0);
    expect(currencyExponent("KWD")).toBe(3);
  });

  it("parses exact decimal strings into integer minor units without floating-point drift", () => {
    expect(parseMinorUnits("15.50", "USD")).toBe(1550);
    expect(parseMinorUnits("1,250.99", "USD")).toBe(125099);
    expect(parseMinorUnits("19.99", "USD")).toBe(1999);
    expect(parseMinorUnits("0.01", "USD")).toBe(1);
    expect(parseMinorUnits("1000", "JPY")).toBe(1000);
    expect(parseMinorUnits("1.234", "KWD")).toBe(1234);
    expect(parseMinorUnits("1.2", "KWD")).toBe(1200);
  });

  it("rejects invalid precision, negatives, and malformed numbers", () => {
    expect(parseMinorUnits("", "USD")).toBeNull();
    expect(parseMinorUnits("-10.00", "USD")).toBeNull();
    expect(parseMinorUnits("10.123", "USD")).toBeNull();
    expect(parseMinorUnits("10.5", "JPY")).toBeNull();
    expect(parseMinorUnits("1.2345", "KWD")).toBeNull();
    expect(parseMinorUnits("abc", "USD")).toBeNull();
  });

  it("formats minor units accurately with currency symbols and optional signs", () => {
    expect(formatMinorUnits(123456, "USD")).toBe("$1,234.56");
    expect(formatMinorUnits(-500, "USD")).toBe("-$5.00");
    expect(formatMinorUnits(500, "USD", { signed: true, includeCode: true })).toBe("+$5.00 USD");
    expect(formatMinorUnits(125000, "INR")).toBe("₹1,250.00");
    expect(formatMinorUnits(1000, "JPY")).toBe("¥1,000");
    expect(formatMinorUnits(1500, "KWD")).toBe("KWD 1.500");
  });

  it("formats plain decimal strings cleanly for form inputs and CSV exports", () => {
    expect(formatPlainDecimal(1550, "USD")).toBe("15.50");
    expect(formatPlainDecimal(1500, "KWD")).toBe("1.500");
    expect(formatPlainDecimal(1500, "JPY")).toBe("1500");
    expect(formatPlainDecimal(-205, "EUR")).toBe("-2.05");
  });
});
