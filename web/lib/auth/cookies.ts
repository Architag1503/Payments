import { cookies } from "next/headers";
import type { AuthUser, UserRole } from "@/types/paynest";

export const COOKIE_ACCESS = "paynest_access";
export const COOKIE_REFRESH = "paynest_refresh";
export const COOKIE_DEMO_USER = "paynest_demo_user";

export function apiBaseUrl(): string {
  return (process.env.API_BASE_URL || "http://localhost:8080").replace(/\/+$/, "");
}

export function isApiMode(): boolean {
  return (process.env.NEXT_PUBLIC_DATA_MODE || "mock").toLowerCase() === "api";
}

export function cookieOptions(maxAgeSec: number) {
  return {
    httpOnly: true,
    sameSite: "lax" as const,
    secure: process.env.NODE_ENV === "production",
    path: "/",
    maxAge: maxAgeSec,
  };
}

export async function clearAuthCookies(): Promise<void> {
  const store = await cookies();
  store.delete(COOKIE_ACCESS);
  store.delete(COOKIE_REFRESH);
  store.delete(COOKIE_DEMO_USER);
}

/**
 * Decodes non-sensitive JWT claims (sub/role) purely for UI display context;
 * authorization is always enforced by the Go Gateway & backend microservices.
 */
export function parseJwtRoles(token: string): UserRole[] {
  try {
    const [, payload] = token.split(".");
    if (!payload) return ["user"];
    const decoded = JSON.parse(Buffer.from(payload, "base64url").toString("utf8")) as {
      roles?: string[];
      role?: string;
    };
    const rawRoles = Array.isArray(decoded.roles)
      ? decoded.roles
      : decoded.role
        ? [decoded.role]
        : [];
    const roles: UserRole[] = ["user"];
    for (const r of rawRoles) {
      if (r === "reviewer" || r === "admin") roles.push(r);
    }
    return roles;
  } catch {
    return ["user"];
  }
}

export interface TokenPairResponse {
  access_token: string;
  token_type: string;
  expires_in: number;
  refresh_token: string;
}

export async function refreshWithGateway(refreshToken: string): Promise<TokenPairResponse | null> {
  try {
    const res = await fetch(`${apiBaseUrl()}/v1/auth/refresh`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ refresh_token: refreshToken }),
      cache: "no-store",
    });
    if (!res.ok) return null;
    return (await res.json()) as TokenPairResponse;
  } catch {
    return null;
  }
}

export function serializeDemoUserCookie(user: AuthUser): string {
  return Buffer.from(JSON.stringify(user), "utf8").toString("base64url");
}

export function parseDemoUserCookie(raw: string | undefined): AuthUser | null {
  if (!raw) return null;
  try {
    return JSON.parse(Buffer.from(raw, "base64url").toString("utf8")) as AuthUser;
  } catch {
    return null;
  }
}
