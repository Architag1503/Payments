"use client";

import Link from "next/link";
import { useState } from "react";
import { SEED_PAYMENT_LINKS, type SeedPaymentLink } from "@/mocks";
import { parseMinorUnits } from "@/lib/formatters/money";
import { DISPLAY_CURRENCIES } from "@/lib/formatters/money";
import { PageHeader } from "@/components/dashboard/PageHeader";
import { CurrencyAmount } from "@/components/dashboard/CurrencyAmount";
import { StatusBadge } from "@/components/dashboard/StatusBadge";
import { CopyButton } from "@/components/dashboard/ActionButtons";
import { FeatureComingSoon } from "@/components/dashboard/StateCards";
import { AmountInput, CurrencySelector } from "@/components/forms/FinancialInputs";
import { PageFade } from "@/components/motion/MotionPrimitives";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input, Label } from "@/components/ui/input";
import { ExternalLink, Plus, XCircle } from "lucide-react";
import { toast } from "sonner";

export default function PaymentLinksPage() {
  const [links, setLinks] = useState<SeedPaymentLink[]>(SEED_PAYMENT_LINKS);
  const [open, setOpen] = useState(false);
  const [title, setTitle] = useState("Q1 Platform Invoice");
  const [customer, setCustomer] = useState("Acme Enterprises");
  const [currency, setCurrency] = useState("USD");
  const [amountDecimal, setAmountDecimal] = useState("450.00");

  const createLink = () => {
    const minor = parseMinorUnits(amountDecimal, currency);
    if (!minor || minor <= 0 || !title.trim()) {
      toast.error("Provide a valid title and positive amount");
      return;
    }
    const created: SeedPaymentLink = {
      id: `lnk-${Date.now().toString().slice(-4)}`,
      title: title.trim(),
      customer: customer.trim() || "Walk-in Customer",
      amountMinor: minor,
      currency,
      status: "active",
      expires_at: new Date(Date.now() + 7 * 86400_000).toISOString(),
      created_at: new Date().toISOString(),
    };
    setLinks((prev) => [created, ...prev]);
    setOpen(false);
    toast.success("Demo payment link created");
  };

  return (
    <PageFade>
      <PageHeader
        title="Payment Links"
        description="Generate shareable Paynest hosted checkout links with expiration and live status tracking."
        breadcrumbs={[{ label: "Paynest", href: "/dashboard" }, { label: "Payment Links" }]}
        badgeLabel="DEMO PREVIEW MODULE"
        forceDemo
        actions={
          <Button type="button" size="sm" onClick={() => setOpen(true)}>
            <Plus className="h-4 w-4" /> Create Payment Link
          </Button>
        }
      />

      <FeatureComingSoon
        moduleName="Hosted Payment Links & External Card Checkout"
        backendStatus="Preview UI — Backend Pending"
        notes="Paynest Checkout simulates customer payment flows cleanly in demo mode. No external card processor credentials or real money settlements occur."
      />

      <div className="grid gap-4">
        {links.map((lnk) => {
          const path = `/checkout/${lnk.id}`;
          return (
            <Card key={lnk.id}>
              <CardContent className="flex flex-col justify-between gap-4 p-5 sm:flex-row sm:items-center">
                <div className="space-y-1">
                  <div className="flex flex-wrap items-center gap-2">
                    <h3 className="text-base font-semibold text-[#F5F7FF]">{lnk.title}</h3>
                    <StatusBadge status={lnk.status} />
                  </div>
                  <p className="text-xs text-[#9AA8C4]">
                    Customer: {lnk.customer} • Expires {new Date(lnk.expires_at).toLocaleDateString()}
                  </p>
                  <p className="font-mono text-[11px] text-[#43D9F5]">{path}</p>
                </div>

                <div className="flex flex-wrap items-center gap-2.5">
                  <CurrencyAmount amountMinor={lnk.amountMinor} currency={lnk.currency} includeCode className="mr-2 text-base font-semibold" />
                  <CopyButton value={typeof window !== "undefined" ? `${window.location.origin}${path}` : path} label="Copy Link" />
                  <Button asChild size="sm" variant="secondary">
                    <Link href={path}>
                      Open Checkout <ExternalLink className="h-3.5 w-3.5" />
                    </Link>
                  </Button>
                  {lnk.status === "active" && (
                    <Button
                      type="button"
                      size="sm"
                      variant="ghost"
                      onClick={() => {
                        setLinks((prev) => prev.map((x) => (x.id === lnk.id ? { ...x, status: "canceled" } : x)));
                        toast.info("Demo link canceled");
                      }}
                    >
                      <XCircle className="h-3.5 w-3.5 text-[#F16D83]" /> Cancel
                    </Button>
                  )}
                </div>
              </CardContent>
            </Card>
          );
        })}
      </div>

      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>Create Demo Payment Link</DialogTitle>
            <DialogDescription>Builds a shareable hosted preview under `/checkout/[id]`</DialogDescription>
          </DialogHeader>
          <div className="space-y-4">
            <div className="space-y-1.5">
              <Label htmlFor="lnk-title">Payment Title</Label>
              <Input id="lnk-title" value={title} onChange={(e) => setTitle(e.target.value)} />
            </div>
            <div className="space-y-1.5">
              <Label htmlFor="lnk-cust">Customer Name</Label>
              <Input id="lnk-cust" value={customer} onChange={(e) => setCustomer(e.target.value)} />
            </div>
            <div className="grid grid-cols-2 gap-3">
              <div className="space-y-1.5">
                <Label>Currency</Label>
                <CurrencySelector value={currency} onValueChange={setCurrency} currencies={[...DISPLAY_CURRENCIES]} />
              </div>
              <div className="space-y-1.5">
                <Label>Amount</Label>
                <AmountInput value={amountDecimal} onChange={setAmountDecimal} currency={currency} />
              </div>
            </div>
            <div className="flex justify-end gap-2">
              <Button type="button" variant="ghost" onClick={() => setOpen(false)}>Cancel</Button>
              <Button type="button" onClick={createLink}>Create Link</Button>
            </div>
          </div>
        </DialogContent>
      </Dialog>
    </PageFade>
  );
}
