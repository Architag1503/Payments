# 10 — Observability

## Distributed Tracing (OpenTelemetry -> Jaeger)
- **Setup (`internal/platform/telemetry/telemetry.go`)**: Configured via `OTEL_EXPORTER_OTLP_ENDPOINT` (`http://jaeger:4318` in Compose). Uses W3C `TraceContext` + `Baggage` propagation, parent-based sampling (`1.0` in development, `0.1` in production).
- **End-to-End Trace Propagation**:
  - **Gateway edge**: `otelhttp.WithPublicEndpointFn` links untrusted external trace headers rather than letting external callers force sampling.
  - **HTTP upstream**: `otelhttp.NewTransport` propagates trace context to `auth`, `transfer`, `webhook`, and `wallet` REST.
  - **gRPC**: `otelgrpc.NewServerHandler()` and `otelgrpc.NewClientHandler()` trace RPC hops.
  - **PostgreSQL**: `internal/platform/postgres/tracing.go` wraps `pgxpool` tracer hooks.
  - **Outbox -> NATS -> Consumer**: `telemetry.Carry` serializes the span context into `outbox.trace_context` (`MapCarrier`) at commit time, and `outbox.Relay` injects it into NATS headers so `notification` / `webhook` consumer spans link back to the originating request trace.
- **Structured Logging (`internal/platform/logging/`)**: `slog` JSON logs automatically extract `request_id`, `trace_id`, and `span_id` from `context.Context`.

## Metrics & Dashboards (Prometheus + Grafana)
- **Prometheus (`deploy/prometheus/prometheus.yml`, `:9090`)**: Scrapes all 6 services (`/metrics` on `:9080`, `:8081`, `:8082`, `:8083`, `:8084`, `:8085`).
- **Custom Metrics**: HTTP latency histograms (`httpx.Observe`), `pgxpool` connection pool stats (`postgres.RegisterMetrics`), outbox pending gauges (`outbox.RegisterMetrics`), and transfer saga/risk metrics (`internal/transfer/metrics.go`).
- **Grafana (`:3000`)**: Auto-provisioned datasource & `Payments` dashboard (`deploy/grafana/dashboards/payments.json`, anonymous Admin enabled in local dev).
