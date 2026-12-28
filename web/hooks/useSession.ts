"use client";

import { useQuery, useQueryClient } from "@tanstack/react-query";
import { apiFetch } from "@/lib/api/client";
import type { SessionState } from "@/types/paynest";

export function useSession() {
  const qc = useQueryClient();

  const query = useQuery({
    queryKey: ["session"],
    queryFn: () => apiFetch<SessionState>("/api/auth/session"),
    staleTime: 60_000,
    retry: false,
  });

  const logout = async () => {
    await apiFetch<void>("/api/auth/logout", { method: "POST" });
    await qc.invalidateQueries({ queryKey: ["session"] });
  };

  return {
    ...query,
    session: query.data,
    logout,
  };
}
