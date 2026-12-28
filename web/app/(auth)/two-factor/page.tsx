import Link from "next/link";
import { AuthSplitFrame } from "@/components/forms/AuthSplitFrame";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";

export default function TwoFactorPage() {
  return (
    <AuthSplitFrame
      title="Two-factor authentication"
      subtitle="TOTP / WebAuthn MFA is planned for future Auth service expansion."
    >
      <div className="space-y-4 text-xs text-[#9AA8C4]">
        <Badge variant="warning" className="font-mono text-[10px]">MFA NOT YET IMPLEMENTED IN GO AUTH</Badge>
        <p className="leading-relaxed">
          Paynest refuses to simulate fake TOTP verification codes. Current session security uses Argon2id passwords, short-lived Ed25519 JWTs, and rotating HttpOnly refresh token families.
        </p>
        <Button asChild className="w-full">
          <Link href="/settings">Review Session Security</Link>
        </Button>
      </div>
    </AuthSplitFrame>
  );
}
