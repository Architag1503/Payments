import { describe, expect, it } from "vitest";
import {
  depositSchema,
  fxQuoteSchema,
  loginSchema,
  signupSchema,
  transferSchema,
  webhookEndpointSchema,
} from "@/lib/validation/schemas";

describe("Paynest Zod validation schemas", () => {
  it("validates login credentials", () => {
    expect(loginSchema.safeParse({ email: "ops@paynest.io", password: "password123" }).success).toBe(true);
    expect(loginSchema.safeParse({ email: "not-an-email", password: "password123" }).success).toBe(false);
    expect(loginSchema.safeParse({ email: "ops@paynest.io", password: "short" }).success).toBe(false);
  });

  it("enforces 12+ character password, matching confirmation, and terms acceptance on signup", () => {
    const valid = signupSchema.safeParse({
      name: "Aditi Sharma",
      email: "aditi@paynest.io",
      password: "CorrectHorseBattery99",
      confirmPassword: "CorrectHorseBattery99",
      acceptTerms: true,
    });
    expect(valid.success).toBe(true);

    expect(
      signupSchema.safeParse({
        name: "Aditi",
        email: "aditi@paynest.io",
        password: "short",
        confirmPassword: "short",
        acceptTerms: true,
      }).success,
    ).toBe(false);

    expect(
      signupSchema.safeParse({
        name: "Aditi",
        email: "aditi@paynest.io",
        password: "CorrectHorseBattery99",
        confirmPassword: "DifferentPassword99",
        acceptTerms: true,
      }).success,
    ).toBe(false);
  });

  it("validates wallet deposits against UUID, precision, and minor-unit cap", () => {
    const validWalletId = "0195f100-0001-7000-8000-000000000001";
    expect(
      depositSchema.safeParse({
        walletId: validWalletId,
        currency: "USD",
        amountDecimal: "250.50",
      }).success,
    ).toBe(true);

    expect(
      depositSchema.safeParse({
        walletId: "invalid-id",
        currency: "USD",
        amountDecimal: "100.00",
      }).success,
    ).toBe(false);

    expect(
      depositSchema.safeParse({
        walletId: validWalletId,
        currency: "JPY",
        amountDecimal: "10.50",
      }).success,
    ).toBe(false);

    expect(
      depositSchema.safeParse({
        walletId: validWalletId,
        currency: "USD",
        amountDecimal: "2000000.00",
      }).success,
    ).toBe(false);
  });

  it("rejects self-transfers and validates transfer amounts", () => {
    expect(
      transferSchema.safeParse({
        fromWalletId: "wal-1",
        toWalletId: "wal-1",
        currency: "USD",
        amountDecimal: "10.00",
      }).success,
    ).toBe(false);

    expect(
      transferSchema.safeParse({
        fromWalletId: "wal-1",
        toWalletId: "wal-2",
        currency: "KWD",
        amountDecimal: "12.500",
      }).success,
    ).toBe(true);
  });

  it("validates FX quotes using sell or buy currency precision", () => {
    expect(
      fxQuoteSchema.safeParse({
        from: "USD",
        to: "USD",
        side: "sell",
        amountDecimal: "100.00",
      }).success,
    ).toBe(false);

    expect(
      fxQuoteSchema.safeParse({
        from: "JPY",
        to: "USD",
        side: "sell",
        amountDecimal: "100.5",
      }).success,
    ).toBe(false);

    expect(
      fxQuoteSchema.safeParse({
        from: "USD",
        to: "KWD",
        side: "buy",
        amountDecimal: "50.250",
      }).success,
    ).toBe(true);
  });

  it("validates signed webhook endpoint schemas", () => {
    expect(
      webhookEndpointSchema.safeParse({
        url: "https://hooks.merchant.dev/paynest",
        event_types: ["transfer.completed.v1"],
      }).success,
    ).toBe(true);

    expect(
      webhookEndpointSchema.safeParse({
        url: "ftp://invalid.host",
        event_types: [],
      }).success,
    ).toBe(false);
  });
});
