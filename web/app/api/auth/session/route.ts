import { cookies } from "next/headers";
import { NextResponse } from "next/server";
import {
  COOKIE_ACCESS,
  COOKIE_DEMO_USER,
  COOKIE_REFRESH,
  apiBaseUrl,
  clearAuthCookies,
  cookieOptions,
  isApiMode,
  parseDemoUserCookie,
  parseJwtRoles,
  refreshWithGateway,
} from "@/lib/auth/cookies";
import { DEFAULT_DEMO_USER } from "@/mocks/seed/users";

export async function GET() {
  const store = await cookies();
  if (!isApiMode()) {
    const cookieUser = parseDemoUserCookie(store.get(COOKIE_DEMO_USER)?.value);
    return NextResponse.json({
      authenticated: true,
      mode: "mock",
      user: cookieUser ?? DEFAULT_DEMO_USER,
    });
  }

  let access = store.get(COOKIE_ACCESS)?.value;
  const refresh = store.get(COOKIE_REFRESH)?.value;

  if (!access && refresh) {
    const pair = await refreshWithGateway(refresh);
    if (pair) {
      access = pair.access_token;
      store.set(COOKIE_ACCESS, pair.access_token, cookieOptions(Math.max(pair.expires_in || 900, 60)));
      store.set(COOKIE_REFRESH, pair.refresh_token, cookieOptions(60 * 60 * 24 * 30));
    }
  }

  if (!access) {
    return NextResponse.json({ authenticated: false, mode: "api", user: null });
  }

  try {
    let meRes = await fetch(`${apiBaseUrl()}/v1/auth/me`, {
      headers: { Authorization: `Bearer ${access}` },
      cache: "no-store",
    });

    if (meRes.status === 401 && refresh) {
      const pair = await refreshWithGateway(refresh);
      if (pair) {
        access = pair.access_token;
        store.set(COOKIE_ACCESS, pair.access_token, cookieOptions(Math.max(pair.expires_in || 900, 60)));
        store.set(COOKIE_REFRESH, pair.refresh_token, cookieOptions(60 * 60 * 24 * 30));
        meRes = await fetch(`${apiBaseUrl()}/v1/auth/me`, {
          headers: { Authorization: `Bearer ${access}` },
          cache: "no-store",
        });
      }
    }

    if (!meRes.ok) {
      await clearAuthCookies();
      return NextResponse.json({ authenticated: false, mode: "api", user: null });
    }
    const me = (await meRes.json()) as { id: string; email: string; created_at: string };
    return NextResponse.json({
      authenticated: true,
      mode: "api",
      user: { ...me, roles: parseJwtRoles(access) },
    });
  } catch {
    return NextResponse.json({ authenticated: false, mode: "api", user: null });
  }
}
