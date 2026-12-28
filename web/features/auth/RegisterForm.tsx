"use client";

import Link from "next/link";
import { useRouter } from "next/navigation";
import { useMemo, useState } from "react";
import { useForm } from "react-hook-form";
import { zodResolver } from "@hookform/resolvers/zod";
import { useQueryClient } from "@tanstack/react-query";
import type { z } from "zod";
import { signupSchema } from "@/lib/validation/schemas";
import { apiFetch, PaynestApiError } from "@/lib/api/client";
import { AuthSplitFrame } from "@/components/forms/AuthSplitFrame";
import { Button } from "@/components/ui/button";
import { Input, Label } from "@/components/ui/input";
import { Eye, EyeOff, Loader2 } from "lucide-react";
import { toast } from "sonner";

type SignupValues = z.infer<typeof signupSchema>;

function scorePassword(pw: string): { score: number; label: string; color: string } {
  let score = 0;
  if (pw.length >= 12) score += 25;
  if (/[a-z]/.test(pw) && /[A-Z]/.test(pw)) score += 25;
  if (/\d/.test(pw)) score += 25;
  if (/[^A-Za-z0-9]/.test(pw)) score += 25;
  if (score <= 25) return { score, label: "Weak", color: "bg-[var(--pn-danger)]" };
  if (score <= 50) return { score, label: "Fair", color: "bg-[var(--pn-warning)]" };
  if (score <= 75) return { score, label: "Good", color: "bg-[var(--pn-primary)]" };
  return { score, label: "Strong", color: "bg-[var(--pn-success)]" };
}

export function RegisterFormView() {
  const router = useRouter();
  const qc = useQueryClient();
  const [showPass, setShowPass] = useState(false);
  const [serverError, setServerError] = useState<string | null>(null);

  const {
    register,
    handleSubmit,
    watch,
    formState: { errors, isSubmitting },
  } = useForm<SignupValues>({
    resolver: zodResolver(signupSchema),
    defaultValues: { name: "", email: "", password: "", confirmPassword: "", acceptTerms: false },
  });

  const pwValue = watch("password");
  const strength = useMemo(() => scorePassword(pwValue || ""), [pwValue]);

  const onSubmit = async (values: SignupValues) => {
    setServerError(null);
    try {
      await apiFetch("/api/auth/register", {
        method: "POST",
        body: { name: values.name, email: values.email, password: values.password },
      });
      await qc.invalidateQueries({ queryKey: ["session"] });
      toast.success("Paynest account created");
      router.push("/onboarding");
    } catch (err) {
      const msg =
        err instanceof PaynestApiError ? err.message : "Unable to register account right now";
      setServerError(msg);
      toast.error(msg);
    }
  };

  return (
    <AuthSplitFrame
      title="Create your Paynest workspace"
      subtitle="Provision your account against the Auth service and configure your initial ledger currencies."
    >
      <form onSubmit={handleSubmit(onSubmit)} className="space-y-4" noValidate>
        {serverError && (
          <div role="alert" className="rounded-lg border border-[rgba(240,100,114,0.35)] bg-[rgba(240,100,114,0.1)] p-3 text-xs text-[#F796A0]">
            {serverError}
          </div>
        )}

        <div className="space-y-1.5">
          <Label htmlFor="name" requiredMark>Full Name</Label>
          <Input id="name" placeholder="Alice Mercer" aria-invalid={!!errors.name} {...register("name")} />
          {errors.name && <p className="text-xs text-[var(--pn-danger)]">{errors.name.message}</p>}
        </div>

        <div className="space-y-1.5">
          <Label htmlFor="email" requiredMark>Work Email</Label>
          <Input
            id="email"
            type="email"
            autoComplete="email"
            placeholder="alice@company.example"
            aria-invalid={!!errors.email}
            {...register("email")}
          />
          {errors.email && <p className="text-xs text-[var(--pn-danger)]">{errors.email.message}</p>}
        </div>

        <div className="space-y-1.5">
          <Label htmlFor="password" requiredMark>Password (Argon2id hashed server-side)</Label>
          <div className="relative">
            <Input
              id="password"
              type={showPass ? "text" : "password"}
              autoComplete="new-password"
              placeholder="At least 12 characters"
              aria-invalid={!!errors.password}
              className="pr-10"
              {...register("password")}
            />
            <button
              type="button"
              onClick={() => setShowPass((v) => !v)}
              aria-label={showPass ? "Hide password" : "Show password"}
              className="absolute right-2.5 top-1/2 -translate-y-1/2 rounded p-1 text-[var(--pn-text-secondary)] hover:text-white cursor-pointer"
            >
              {showPass ? <EyeOff className="h-4 w-4" /> : <Eye className="h-4 w-4" />}
            </button>
          </div>
          <div className="space-y-1 pt-1">
            <div className="h-1.5 w-full overflow-hidden rounded-full bg-white/10">
              <div
                className={`h-full transition-all duration-200 ${strength.color}`}
                style={{ width: `${pwValue ? Math.max(strength.score, 15) : 0}%` }}
              />
            </div>
            <p className="flex justify-between text-[11px] text-[var(--pn-text-secondary)]">
              <span>Password strength</span>
              <span className="font-mono">{pwValue ? strength.label : "Empty"}</span>
            </p>
          </div>
          {errors.password && <p className="text-xs text-[var(--pn-danger)]">{errors.password.message}</p>}
        </div>

        <div className="space-y-1.5">
          <Label htmlFor="confirmPassword" requiredMark>Confirm Password</Label>
          <Input
            id="confirmPassword"
            type="password"
            autoComplete="new-password"
            placeholder="Re-enter password"
            aria-invalid={!!errors.confirmPassword}
            {...register("confirmPassword")}
          />
          {errors.confirmPassword && (
            <p className="text-xs text-[var(--pn-danger)]">{errors.confirmPassword.message}</p>
          )}
        </div>

        <label className="flex items-start gap-2.5 text-xs text-[var(--pn-text-secondary)] cursor-pointer">
          <input
            type="checkbox"
            className="mt-0.5 h-4 w-4 rounded border-[var(--pn-border-strong)] bg-[var(--pn-bg-secondary)] accent-[var(--pn-primary)]"
            {...register("acceptTerms")}
          />
          <span>
            I accept the{" "}
            <Link href="/terms" className="text-[var(--pn-cyan)] hover:underline">
              Terms of Service
            </Link>{" "}
            and{" "}
            <Link href="/privacy" className="text-[var(--pn-cyan)] hover:underline">
              Privacy Policy
            </Link>
            .
          </span>
        </label>
        {errors.acceptTerms && <p className="text-xs text-[var(--pn-danger)]">{errors.acceptTerms.message}</p>}

        <Button type="submit" className="w-full" disabled={isSubmitting}>
          {isSubmitting ? <Loader2 className="h-4 w-4 animate-spin" /> : null}
          {isSubmitting ? "Creating account…" : "Create Paynest Account"}
        </Button>

        <p className="pt-1 text-center text-xs text-[var(--pn-text-secondary)]">
          Already have an account?{" "}
          <Link href="/login" className="font-medium text-[var(--pn-cyan)] hover:underline">
            Sign in
          </Link>
        </p>
      </form>
    </AuthSplitFrame>
  );
}
