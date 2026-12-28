"use client";

import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { SEED_DISPUTES } from "@/mocks";
import { assetRepository } from "@/lib/repositories";
import { PageHeader } from "@/components/dashboard/PageHeader";
import { CurrencyAmount } from "@/components/dashboard/CurrencyAmount";
import { StatusBadge } from "@/components/dashboard/StatusBadge";
import { ActivityTimeline, FeatureComingSoon } from "@/components/dashboard/StateCards";
import { PageFade } from "@/components/motion/MotionPrimitives";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { FileUp } from "lucide-react";
import { toast } from "sonner";

export default function DisputesPage() {
  const qc = useQueryClient();
  const [selected, setSelected] = useState<(typeof SEED_DISPUTES)[number] | null>(null);
  const [uploading, setUploading] = useState(false);

  const assetsQ = useQuery({ queryKey: ["assets"], queryFn: () => assetRepository.listAssets() });

  const uploadEvidence = async (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    if (!file || !selected) return;
    setUploading(true);
    try {
      await assetRepository.uploadAsset({ category: "disputes", resourceId: selected.id, file });
      await qc.invalidateQueries({ queryKey: ["assets"] });
      toast.success(`Uploaded dispute evidence to disputes/${selected.id}/`);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Upload failed");
    } finally {
      setUploading(false);
      e.target.value = "";
    }
  };

  return (
    <PageFade>
      <PageHeader
        title="Disputes & Evidence Vault"
        description="Track disputed payments and attach private supporting files into Neon Object Storage (`disputes/{dispute_id}/`)."
        breadcrumbs={[{ label: "Paynest", href: "/dashboard" }, { label: "Disputes" }]}
      />

      <FeatureComingSoon
        moduleName="Dispute Workflow State Machine"
        backendStatus="Evidence Vault Live / Cases Demo"
        notes="Uploading evidence documents maps directly to POST /v1/assets (category: disputes) in Neon private storage, while dispute case records use demo seed data."
      />

      <div className="grid gap-4">
        {SEED_DISPUTES.map((d) => (
          <Card key={d.id}>
            <CardContent className="flex flex-col justify-between gap-4 p-5 sm:flex-row sm:items-center">
              <div className="space-y-1">
                <div className="flex items-center gap-2">
                  <span className="font-mono text-xs text-[#43D9F5]">{d.id}</span>
                  <StatusBadge status={d.status} />
                </div>
                <p className="text-sm font-semibold text-[#F5F7FF]">{d.reason} — {d.counterParty}</p>
                <p className="text-xs text-[#9AA8C4]">Reference: {d.reference}</p>
              </div>
              <div className="flex items-center gap-3">
                <CurrencyAmount amountMinor={d.amountMinor} currency={d.currency} includeCode className="font-semibold" />
                <Button type="button" size="sm" variant="secondary" onClick={() => setSelected(d)}>
                  Inspect &amp; Upload Evidence
                </Button>
              </div>
            </CardContent>
          </Card>
        ))}
      </div>

      <Sheet open={!!selected} onOpenChange={(o) => !o && setSelected(null)}>
        <SheetContent>
          <SheetHeader>
            <SheetTitle>Dispute Case {selected?.id}</SheetTitle>
            <SheetDescription>Private Neon Storage evidence under `disputes/{selected?.id}/`</SheetDescription>
          </SheetHeader>
          {selected && (
            <div className="space-y-5 text-xs">
              <ActivityTimeline
                steps={[
                  { name: "opened", status: "done", timestamp: selected.openedAt.slice(0, 10), detail: selected.reason },
                  { name: "evidence_collection", status: "active", timestamp: "Active", detail: "Attach signed manifests/receipts safely" },
                ]}
              />

              <label className="inline-flex cursor-pointer items-center gap-2 rounded-xl border border-[#4F8CFF]/40 bg-[#4F8CFF]/15 px-4 py-2.5 text-xs font-medium text-[#9EC0FF] hover:bg-[#4F8CFF]/25">
                <FileUp className="h-4 w-4" />
                <span>{uploading ? "Uploading…" : "Upload Evidence File"}</span>
                <input type="file" className="hidden" onChange={uploadEvidence} disabled={uploading} />
              </label>

              <div className="space-y-2">
                <p className="font-semibold text-[#F5F7FF]">Attached Assets</p>
                {(assetsQ.data ?? [])
                  .filter((a) => a.category === "disputes" && a.resource_id === selected.id)
                  .map((a) => (
                    <div key={a.id} className="rounded-xl border border-slate-400/15 bg-[#111A30] p-3">
                      <p className="font-medium text-[#F5F7FF]">{a.filename}</p>
                      <p className="font-mono text-[10px] text-[#6F7F9E]">{a.object_key}</p>
                    </div>
                  ))}
              </div>
            </div>
          )}
        </SheetContent>
      </Sheet>
    </PageFade>
  );
}
