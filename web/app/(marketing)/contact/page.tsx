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
    defaultValues: { name: "", email: "", company: "", volumeTier: "<$1M/mo", message: "" },
  });

  const onSubmit = async (data: ContactValues) => {
    await new Promise((r) => setTimeout(r, 350));
    setSubmitted(data);
    toast.success("Demo inquiry captured — no external CRM email was sent.");
  };

  return (
    <div className="mx-auto grid max-w-6xl gap-10 px-4 py-16 sm:px-6 lg:grid-cols-12 lg:px-8">
      <div className="space-y-4 lg:col-span-5">
        <Badge variant="cyan">CONTACT ARCHITECTURE TEAM</Badge>
        <h1 className="text-3xl font-semibold tracking-tight text-[#F5F7FF] sm:text-4xl">
          Discuss your ledger, FX, or Kubernetes deployment.
        </h1>
        <p className="text-sm leading-relaxed text-[#9AA8C4]">
          Reach out for technical architecture reviews, Neon database provisioning guidance, or integration testing.
        </p>
        <div className="space-y-3 pt-4 text-xs text-[#C2CCE0]">
          <p className="flex items-center gap-2">
            <Mail className="h-4 w-4 text-[#43D9F5]" /> architecture@paynest.demo (demo contact)
          </p>
          <p className="flex items-center gap-2">
            <ShieldCheck className="h-4 w-4 text-[#35D6A0]" /> No customer data or credentials are required here.
          </p>
        </div>
      </div>

      <Card className="lg:col-span-7">
        <CardContent className="p-6 sm:p-8">
          {submitted ? (
            <div className="space-y-4 py-6 text-center">
              <CheckCircle2 className="mx-auto h-10 w-10 text-[#35D6A0]" />
              <h2 className="text-xl font-semibold text-[#F5F7FF]">Demo Inquiry Recorded</h2>
              <p className="text-sm text-[#9AA8C4]">
                Thank you, {submitted.name}. This contact form operates in local preview mode.
              </p>
              <Button type="button" variant="secondary" onClick={() => setSubmitted(null)}>
                Send Another Inquiry
              </Button>
            </div>
          ) : (
            <form onSubmit={handleSubmit(onSubmit)} className="space-y-4">
              <div className="grid gap-4 sm:grid-cols-2">
                <div className="space-y-1.5">
                  <Label htmlFor="name">Full Name</Label>
                  <Input id="name" placeholder="Alice Mercer" {...register("name")} />
                  {errors.name && <p className="text-xs text-[#F16D83]">{errors.name.message}</p>}
                </div>
                <div className="space-y-1.5">
                  <Label htmlFor="email">Work Email</Label>
                  <Input id="email" type="email" placeholder="alice@company.example" {...register("email")} />
                  {errors.email && <p className="text-xs text-[#F16D83]">{errors.email.message}</p>}
                </div>
              </div>
              <div className="grid gap-4 sm:grid-cols-2">
                <div className="space-y-1.5">
                  <Label htmlFor="company">Company</Label>
                  <Input id="company" placeholder="Northstar Treasury" {...register("company")} />
                  {errors.company && <p className="text-xs text-[#F16D83]">{errors.company.message}</p>}
                </div>
                <div className="space-y-1.5">
                  <Label>Monthly Transfer Volume</Label>
                  <Select value={watch("volumeTier")} onValueChange={(v) => setValue("volumeTier", v)}>
                    <SelectTrigger>
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="<$1M/mo">Under $1M / month</SelectItem>
                      <SelectItem value="$1M-$10M/mo">$1M – $10M / month</SelectItem>
                      <SelectItem value="$10M+/mo">$10M+ / month</SelectItem>
                    </SelectContent>
                  </Select>
                </div>
              </div>
              <div className="space-y-1.5">
                <Label htmlFor="message">Architecture Notes</Label>
                <Textarea id="message" placeholder="Tell us about your wallets, FX pairs, or webhook volume..." {...register("message")} />
                {errors.message && <p className="text-xs text-[#F16D83]">{errors.message.message}</p>}
              </div>
              <div className="flex items-center justify-between pt-2">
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
