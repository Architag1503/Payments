# Episode 08 — Authentication and JWT

1. **What was implemented**: Built the `auth` microservice (`cmd/auth`, `db/auth`, `internal/auth`), Argon2id password hashing (`password.go`), Ed25519 (`EdDSA`) access token signer (`tokens.go`) and verifier (`internal/platform/authn`), rotating refresh tokens with reuse-triggered family revocation (`service.go`), and `Makefile keys` generation.
2. **Why the feature is required**: Secures API access with asymmetric JWTs (allowing downstream services to verify tokens offline without sharing signing secrets) and detects stolen refresh tokens immediately.
3. **Architecture & design decisions**:
   - **Argon2id** (`t=2, m=64MiB, p=1`) with constant-time comparison (`subtle.ConstantTimeCompare`).
   - **EdDSA (Ed25519)** asymmetric JWTs: `auth` holds `auth_ed25519.pem`, all other services load `auth_ed25519.pub.pem`. Verifier pins `jwt.WithValidMethods([]string{"EdDSA"})`, audience, and required `exp` claim.
   - **Refresh token families**: Refreshing marks the old token `replaced_by` a new token; presenting an already-rotated token revokes the entire `family_id`.
4. **Important files**:
   - `cmd/auth/{main,config}.go`, `db/auth/migrations/000001_users` & `000002_refresh_tokens`
   - `internal/auth/{password,tokens,service,http}.go` and `*_test.go`
   - `internal/platform/authn/authn.go`
5. **Important Go concepts**: `crypto/ed25519`, `crypto/subtle`, `golang-jwt/jwt/v5` parser options preventing `alg:none` and HMAC key-confusion attacks.
6. **Commands executed**:
   - `git merge --ff-only origin/ep08`, `go mod download`
   - `make keys` (via Git OpenSSL `3.2.1` into gitignored `secrets/`)
   - `make SERVICE=auth migrate-up`, `go vet ./...`, `make test TESTFLAGS="-v"`
7. **Tests performed**: `TestPassword` (5 subtests), `TestAccessToken` (9 subtests including `alg_none` & `HS256` key-confusion), `TestLogin`, `TestRefreshRotation`, `TestRefreshReuse` (verified family revocation while leaving sibling sessions active) all passed.
8. **Common errors & solutions**: Windows sandbox blocked MSYS2 `openssl.exe`; ran `make keys` outside sandbox with `C:\Program Files\Git\usr\bin` on `PATH`.
9. **Relevant interview questions**: Why choose EdDSA over HS256 for microservices? How does refresh token family revocation stop token theft?
10. **Git commit hash**: `b0bfb00` (`b0bfb000c09a00634e8c6677d5a1b1fbb2818fa7`)
