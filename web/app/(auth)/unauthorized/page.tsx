import Link from "next/link";
import { AuthSplitFrame } from "@/components/forms/AuthSplitFrame";
import { Button } from "@/components/ui/button";
import { ShieldAlert } from "lucide-react";

export default function UnauthorizedPage() {
  return (
    <AuthSplitFrame
      title="Access Restricted (403)"
      subtitle="Your current role lacks reviewer/admin clearance for this governance screen."
    >
      <div className="space-y-4 text-center">
        <div className="mx-auto flex h-12 w-12 items-center justify-center rounded-2xl bg-[#F16D83]/15 text-[#F16D83]">
          <ShieldAlert className="h-6 w-6" />
        </div>
        <p className="text-xs leading-relaxed text-[#9AA8C4]">
          Authorization is enforced server-side by the Go backend using `roles` claims on verified Ed25519 JWTs. Switch to a `reviewer` or `admin` role in Settings/Demo or sign in with elevated credentials.
        </p>
        <div className="flex gap-2.5">
          <Button asChild className="flex-1">
            <Link href="/dashboard">Back to Dashboard</Link>
          </Button>
          <Button asChild variant="secondary" className="flex-1">
            <Link href="/login">Switch Account</Link>
          </Button>
        </div>
      </div>
    </AuthSplitFrame>
  );
}
