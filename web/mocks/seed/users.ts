import type { AuthUser } from "@/types/paynest";

export const SEED_USERS: AuthUser[] = [
  {
    id: "0195f100-0001-7000-8000-000000000001",
    email: "alice@paynest.demo",
    name: "Alice Mercer",
    roles: ["user", "reviewer", "admin"],
    created_at: "2026-10-01T09:15:00Z",
  },
  {
    id: "0195f100-0002-7000-8000-000000000002",
    email: "bob@paynest.demo",
    name: "Bob Okafor",
    roles: ["user"],
    created_at: "2026-10-12T14:30:00Z",
  },
  {
    id: "0195f100-0003-7000-8000-000000000003",
    email: "dana.risk@paynest.demo",
    name: "Dana Lin",
    roles: ["user", "reviewer"],
    created_at: "2026-10-18T11:05:00Z",
  },
];

export const DEFAULT_DEMO_USER: AuthUser = SEED_USERS[0];
