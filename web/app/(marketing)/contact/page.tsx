"use client";

import { useState } from "react";
import { useForm } from "react-hook-form";
import { zodResolver } from "@hookform/resolvers/zod";
import type { z } from "zod";
import { contactSchema } from "@/lib/validation/schemas";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Input, Label, Textarea } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { CheckCircle2, Mail, ShieldCheck } from "lucide-react";
import { toast } from "sonner";

type ContactValues = z.infer<typeof contactSchema>;

export default function ContactPage() {
  const [submitted, setSubmitted] = useState<ContactValues | null>(null);
  const {
    register,
    handleSubmit,
    setValue,
    watch,
    formState: { errors, isSubmitting },
  } = useForm<ContactValues>({
    resolver: zodResolver(contactSchema),
    defaultValues: { name: "", email: "", company: "", volumeTier: "Technical Integration", message: "" },
  });

  const onSubmit = async (data: ContactValues) => {
    await new Promise((r) => setTimeout(r, 250));
    setSubmitted(data);
    toast.success("Demo inquiry captured — no external CRM email was sent.");
  };

  return (
    <div className="mx-auto grid max-w-6xl gap-10 px-4 py-16 sm:px-6 lg:grid-cols-12 lg:px-8 lg:py-20">
      <div className="space-y-4 lg:col-span-5">
        <Badge variant="cyan" className="font-mono">CONTACT PAYNEST</Badge>
        <h1 className="text-3xl font-semibold tracking-[-0.025em] text-[var(--pn-text)] sm:text-4xl">
          Discuss your ledger, FX, or Kubernetes deployment.
        </h1>
        <p className="text-sm leading-relaxed text-[var(--pn-text-secondary)]">
          Connect with the engineering team regarding Neon database architecture, BFF integration,
          or multi-service deployments.
        </p>
        <div className="space-y-3 pt-4 text-xs text-[var(--pn-text-secondary)]">
          <p className="flex items-center gap-2">
            <Mail className="h-4 w-4 text-[var(--pn-cyan)]" /> architecture@paynest.demo (demo contact)
          </p>
          <p className="flex items-center gap-2">
            <ShieldCheck className="h-4 w-4 text-[var(--pn-success)]" /> Never submit secret keys or live credentials here.
          </p>
        </div>
      </div>

      <Card className="lg:col-span-7">
        <CardContent className="p-6 sm:p-8">
          {submitted ? (
            <div className="space-y-4 py-6 text-center">
              <CheckCircle2 className="mx-auto h-10 w-10 text-[var(--pn-success)]" />
              <h2 className="text-xl font-semibold text-[var(--pn-text)]">Demo Inquiry Recorded</h2>
              <p className="text-sm text-[var(--pn-text-secondary)]">
                Thank you, {submitted.name}. Inquiry recorded in local preview mode ({submitted.volumeTier}).
              </p>
              <Button type="button" variant="secondary" onClick={() => setSubmitted(null)}>
                Send Another Inquiry
              </Button>
            </div>
          ) : (
            <form onSubmit={handleSubmit(onSubmit)} className="space-y-4" noValidate>
              <div className="grid gap-4 sm:grid-cols-2">
                <div className="space-y-1.5">
                  <Label htmlFor="name" requiredMark>Name</Label>
                  <Input id="name" placeholder="Alice Mercer" {...register("name")} />
                  {errors.name && <p className="text-xs text-[var(--pn-danger)]">{errors.name.message}</p>}
                </div>
                <div className="space-y-1.5">
                  <Label htmlFor="email" requiredMark>Work email</Label>
                  <Input id="email" type="email" placeholder="alice@company.example" {...register("email")} />
                  {errors.email && <p className="text-xs text-[var(--pn-danger)]">{errors.email.message}</p>}
                </div>
              </div>
              <div className="grid gap-4 sm:grid-cols-2">
                <div className="space-y-1.5">
                  <Label htmlFor="company" requiredMark>Company</Label>
                  <Input id="company" placeholder="Northstar Treasury" {...register("company")} />
                  {errors.company && <p className="text-xs text-[var(--pn-danger)]">{errors.company.message}</p>}
                </div>
                <div className="space-y-1.5">
                  <Label>Inquiry type</Label>
                  <Select value={watch("volumeTier")} onValueChange={(v) => setValue("volumeTier", v)}>
                    <SelectTrigger aria-label="Inquiry type">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="Technical Integration">Technical Integration</SelectItem>
                      <SelectItem value="Neon & Infrastructure">Neon &amp; Infrastructure</SelectItem>
                      <SelectItem value="Enterprise Operations">Enterprise Operations</SelectItem>
                      <SelectItem value="Security Review">Security Review</SelectItem>
                    </SelectContent>
                  </Select>
                </div>
              </div>
              <div className="space-y-1.5">
                <Label htmlFor="message" requiredMark>Message</Label>
                <Textarea id="message" placeholder="Describe your target wallets, currencies, or API architecture needs..." {...register("message")} />
                {errors.message && <p className="text-xs text-[var(--pn-danger)]">{errors.message.message}</p>}
              </div>
              <div className="flex flex-wrap items-center justify-between gap-2 pt-2">
                <Badge variant="warning" className="font-mono text-[10px]">DEMO PREVIEW FORM</Badge>
                <Button type="submit" disabled={isSubmitting}>
                  {isSubmitting ? "Sending…" : "Submit Inquiry"}
                </Button>
              </div>
            </form>
          )}
        </CardContent>
      </Card>
    </div>
  );
}
