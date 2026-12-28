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
import { DEFAULT_DEMO_USER, SEED_USERS } from "@/mocks/seed/users";

export async function POST(req: Request) {
  const body = (await req.json().catch(() => null)) as { email?: string; password?: string } | null;
  const email = body?.email?.trim().toLowerCase() ?? "";
  const password = body?.password ?? "";

  if (!email || password.length < 8) {
    return NextResponse.json(
      { error: { code: "invalid_input", message: "Valid email and password (8+ chars) required" } },
      { status: 422 },
    );
  }

  if (!isApiMode()) {
    const matched = SEED_USERS.find((u) => u.email.toLowerCase() === email) ?? {
      ...DEFAULT_DEMO_USER,
      email,
      name: email.split("@")[0] || "Demo Operator",
    };
    const store = await cookies();
    store.set(COOKIE_DEMO_USER, serializeDemoUserCookie(matched), cookieOptions(60 * 60 * 24));
    return NextResponse.json({ authenticated: true, user: matched, mode: "mock" });
  }

  try {
    const gwRes = await fetch(`${apiBaseUrl()}/v1/auth/login`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ email, password }),
      cache: "no-store",
    });
    if (!gwRes.ok) {
      const errBody = await gwRes.json().catch(() => ({
        error: { code: "unauthenticated", message: "Invalid credentials" },
      }));
      return NextResponse.json(errBody, { status: gwRes.status });
    }
    const tokens = (await gwRes.json()) as TokenPairResponse;
    const meRes = await fetch(`${apiBaseUrl()}/v1/auth/me`, {
      headers: { Authorization: `Bearer ${tokens.access_token}` },
      cache: "no-store",
    });
    const me = meRes.ok
      ? ((await meRes.json()) as { id: string; email: string; created_at: string })
      : { id: "unknown", email, created_at: new Date().toISOString() };

    const store = await cookies();
    store.set(COOKIE_ACCESS, tokens.access_token, cookieOptions(Math.max(tokens.expires_in || 900, 60)));
    store.set(COOKIE_REFRESH, tokens.refresh_token, cookieOptions(60 * 60 * 24 * 30));

    return NextResponse.json({
      authenticated: true,
      mode: "api",
      user: { ...me, roles: parseJwtRoles(tokens.access_token) },
    });
  } catch {
    return NextResponse.json(
      { error: { code: "gateway_unreachable", message: "Go API Gateway unavailable at API_BASE_URL" } },
      { status: 503 },
    );
  }
}
