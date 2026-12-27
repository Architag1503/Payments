# Episode 04 — Configuration, Logging and Errors

1. **What was implemented**: Added `internal/platform/config` (accumulating all env errors at once), `internal/platform/logging` (`slog` text/JSON + context request IDs), `internal/platform/apperr` domain errors, `internal/platform/httpx` (JSON decoding with `DisallowUnknownFields` & `MaxBytesReader`, middleware chain, panic recovery, `X-Request-Id`, uniform JSON error mapping), and `cmd/wallet/config.go`.
2. **Why the feature is required**: Prevents silent misconfiguration, ensures every error returns safe non-leaking HTTP status codes, and enables log correlation via request IDs.
3. **Architecture & design decisions**: `config.Env` collects all missing/invalid environment variables and returns them together on startup (`os.Exit(2)`); `apperr` decouples domain errors from HTTP/gRPC transport layers; `httpx.Chain` composes middleware in predictable outer-to-inner order.
4. **Important files**:
   - `internal/platform/config/config.go` & `config_test.go`
   - `internal/platform/logging/logging.go` & `context.go`
   - `internal/platform/apperr/apperr.go`
   - `internal/platform/httpx/{errors,json,middleware,requestid}.go` and `*_test.go`
   - `cmd/wallet/config.go` & `.gitignore`
5. **Important Go concepts**: Custom `slog.Handler` wrapping to inject context attributes, `json.Decoder.DisallowUnknownFields`, `http.MaxBytesReader`, `recover()` middleware, middleware chaining.
6. **Commands executed**:
   - `git merge --ff-only origin/ep04`
   - `go vet ./...`, `make test TESTFLAGS="-v"`
   - Built `cmd/wallet`, tested `LOG_FORMAT=json` and `X-Request-Id: ep04-check-123` on `/readyz`.
7. **Tests performed**: `TestEnvReportsEveryProblem`, `TestError`, `TestDecodeJSON` (7 subtests), `TestRequestID`, `TestAccessLog`, `TestRecover`, `TestChainOrder`, plus all `internal/wallet` store tests passed.
8. **Common errors & solutions**: PowerShell `Invoke-WebRequest` without `$ProgressPreference='SilentlyContinue'` can hit a console progress buffer error in background tasks; use `Invoke-RestMethod` or disable progress UI.
9. **Relevant interview questions**: Why decode JSON with `DisallowUnknownFields` and a single-value trailing check? Why separate `apperr` codes from HTTP status codes?
10. **Git commit hash**: `32b45e6` (`32b45e680d00f32b3fa5cb57934e8a74714a4480`)
