"use client";

import Link from "next/link";
import { use, useState } from "react";
import { SEED_PAYMENT_LINKS } from "@/mocks";
import { PaynestLogo } from "@/components/PaynestLogo";
import { CurrencyAmount } from "@/components/dashboard/CurrencyAmount";
import { DemoModeBadge } from "@/components/dashboard/DemoModeBadge";
import { PaymentResult } from "@/components/dashboard/StateCards";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Input, Label } from "@/components/ui/input";
import { ArrowLeft, CreditCard, Landmark, Loader2, Lock, ShieldCheck } from "lucide-react";

export default function StandaloneCheckoutPage({ params }: { params: Promise<{ id: string }> }) {
  const { id } = use(params);
  const link = SEED_PAYMENT_LINKS.find((l) => l.id === id) ?? SEED_PAYMENT_LINKS[0];

  const [customerEmail, setCustomerEmail] = useState("payer@acme.example");
  const [customerName, setCustomerName] = useState("Jordan Lee");
  const [method, setMethod] = useState<"wallet" | "bank" | "card">("wallet");
  const [status, setStatus] = useState<"form" | "processing" | "success" | "failed">("form");

  const runDemoCheckout = (target: "success" | "failed") => {
    setStatus("processing");
    setTimeout(() => setStatus(target), 350);
  };

  return (
    <div className="min-h-screen bg-[var(--pn-bg)] text-[var(--pn-text)] paynest-arch-grid">
      <div className="mx-auto max-w-4xl px-4 py-8 sm:px-6 lg:py-12">
        {/* Clean minimal merchant bar — zero dashboard sidebar noise */}
        <header className="mb-8 flex flex-wrap items-center justify-between gap-3 border-b border-[var(--pn-border)] pb-5">
          <div className="flex items-center gap-3">
            <PaynestLogo size="sm" />
            <span className="h-4 w-px bg-[var(--pn-border-strong)]" aria-hidden="true" />
            <span className="text-xs font-medium text-[var(--pn-text-secondary)]">
              Paynest Merchant Demo
            </span>
            <DemoModeBadge label="CHECKOUT PREVIEW MODE" forceDemo />
          </div>
          <Button asChild size="sm" variant="ghost">
            <Link href="/dashboard/payment-links">
              <ArrowLeft className="h-3.5 w-3.5" /> Exit Checkout
            </Link>
          </Button>
        </header>

        {status === "processing" ? (
          <Card className="mx-auto max-w-lg py-16 text-center">
            <CardContent className="space-y-3">
              <Loader2 className="mx-auto h-9 w-9 animate-spin text-[var(--pn-cyan)]" />
              <p className="text-base font-semibold text-[var(--pn-text)]">Validating Checkout State…</p>
              <p className="text-xs text-[var(--pn-text-secondary)]">Preview simulation — no payment processor is invoked.</p>
            </CardContent>
          </Card>
        ) : status === "form" ? (
          <div className="grid gap-6 md:grid-cols-12">
            {/* Order Summary */}
            <Card className="md:col-span-5 bg-[var(--pn-bg-secondary)]">
              <CardHeader className="border-b border-[var(--pn-border-subtle)]">
                <div className="flex items-center justify-between">
                  <CardTitle>Order Summary</CardTitle>
                  <Badge variant="outline" className="font-mono text-[10px]">{id}</Badge>
                </div>
              </CardHeader>
              <CardContent className="space-y-4 pt-4 text-xs">
                <div>
                  <p className="text-[var(--pn-text-muted)]">Invoice / Purpose</p>
                  <p className="mt-0.5 text-sm font-semibold text-[var(--pn-text)]">{link.title}</p>
                </div>
                <div>
                  <p className="text-[var(--pn-text-muted)]">Customer Organization</p>
                  <p className="mt-0.5 text-[var(--pn-text-secondary)]">{link.customer}</p>
                </div>
                <div className="border-t border-[var(--pn-border)] pt-4">
                  <p className="text-[var(--pn-text-muted)]">Total Due</p>
                  <p className="mt-1 tabular-money text-3xl font-semibold tracking-tight text-[var(--pn-text)]">
                    <CurrencyAmount amountMinor={link.amountMinor} currency={link.currency} includeCode />
                  </p>
                </div>
                <div className="flex items-start gap-2 rounded-lg border border-[rgba(245,185,66,0.3)] bg-[rgba(245,185,66,0.08)] p-3 text-[11px] leading-relaxed text-[#F8CB6E]">
                  <Lock className="mt-0.5 h-3.5 w-3.5 shrink-0" />
                  <span>Preview Mode: No external card gateway is connected; state buttons demonstrate checkout UX transitions only.</span>
                </div>
              </CardContent>
            </Card>

            {/* Payment Details */}
            <Card className="md:col-span-7">
              <CardHeader className="border-b border-[var(--pn-border-subtle)]">
                <CardTitle>Customer &amp; Settlement Method</CardTitle>
              </CardHeader>
              <CardContent className="space-y-4 pt-4">
                <div className="grid gap-3 sm:grid-cols-2">
                  <div className="space-y-1.5">
                    <Label htmlFor="chk-name">Payer Name</Label>
                    <Input id="chk-name" value={customerName} onChange={(e) => setCustomerName(e.target.value)} />
                  </div>
                  <div className="space-y-1.5">
                    <Label htmlFor="chk-email">Receipt Email</Label>
                    <Input id="chk-email" type="email" value={customerEmail} onChange={(e) => setCustomerEmail(e.target.value)} />
                  </div>
                </div>

                <div className="space-y-2">
                  <Label>Settlement Rail (Preview)</Label>
                  <div className="grid gap-2.5 sm:grid-cols-3">
                    {[
                      { key: "wallet", label: "Paynest Wallet", icon: ShieldCheck },
                      { key: "bank", label: "Bank Transfer", icon: Landmark },
                      { key: "card", label: "Card Preview", icon: CreditCard },
                    ].map((m) => (
                      <button
                        key={m.key}
                        type="button"
                        onClick={() => setMethod(m.key as "wallet" | "bank" | "card")}
                        className={`flex flex-col items-center gap-1.5 rounded-xl border p-3.5 text-xs transition-colors cursor-pointer ${
                          method === m.key
                            ? "border-[var(--pn-cyan)] bg-[var(--pn-surface-elevated)] text-[var(--pn-text)]"
                            : "border-[var(--pn-border)] bg-[var(--pn-bg-secondary)] text-[var(--pn-text-secondary)] hover:border-[var(--pn-border-strong)]"
                        }`}
                      >
                        <m.icon className="h-4 w-4 text-[var(--pn-cyan)]" />
                        <span>{m.label}</span>
                      </button>
                    ))}
                  </div>
                </div>

                <div className="flex flex-wrap gap-2.5 border-t border-[var(--pn-border)] pt-4">
                  <Button type="button" className="flex-1" onClick={() => runDemoCheckout("success")}>
                    Simulate Successful State
                  </Button>
                  <Button type="button" variant="destructive" onClick={() => runDemoCheckout("failed")}>
                    Simulate Declined State
                  </Button>
                </div>
              </CardContent>
            </Card>
          </div>
        ) : status === "success" ? (
          <PaymentResult
            status="success"
            title="Demo Checkout State Completed"
            subtitle={`Simulated receipt for ${customerName} (${customerEmail}) via ${method}.`}
            reference={`Link ID: ${id}`}
            demoNotice="Demo preview completed — no real payment transaction was processed."
            actions={
              <>
                <Button type="button" onClick={() => setStatus("form")}>Reset Checkout</Button>
                <Button asChild variant="secondary">
                  <Link href="/dashboard/payment-links">Return to Links</Link>
                </Button>
              </>
            }
          />
        ) : (
          <PaymentResult
            status="failed"
            title="Demo Checkout Declined"
            subtitle="Simulated settlement failure state for error UI verification."
            reference={`Link ID: ${id}`}
            actions={<Button type="button" onClick={() => setStatus("form")}>Try Again</Button>}
          />
        )}
      </div>
    </div>
  );
}
