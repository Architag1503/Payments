import { cookies } from "next/headers";
import { NextResponse } from "next/server";
import {
  COOKIE_ACCESS,
  COOKIE_DEMO_USER,
  COOKIE_REFRESH,
  apiBaseUrl,
  cookieOptions,
  isApiMode,
  parseJwtRoles,
  serializeDemoUserCookie,
  type TokenPairResponse,
} from "@/lib/auth/cookies";
import type { AuthUser } from "@/types/paynest";

export async function POST(req: Request) {
  const body = (await req.json().catch(() => null)) as {
    name?: string;
    email?: string;
    password?: string;
  } | null;
  const email = body?.email?.trim().toLowerCase() ?? "";
  const name = body?.name?.trim() || email.split("@")[0] || "Paynest Operator";
  const password = body?.password ?? "";

  if (!email || password.length < 8) {
    return NextResponse.json(
      { error: { code: "invalid_input", message: "Valid email and password (8+ chars) required" } },
      { status: 422 },
    );
  }

  if (!isApiMode()) {
    const user: AuthUser = {
      id: `demo-${Date.now()}`,
      email,
      name,
      roles: ["user"],
      created_at: new Date().toISOString(),
    };
    const store = await cookies();
    store.set(COOKIE_DEMO_USER, serializeDemoUserCookie(user), cookieOptions(60 * 60 * 24));
    return NextResponse.json({ authenticated: true, user, mode: "mock" }, { status: 201 });
  }

  try {
    const regRes = await fetch(`${apiBaseUrl()}/v1/auth/register`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ email, password }),
      cache: "no-store",
    });
    if (!regRes.ok) {
      const errBody = await regRes.json().catch(() => ({
        error: { code: "register_failed", message: "Unable to create account" },
      }));
      return NextResponse.json(errBody, { status: regRes.status });
    }
    const created = (await regRes.json()) as { id: string; email: string; created_at: string };

    // Immediately issue session tokens via /v1/auth/login so signup feels seamless.
    const loginRes = await fetch(`${apiBaseUrl()}/v1/auth/login`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ email, password }),
      cache: "no-store",
    });
    if (loginRes.ok) {
      const tokens = (await loginRes.json()) as TokenPairResponse;
      const store = await cookies();
      store.set(COOKIE_ACCESS, tokens.access_token, cookieOptions(Math.max(tokens.expires_in || 900, 60)));
      store.set(COOKIE_REFRESH, tokens.refresh_token, cookieOptions(60 * 60 * 24 * 30));
      return NextResponse.json(
        {
          authenticated: true,
          mode: "api",
          user: { ...created, name, roles: parseJwtRoles(tokens.access_token) },
        },
        { status: 201 },
      );
    }

    return NextResponse.json({ authenticated: false, mode: "api", user: created }, { status: 201 });
  } catch {
    return NextResponse.json(
      { error: { code: "gateway_unreachable", message: "Go API Gateway unavailable at API_BASE_URL" } },
      { status: 503 },
    );
  }
}
