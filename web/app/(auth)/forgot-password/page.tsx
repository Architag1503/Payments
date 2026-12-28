import Link from "next/link";
import { AuthSplitFrame } from "@/components/forms/AuthSplitFrame";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { AlertCircle } from "lucide-react";

export default function ForgotPasswordPage() {
  return (
    <AuthSplitFrame
      title="Password recovery"
      subtitle="Self-service email reset tokens are planned for a future Go Auth release."
    >
      <div className="space-y-4">
        <div className="flex items-start gap-3 rounded-xl border border-[#F5B95B]/30 bg-[#F5B95B]/10 p-4 text-xs text-[#F8CD84]">
          <AlertCircle className="mt-0.5 h-4 w-4 shrink-0" />
          <div className="space-y-1">
            <div className="flex items-center gap-2">
              <span className="font-semibold">Backend Endpoint Unavailable</span>
              <Badge variant="warning" className="font-mono text-[10px]">PLANNED</Badge>
            </div>
            <p className="text-[#E2E8F8]/80 leading-relaxed">
              The Go `auth` microservice currently implements register, login, refresh, logout, and `/me`. Password recovery tokens will not be simulated as sent.
            </p>
          </div>
        </div>

        <div className="flex flex-wrap gap-2.5">
          <Button asChild className="flex-1">
            <Link href="/login">Back to Login</Link>
          </Button>
          <Button asChild variant="secondary" className="flex-1">
            <Link href="/contact">Contact Support</Link>
          </Button>
        </div>
      </div>
    </AuthSplitFrame>
  );
}
