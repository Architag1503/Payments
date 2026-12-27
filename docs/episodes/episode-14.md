# Episode 14 — Observability

1. **What was implemented**: Added OpenTelemetry tracing across HTTP (`otelhttp`), gRPC (`otelgrpc`), PostgreSQL (`pgx` tracer), and asynchronous outbox->NATS hops (`trace_context` DB columns + `telemetry.Carry`), Prometheus metrics (`httpx.Observe`, `outbox.RegisterMetrics`, `transfer/metrics.go`), Grafana provisioning & dashboard (`deploy/grafana/`), and `jaeger`, `prometheus`, `grafana` services in `docker-compose.yml`.
2. **Why the feature is required**: Enables pinpointing latency bottlenecks, errors, and causal execution across synchronous RPCs and asynchronous NATS event boundaries.
3. **Architecture & design decisions**:
   - Gateway uses `otelhttp.WithPublicEndpointFn` so untrusted clients get linked traces rather than dictating sampling.
   - `outbox` stores `otel.propagation.MapCarrier` (`000006_trace_context` in `wallet`, `000003_trace_context` in `transfer`) so `outbox.Relay` stitches async consumer spans back to the parent saga trace.
   - `logging/context.go` extracts `trace_id` and `span_id` into `slog` records automatically.
4. **Important files**:
   - `internal/platform/telemetry/{telemetry,carry}.go`, `internal/platform/httpx/observe.go`, `internal/platform/postgres/tracing.go`, `internal/platform/outbox/metrics.go`
   - `deploy/prometheus/prometheus.yml`, `deploy/grafana/dashboards/payments.json`, `db/*/migrations/*trace_context*`
5. **Important Go concepts**: `otel.SetTextMapPropagator`, `propagation.MapCarrier` custom sqlc column override, Prometheus `HistogramVec`/`GaugeFunc`.
6. **Commands executed**:
   - `git merge --ff-only origin/ep14`, `go mod download`, `docker compose up -d --wait`, `make migrate-up` (`wallet` v6), `make SERVICE=transfer migrate-up` (`transfer` v3), `go vet ./...`, `make test`
7. **Tests performed**: Verified Prometheus `Ready`, Grafana `/api/health` (`13.2.6`), Jaeger `:16686` (`200`), and full test suite including updated `TestRelay` trace-context assertions passed.
8. **Common errors & solutions**: Grafana takes a couple seconds after container start to open HTTP port `3000`; retrying after startup succeeded cleanly.
9. **Relevant interview questions**: Why store `trace_context` in the outbox table? Why use `WithPublicEndpointFn` at the API gateway?
10. **Git commit hash**: `95b106c` (`95b106c607297ba693e74d374f63ad017ace5f4c`)
