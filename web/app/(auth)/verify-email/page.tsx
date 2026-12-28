import Link from "next/link";
import { AuthSplitFrame } from "@/components/forms/AuthSplitFrame";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";

export default function VerifyEmailPage() {
  return (
    <AuthSplitFrame
      title="Email verification"
      subtitle="Accounts registered on Auth are immediately active in development; verification tokens are planned."
    >
      <div className="space-y-4 text-xs text-[#9AA8C4]">
        <Badge variant="secondary" className="font-mono text-[10px]">PLANNED CAPABILITY</Badge>
        <p className="leading-relaxed">
          Outgoing email in the backend currently delivers transfer notifications via `cmd/notification`. Auth verification tokens are scheduled for a later milestone.
        </p>
        <Button asChild className="w-full">
          <Link href="/dashboard">Continue to Dashboard</Link>
        </Button>
      </div>
    </AuthSplitFrame>
  );
}
