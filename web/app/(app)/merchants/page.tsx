"use client";

import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { assetRepository, reportRepository } from "@/lib/repositories";
import { PageHeader } from "@/components/dashboard/PageHeader";
import { CurrencyAmount } from "@/components/dashboard/CurrencyAmount";
import { StatusBadge } from "@/components/dashboard/StatusBadge";
import { FeatureComingSoon } from "@/components/dashboard/StateCards";
import { PageFade } from "@/components/motion/MotionPrimitives";
import { Badge } from "@/components/ui/badge";
import { Card, CardContent } from "@/components/ui/card";
import { FileUp } from "lucide-react";
import { toast } from "sonner";

export default function MerchantsPage() {
  const qc = useQueryClient();
  const merchantsQ = useQuery({ queryKey: ["merchants"], queryFn: () => reportRepository.listMerchants() });
  const [uploadingId, setUploadingId] = useState<string | null>(null);

  const uploadKyb = async (merchantId: string, e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    if (!file) return;
    setUploadingId(merchantId);
    try {
      await assetRepository.uploadAsset({ category: "merchant-documents", resourceId: merchantId, file });
      await qc.invalidateQueries({ queryKey: ["assets"] });
      toast.success(`Stored KYB file under merchant-documents/${merchantId}/`);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "KYB upload failed");
    } finally {
      setUploadingId(null);
      e.target.value = "";
    }
  };

  return (
    <PageFade>
      <PageHeader
        title="Merchant Accounts & KYB"
        description="View onboarded merchants and store KYB compliance documents in Neon private object storage (`merchant-documents/`)."
        breadcrumbs={[{ label: "Paynest", href: "/dashboard" }, { label: "Merchants" }]}
      />

      <FeatureComingSoon
        moduleName="Merchant Profiles API"
        backendStatus="KYB Vault Ready / Directory Demo"
        notes="Merchant compliance documents upload directly to `/v1/assets` (`merchant-documents/{merchant_id}/`), while merchant directory rows use deterministic seed records."
      />

      <div className="grid gap-4">
        {(merchantsQ.data ?? []).map((m) => (
          <Card key={m.id}>
            <CardContent className="flex flex-col justify-between gap-4 p-5 sm:flex-row sm:items-center">
              <div className="space-y-1">
                <div className="flex flex-wrap items-center gap-2">
                  <h3 className="text-base font-semibold text-[#F5F7FF]">{m.name}</h3>
                  <StatusBadge status={m.kybStatus} />
                  <Badge variant="outline" className="font-mono">{m.country}</Badge>
                </div>
                <p className="text-xs text-[#9AA8C4]">
                  Default currency {m.defaultCurrency} • Monthly volume:{" "}
                  <CurrencyAmount amountMinor={m.monthlyVolumeMinor} currency={m.defaultCurrency} includeCode />
                </p>
              </div>
              <label className="inline-flex cursor-pointer items-center gap-1.5 rounded-xl border border-slate-400/20 bg-[#17223B] px-3 py-2 text-xs font-medium text-[#E2E8F8] hover:border-[#4F8CFF]">
                <FileUp className="h-3.5 w-3.5 text-[#43D9F5]" />
                <span>{uploadingId === m.id ? "Uploading…" : "Upload KYB Doc"}</span>
                <input type="file" className="hidden" onChange={(e) => uploadKyb(m.id, e)} disabled={uploadingId === m.id} />
              </label>
            </CardContent>
          </Card>
        ))}
      </div>
    </PageFade>
  );
}
