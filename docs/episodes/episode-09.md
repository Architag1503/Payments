# Episode 09 — gRPC Communication

1. **What was implemented**: Added `proto/wallet/v1/wallet.proto`, `buf.yaml`, `buf.gen.yaml`, generated `gen/wallet/v1` Go/gRPC bindings, `internal/platform/grpcx` (server construction, error translation, unary interceptors for recovery/request-id/logging), `authn.UnaryInterceptor`, `internal/wallet/grpc.go`, `walletclient.Client` with default deadlines, and gRPC health/reflection.
2. **Why the feature is required**: Internal service-to-service communication benefits from strongly typed Protobuf schemas, HTTP/2 multiplexing, deadlines, and canonical status codes instead of ad-hoc JSON HTTP clients.
3. **Architecture & design decisions**:
   - `wallet` serves gRPC on `:9081` alongside REST `:8081`, sharing the same `wallet.Service` and `idempotency.Store`.
   - `grpc.health.v1.Health` is exempted from JWT checks (`public := healthpb.Health_ServiceDesc.ServiceName`); server reflection is enabled only in `development`.
   - `walletclient` enforces a `5s` default deadline when callers don't specify a tighter timeout.
4. **Important files**:
   - `proto/wallet/v1/wallet.proto`, `buf.yaml`, `buf.gen.yaml`, `gen/wallet/v1/*.go`
   - `internal/platform/grpcx/{errors,interceptors}.go` & `internal/platform/authn/grpc.go`
   - `internal/wallet/{grpc,grpc_test}.go` & `internal/wallet/walletclient/client.go`
5. **Important Go concepts**: `google.golang.org/grpc` unary server/client interceptors, `metadata.MD` propagation, `status.Error` mapping from `apperr`.
6. **Commands executed**:
   - `git merge --ff-only origin/ep09`, `go mod download`
   - `buf lint` (with writable `BUF_CACHE_DIR`), `go vet ./...`, `make test TESTFLAGS="-v"`
   - Live `grpcurl -plaintext localhost:9081 list` and `grpcurl -plaintext localhost:9081 grpc.health.v1.Health/Check`
7. **Tests performed**: `TestGRPCAuth` (no token, bad token, valid token) and `TestGRPCErrors` passed; `grpcurl` listed `wallet.v1.WalletService` and confirmed `SERVING` health status.
8. **Common errors & solutions**: `buf lint` needed `BUF_CACHE_DIR` pointing inside a writable directory in the sandbox.
9. **Relevant interview questions**: Why enforce client-side gRPC deadlines on every hop? How does `grpcx` prevent internal Postgres errors from leaking to gRPC callers?
10. **Git commit hash**: `4fe2802` (`4fe2802e759c11276159f329d7c0250b9525a863`)
