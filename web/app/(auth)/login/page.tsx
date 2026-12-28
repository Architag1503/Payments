"use client";

import Link from "next/link";
import { useRouter } from "next/navigation";
import { useState } from "react";
import { useForm } from "react-hook-form";
import { zodResolver } from "@hookform/resolvers/zod";
import { useQueryClient } from "@tanstack/react-query";
import type { z } from "zod";
import { loginSchema } from "@/lib/validation/schemas";
import { apiFetch, PaynestApiError } from "@/lib/api/client";
import { publicConfig } from "@/lib/config/env";
import { AuthSplitFrame } from "@/components/forms/AuthSplitFrame";
import { Button } from "@/components/ui/button";
import { Input, Label } from "@/components/ui/input";
import { Eye, EyeOff, Loader2 } from "lucide-react";
import { toast } from "sonner";

type LoginValues = z.infer<typeof loginSchema>;

export default function LoginPage() {
  const router = useRouter();
  const qc = useQueryClient();
  const [showPass, setShowPass] = useState(false);
  const [serverError, setServerError] = useState<string | null>(null);

  const {
    register,
    handleSubmit,
    setValue,
    formState: { errors, isSubmitting },
  } = useForm<LoginValues>({
    resolver: zodResolver(loginSchema),
    defaultValues: { email: "", password: "" },
  });

  const onSubmit = async (values: LoginValues) => {
    setServerError(null);
    try {
      await apiFetch("/api/auth/login", { method: "POST", body: values });
      await qc.invalidateQueries({ queryKey: ["session"] });
      toast.success("Signed in to Paynest");
      router.push("/dashboard");
    } catch (err) {
      const msg =
        err instanceof PaynestApiError ? err.message : "Unable to authenticate right now";
      setServerError(msg);
      toast.error(msg);
    }
  };

  const fillDemo = () => {
    setValue("email", "alice@paynest.demo", { shouldValidate: true });
    setValue("password", "correct horse battery staple", { shouldValidate: true });
  };

  return (
    <AuthSplitFrame
      title="Welcome back to Paynest"
      subtitle="Authenticate with your Paynest operator credentials to open the financial command center."
    >
      <form onSubmit={handleSubmit(onSubmit)} className="space-y-4" noValidate>
        {serverError && (
          <div role="alert" className="rounded-xl border border-[#F16D83]/35 bg-[#F16D83]/10 p-3 text-xs text-[#F698A7]">
            {serverError}
          </div>
        )}

        <div className="space-y-1.5">
          <Label htmlFor="email">Work Email</Label>
          <Input
            id="email"
            type="email"
            autoComplete="email"
            placeholder="alice@paynest.demo"
            {...register("email")}
          />
          {errors.email && <p className="text-xs text-[#F16D83]">{errors.email.message}</p>}
        </div>

        <div className="space-y-1.5">
          <div className="flex items-center justify-between">
            <Label htmlFor="password">Password</Label>
            <Link href="/forgot-password" className="text-xs text-[#4F8CFF] hover:underline">
              Forgot password?
            </Link>
          </div>
          <div className="relative">
            <Input
              id="password"
              type={showPass ? "text" : "password"}
              autoComplete="current-password"
              placeholder="Minimum 8 characters"
              className="pr-10"
              {...register("password")}
            />
            <button
              type="button"
              onClick={() => setShowPass((v) => !v)}
              aria-label={showPass ? "Hide password" : "Show password"}
              className="absolute right-2.5 top-1/2 -translate-y-1/2 rounded p-1 text-[#9AA8C4] hover:text-white cursor-pointer"
            >
              {showPass ? <EyeOff className="h-4 w-4" /> : <Eye className="h-4 w-4" />}
            </button>
          </div>
          {errors.password && <p className="text-xs text-[#F16D83]">{errors.password.message}</p>}
        </div>

        <Button type="submit" className="w-full" disabled={isSubmitting}>
          {isSubmitting ? <Loader2 className="h-4 w-4 animate-spin" /> : null}
          {isSubmitting ? "Signing in…" : "Sign In"}
        </Button>

        {publicConfig.dataMode === "mock" && (
          <Button type="button" variant="secondary" className="w-full" onClick={fillDemo}>
            Autofill Demo Operator Credentials
          </Button>
        )}

        <p className="pt-2 text-center text-xs text-[#9AA8C4]">
          New to Paynest?{" "}
          <Link href="/signup" className="font-medium text-[#43D9F5] hover:underline">
            Create an account
          </Link>
        </p>
      </form>
    </AuthSplitFrame>
  );
}
