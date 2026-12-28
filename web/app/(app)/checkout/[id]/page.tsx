"use client";

import Link from "next/link";
import { use, useState } from "react";
import { SEED_PAYMENT_LINKS } from "@/mocks";
import { PaynestLogo } from "@/components/PaynestLogo";
import { CurrencyAmount } from "@/components/dashboard/CurrencyAmount";
import { DemoModeBadge } from "@/components/dashboard/DemoModeBadge";
import { PaymentResult } from "@/components/dashboard/StateCards";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Input, Label } from "@/components/ui/input";
import { ArrowLeft, CreditCard, Landmark, ShieldCheck } from "lucide-react";

export default function HostedCheckoutPage({ params }: { params: Promise<{ id: string }> }) {
  const { id } = use(params);
  const link = SEED_PAYMENT_LINKS.find((l) => l.id === id) ?? SEED_PAYMENT_LINKS[0];

  const [customerEmail, setCustomerEmail] = useState("payer@acme.example");
  const [method, setMethod] = useState<"wallet" | "bank" | "card">("wallet");
  const [status, setStatus] = useState<"form" | "success" | "failed">("form");

  return (
    <div className="mx-auto max-w-4xl space-y-6 py-4">
      <div className="flex flex-wrap items-center justify-between gap-3 border-b border-slate-400/15 pb-4">
        <div className="flex items-center gap-3">
          <PaynestLogo size="sm" />
          <DemoModeBadge label="HOSTED CHECKOUT DEMO MODE" forceDemo />
        </div>
        <Button asChild size="sm" variant="ghost">
          <Link href="/payment-links"><ArrowLeft className="h-3.5 w-3.5" /> Back to Payment Links</Link>
        </Button>
      </div>

      {status === "form" ? (
        <div className="grid gap-6 md:grid-cols-12">
          <Card className="md:col-span-5 bg-gradient-to-b from-[#131E3A] to-[#0C1224]">
            <CardHeader>
              <CardTitle>Order Summary</CardTitle>
            </CardHeader>
            <CardContent className="space-y-4 text-xs">
              <div>
                <p className="text-[#9AA8C4]">Link ID</p>
                <p className="font-mono text-[#43D9F5]">{id}</p>
              </div>
              <div>
                <p className="text-[#9AA8C4]">Description</p>
                <p className="text-sm font-semibold text-[#F5F7FF]">{link.title}</p>
              </div>
              <div className="border-t border-slate-400/15 pt-4">
                <p className="text-[#9AA8C4]">Total Due</p>
                <p className="mt-1 text-3xl font-semibold text-[#F5F7FF]">
                  <CurrencyAmount amountMinor={link.amountMinor} currency={link.currency} includeCode />
                </p>
              </div>
              <p className="rounded-xl border border-[#F5B95B]/30 bg-[#F5B95B]/10 p-3 text-[11px] text-[#F8CD84]">
                Preview Only: No external payment gateway or card processor is connected. Submitting simulates a checkout state transition.
              </p>
            </CardContent>
          </Card>

          <Card className="md:col-span-7">
            <CardHeader>
              <CardTitle>Payer Details &amp; Settlement Method</CardTitle>
            </CardHeader>
            <CardContent className="space-y-4">
              <div className="space-y-1.5">
                <Label htmlFor="chk-email">Customer Email (for receipt)</Label>
                <Input id="chk-email" type="email" value={customerEmail} onChange={(e) => setCustomerEmail(e.target.value)} />
              </div>

              <div className="space-y-2">
                <Label>Select Settlement Rail (Preview)</Label>
                <div className="grid gap-2.5 sm:grid-cols-3">
                  {[
                    { key: "wallet", label: "Paynest Wallet", icon: ShieldCheck },
                    { key: "bank", label: "Bank Transfer", icon: Landmark },
                    { key: "card", label: "Demo Card Rail", icon: CreditCard },
                  ].map((m) => (
                    <button
                      key={m.key}
                      type="button"
                      onClick={() => setMethod(m.key as "wallet" | "bank" | "card")}
                      className={`flex flex-col items-center gap-1.5 rounded-xl border p-3 text-xs cursor-pointer ${
                        method === m.key
                          ? "border-[#43D9F5] bg-[#17223B] text-[#F5F7FF]"
                          : "border-slate-400/15 bg-[#0C1224] text-[#9AA8C4]"
                      }`}
                    >
                      <m.icon className="h-4 w-4 text-[#43D9F5]" />
                      <span>{m.label}</span>
                    </button>
                  ))}
                </div>
              </div>

              <div className="flex flex-wrap gap-2.5 pt-2">
                <Button type="button" className="flex-1" onClick={() => setStatus("success")}>
                  Simulate Paid Checkout
                </Button>
                <Button type="button" variant="destructive" onClick={() => setStatus("failed")}>
                  Simulate Failure
                </Button>
              </div>
            </CardContent>
          </Card>
        </div>
      ) : status === "success" ? (
        <PaymentResult
          status="success"
          title="Demo Checkout Receipt Issued"
          subtitle={`Simulated receipt for ${customerEmail} via ${method} rail.`}
          reference={`Receipt #${id.toUpperCase()}-DEMO`}
          demoNotice="Demo checkout completed — no real external payment processor or ledger balance was charged."
          actions={<Button type="button" onClick={() => setStatus("form")}>Reset Checkout Preview</Button>}
        />
      ) : (
        <PaymentResult
          status="failed"
          title="Simulated Payment Declined"
          subtitle="Demonstrates graceful failure and retry recovery UX in Paynest Checkout."
          actions={<Button type="button" onClick={() => setStatus("form")}>Try Again</Button>}
        />
      )}
    </div>
  );
}
