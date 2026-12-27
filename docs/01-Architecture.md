# 01 — System Architecture

## High-Level Topology

```
                        Internet / Clients
                                │
                                ▼
                    ┌───────────────────────┐
                    │   gateway (:8080)     │
                    │  - JWT verification   │
                    │  - Redis rate limits  │
                    │  - CORS, timeouts     │
                    │  - security headers   │
                    └─┬─────┬───────┬─────┬─┘
          HTTP proxy  │     │       │     │ gRPC (mTLS :9081)
     ┌────────────────┘     │       │     └──────────────────────┐
     ▼                      ▼       ▼                            ▼
┌─────────┐         ┌────────────┐ ┌───────────┐         ┌───────────────┐
│  auth   │         │  transfer  │ │  webhook  │         │    wallet     │
│ (:8082) │         │  (:8083)   │ │  (:8085)  │         │ (:8081/:9081) │
└────┬────┘         └─────┬──────┘ └─────┬─────┘         └───────┬───────┘
     │                    │   gRPC mTLS  │                       │
     │                    └──────────────┼──────────────────────►│
     │                                   │                       │
     ▼                                   ▼                       ▼
 [auth DB]         [transfer DB]    [webhook DB]           [wallet DB]
                   [Redis]          [NATS JS]              [Redis] [NATS JS]
                                         ▲                       ▲
                                         │    NATS JetStream     │
                                         └───────┬───────────────┘
                                                 ▼
                                         ┌──────────────┐
                                         │ notification │
                                         │   (:8084)    │
                                         └──────┬───────┘
                                                │ mTLS (:9082) -> auth
                                                │ SMTP (:1025) -> Mailpit
                                                ▼
                                        [notification DB]
```

## Architectural Boundaries
1. **Database-per-service isolation**: Five separate PostgreSQL databases (`wallet`, `auth`, `transfer`, `notification`, `webhook`), each owned by `<svc>_owner` (used only by `-migrate`) and queried at runtime by least-privilege `<svc>_app` roles with `REVOKE CONNECT ... FROM PUBLIC`.
2. **Public vs. internal ports**:
   - Only `gateway:8080` faces external clients. `gateway:9080` serves `/healthz`, `/readyz`, and `/metrics` internally.
   - Internal administrative/operational endpoints (`gateway:9088`, `wallet:9091`, `auth:9082`, `transfer:9083`) enforce mutual TLS (`internal/platform/mtls`) and SAN-based caller allowlists (`mtls.Allow(...)`).
   - `wallet:9081` gRPC server uses mTLS (`mtls.Client("wallet")`) plus per-RPC JWT bearer forwarding (`authn.UnaryInterceptor`).
3. **Synchronous vs. asynchronous flows**:
   - **Synchronous**: Auth flows, wallet creation, deposits, balance lookups, FX quotes/conversions, and saga hold/capture/release commands (`gateway` -> `wallet` gRPC, `transfer` -> `wallet` gRPC, `notification` -> `auth` mTLS HTTP).
   - **Asynchronous**: Ledger and saga events (`wallet.events.*`, `transfer.events.*`) are written transactionally into each service's `outbox` table, published to NATS JetStream (`WALLET`, `TRANSFER` streams) by `outbox.Relay`, and consumed durably by `notification` and `webhook`.
4. **Graceful shutdown and Kubernetes draining**:
   - `internal/platform/health` fails `/readyz` immediately on shutdown signal and waits `*_DRAIN_DELAY` (5s in Helm/K8s) before stopping HTTP/gRPC listeners and closing connection pools.
