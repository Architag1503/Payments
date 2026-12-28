import Link from "next/link";
import { AuthSplitFrame } from "@/components/forms/AuthSplitFrame";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";

export default function ResetPasswordPage() {
  return (
    <AuthSplitFrame
      title="Reset password"
      subtitle="Credential reset tokens are not yet exposed by the Go Auth service."
    >
      <div className="space-y-4 text-xs text-[#9AA8C4]">
        <Badge variant="warning" className="font-mono text-[10px]">BACKEND INTEGRATION PENDING</Badge>
        <p className="leading-relaxed">
          Per Paynest security architecture, frontend routes never fabricate successful password resets without a verified Auth endpoint.
        </p>
        <Button asChild className="w-full">
          <Link href="/login">Return to Sign In</Link>
        </Button>
      </div>
    </AuthSplitFrame>
  );
}
