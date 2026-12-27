# 06 — gRPC Communication

## Contract (`proto/wallet/v1/wallet.proto`)
Managed via `buf` (`buf.yaml`, `buf.gen.yaml`) generating `gen/wallet/v1/wallet.pb.go` and `wallet_grpc.pb.go`.
`wallet.v1.WalletService` exposes:
- `CreateWallet`, `GetWallet`, `GetBalance`, `Deposit` (called by `gateway`)
- `Hold`, `Capture`, `Release` (called by `transfer` saga orchestrator)
- `GetAccountOwner` (called by `transfer` risk screening)

## Interceptors, Deadlines, and Auth Propagation
- **Client (`internal/wallet/walletclient/client.go`)**:
  - Uses `dns:///wallet:9081` (or `dns:///wallet-grpc:9081` in Kubernetes) with `round_robin` load balancing across ready pods.
  - Enforces default per-RPC deadline (`5s` if caller context has no shorter deadline).
  - Attaches `otelgrpc.NewClientHandler()` for trace context propagation.
  - Forwards incoming JWT and `x-request-id` metadata; presents client mTLS certificate (`certs.Client("wallet")`).
- **Server (`internal/platform/grpcx/`)**:
  - `UnaryInterceptor` chain: panic recovery, request ID extraction/generation, structured access logging, and `authn.Verifier.UnaryInterceptor(publicHealthService)` verifying EdDSA JWTs on all methods except `grpc.health.v1.Health`.
  - `grpcx/errors.go` maps `apperr` domain errors (`NotFound`, `Conflict`, `Rule`, `Validation`, `Unauthenticated`, `Forbidden`) to canonical gRPC status codes (`codes.NotFound`, `AlreadyExists`, `FailedPrecondition`, `InvalidArgument`, `Unauthenticated`, `PermissionDenied`), and `internal/gateway/errors.go` maps them back to HTTP statuses without leaking internal messages.
  - Server reflection is enabled only when `APP_ENV=development` (verified via `grpcurl -plaintext localhost:9081 list` in Episode 9 before mTLS was added in Episode 21).
