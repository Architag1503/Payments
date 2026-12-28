import { Badge } from "@/components/ui/badge";

export default function PrivacyPage() {
  return (
    <div className="mx-auto max-w-4xl space-y-6 px-4 py-16 sm:px-6 lg:px-8">
      <Badge variant="outline">LEGAL</Badge>
      <h1 className="text-3xl font-semibold text-[#F5F7FF]">Privacy Policy</h1>
      <p className="text-sm leading-relaxed text-[#9AA8C4]">
        Paynest isolates credentials from browser state by keeping authentication tokens in server-managed HttpOnly cookies in live API mode. Database connection URLs, Neon credentials, signing keys, and S3 credentials never enter client JavaScript bundles.
      </p>
    </div>
  );
}
