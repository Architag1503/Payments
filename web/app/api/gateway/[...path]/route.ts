import { cookies } from "next/headers";
import { NextResponse } from "next/server";
import {
  COOKIE_ACCESS,
  COOKIE_REFRESH,
  apiBaseUrl,
  cookieOptions,
  refreshWithGateway,
} from "@/lib/auth/cookies";

const ALLOWED_PREFIXES = new Set([
  "v1/auth",
  "v1/wallets",
  "v1/fx",
  "v1/assets",
  "v1/transfers",
  "v1/webhooks",
]);

function isAllowedPath(segments: string[]): boolean {
  if (segments.length < 2) return false;
  if (segments.some((s) => s === ".." || s === ".")) return false;
  return ALLOWED_PREFIXES.has(`${segments[0]}/${segments[1]}`);
}

async function handleProxy(req: Request, context: { params: Promise<{ path: string[] }> }) {
  const { path } = await context.params;
  if (!isAllowedPath(path)) {
    return NextResponse.json(
      { error: { code: "forbidden", message: "Route is not exposed by the public API proxy" } },
      { status: 403 },
    );
  }

  const incomingUrl = new URL(req.url);
  const targetUrl = `${apiBaseUrl()}/${path.join("/")}${incomingUrl.search}`;

  const store = await cookies();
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

  const forwardHeaders = new Headers();
  for (const h of ["content-type", "idempotency-key", "x-request-id", "accept"]) {
    const v = req.headers.get(h);
    if (v) forwardHeaders.set(h, v);
  }
  if (access) {
    forwardHeaders.set("Authorization", `Bearer ${access}`);
  }

  const bodyBytes =
    req.method === "GET" || req.method === "HEAD" ? undefined : await req.arrayBuffer();

  const send = (token?: string) => {
    const hdr = new Headers(forwardHeaders);
    if (token) hdr.set("Authorization", `Bearer ${token}`);
    return fetch(targetUrl, {
      method: req.method,
      headers: hdr,
      body: bodyBytes,
      cache: "no-store",
    });
  };

  try {
    let gwRes = await send(access);
    if (gwRes.status === 401 && refresh) {
      const pair = await refreshWithGateway(refresh);
      if (pair) {
        store.set(COOKIE_ACCESS, pair.access_token, cookieOptions(Math.max(pair.expires_in || 900, 60)));
        store.set(COOKIE_REFRESH, pair.refresh_token, cookieOptions(60 * 60 * 24 * 30));
        gwRes = await send(pair.access_token);
      }
    }

    const resHeaders = new Headers();
    for (const h of [
      "content-type",
      "content-disposition",
      "location",
      "x-request-id",
      "idempotent-replayed",
      "cache-control",
    ]) {
      const v = gwRes.headers.get(h);
      if (v) resHeaders.set(h, v);
    }

    return new NextResponse(gwRes.body, {
      status: gwRes.status,
      headers: resHeaders,
    });
  } catch {
    return NextResponse.json(
      { error: { code: "gateway_unreachable", message: "Backend API Gateway is unreachable" } },
      { status: 503 },
    );
  }
}

export const GET = handleProxy;
export const POST = handleProxy;
export const DELETE = handleProxy;
