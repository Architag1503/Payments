import { z } from "zod";
import { BACKEND_CURRENCIES, DISPLAY_CURRENCIES, parseMinorUnits } from "@/lib/formatters/money";

export const loginSchema = z.object({
  email: z.string().trim().email("Enter a valid work email address"),
  password: z.string().min(8, "Password must be at least 8 characters"),
});

export const signupSchema = z
  .object({
    name: z.string().trim().min(2, "Full name is required").max(80),
    email: z.string().trim().email("Enter a valid work email address"),
    password: z
      .string()
      .min(12, "Use at least 12 characters for Paynest security")
      .max(128, "Password is too long"),
    confirmPassword: z.string(),
    acceptTerms: z.boolean().refine((v) => v === true, "Accept the Paynest Terms of Service"),
  })
  .refine((d) => d.password === d.confirmPassword, {
    path: ["confirmPassword"],
    message: "Passwords do not match",
  });

export const depositSchema = z.object({
  walletId: z.string().uuid("Select a valid wallet"),
  currency: z.enum(DISPLAY_CURRENCIES as unknown as [string, ...string[]]),
  amountDecimal: z.string().trim().min(1, "Enter deposit amount"),
  reference: z.string().trim().max(80).optional(),
}).superRefine((data, ctx) => {
  const minor = parseMinorUnits(data.amountDecimal, data.currency);
  if (minor === null || minor <= 0) {
    ctx.addIssue({
      code: z.ZodIssueCode.custom,
      path: ["amountDecimal"],
      message: "Enter a positive amount with valid currency precision",
    });
  } else if (minor > 100_000_000) {
    ctx.addIssue({
      code: z.ZodIssueCode.custom,
      path: ["amountDecimal"],
      message: "Maximum single deposit is 100,000,000 minor units",
    });
  }
});

export const transferSchema = z
  .object({
    fromWalletId: z.string().min(1, "Select source wallet"),
    toWalletId: z.string().min(1, "Enter or select destination wallet"),
    currency: z.enum(DISPLAY_CURRENCIES as unknown as [string, ...string[]]),
    amountDecimal: z.string().trim().min(1, "Enter transfer amount"),
    reference: z.string().trim().max(120).optional(),
  })
  .refine((d) => d.fromWalletId !== d.toWalletId, {
    path: ["toWalletId"],
    message: "Destination wallet must differ from source wallet",
  })
  .superRefine((data, ctx) => {
    const minor = parseMinorUnits(data.amountDecimal, data.currency);
    if (minor === null || minor <= 0) {
      ctx.addIssue({
        code: z.ZodIssueCode.custom,
        path: ["amountDecimal"],
        message: "Enter a valid positive amount",
      });
    } else if (minor > 100_000_000) {
      ctx.addIssue({
        code: z.ZodIssueCode.custom,
        path: ["amountDecimal"],
        message: "Exceeds 100,000,000 minor-unit single transfer cap",
      });
    }
  });

export const fxQuoteSchema = z
  .object({
    from: z.string().min(3),
    to: z.string().min(3),
    side: z.enum(["sell", "buy"]),
    amountDecimal: z.string().trim().min(1, "Enter conversion amount"),
  })
  .refine((d) => d.from !== d.to, {
    path: ["to"],
    message: "Target currency must differ from source currency",
  })
  .superRefine((data, ctx) => {
    const minor = parseMinorUnits(data.amountDecimal, data.side === "sell" ? data.from : data.to);
    if (minor === null || minor <= 0) {
      ctx.addIssue({
        code: z.ZodIssueCode.custom,
        path: ["amountDecimal"],
        message: "Enter a positive amount in valid minor units",
      });
    }
  });

export const webhookEndpointSchema = z.object({
  url: z
    .string()
    .trim()
    .url("Must be a valid http:// or https:// endpoint URL")
    .refine((u) => u.startsWith("https://") || u.startsWith("http://"), "Use HTTP(S) URL"),
  event_types: z
    .array(z.enum(["transfer.completed.v1", "transfer.failed.v1", "transfer.review_required.v1"]))
    .min(1, "Select at least one event type"),
});

export const contactSchema = z.object({
  name: z.string().trim().min(2, "Name is required"),
  email: z.string().trim().email("Enter a valid email"),
  company: z.string().trim().min(2, "Company name is required"),
  volumeTier: z.string().min(1),
  message: z.string().trim().min(15, "Provide a brief summary of your payment architecture needs"),
});

export { BACKEND_CURRENCIES };
