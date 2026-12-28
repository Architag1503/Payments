import { cookies } from "next/headers";
import { NextResponse } from "next/server";
import {
  COOKIE_ACCESS,
  COOKIE_REFRESH,
  apiBaseUrl,
  clearAuthCookies,
  isApiMode,
} from "@/lib/auth/cookies";

export async function POST() {
  const store = await cookies();
  const access = store.get(COOKIE_ACCESS)?.value;
  const refresh = store.get(COOKIE_REFRESH)?.value;

  if (isApiMode() && access && refresh) {
    await fetch(`${apiBaseUrl()}/v1/auth/logout`, {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        Authorization: `Bearer ${access}`,
      },
      body: JSON.stringify({ refresh_token: refresh }),
      cache: "no-store",
    }).catch(() => undefined);
  }

  await clearAuthCookies();
  return new NextResponse(null, { status: 204 });
}
