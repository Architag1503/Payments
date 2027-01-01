# Milestone 4 Deterministic Sandbox Scenarios (A–G)

All seven scenarios are implemented and verified both in automated container integration tests (`TestMilestone4SandboxScenariosAtoG` in [`internal/checkout/routing_integration_test.go`](../../internal/checkout/routing_integration_test.go)) and live against the 6-service Docker Compose stack via [`scripts/milestone4-demo.ps1`](../../scripts/milestone4-demo.ps1).

---

## Scenario Matrix & Observed Execution

| Scenario | Trigger / Fault Setup | Expected Behavior | Observed Live Result (`scripts/milestone4-demo.ps1`) |
|---|---|---|---|
| **A — Normal Routing** | `sandbox_a` (Priority 1) and `sandbox_b` (Priority 2) healthy; `INR`/`card`/`IN` | `sandbox_a` selected, `sandbox_c` excluded (`INR` unsupported), settled once | `status=SUCCEEDED provider=sandbox_a attempts=1` |
| **B — Provider Failover** | `sandbox_a: unavailable`, `sandbox_b: success` | `sandbox_a` fails safely without charge; failover creates linked decision & routes to `sandbox_b` with distinct idempotency key; wallet credited once | `status=SUCCEEDED provider=sandbox_b attempts=2` |
| **C — Circuit Breaker Opens** | 3 infrastructure failures (`unavailable`/`timeout`) within 60s window on `sandbox_a` | `sandbox_a` transitions `CLOSED -> OPEN`; new traffic skips `sandbox_a` (`Calls()` unchanged) and routes directly to `sandbox_b` | `sandbox_a_circuit=OPEN routed_provider=sandbox_b attempts=1` |
| **D — Provider Recovery** | `open_duration=6s` elapses (`OPEN -> HALF_OPEN`), followed by 2 probe successes | Limited probes allowed (`half_open_max_probes=2`); 2 successes transition `HALF_OPEN -> CLOSED` | `sandbox_a_circuit_after_recovery=CLOSED` |
| **E — Cost-Aware Routing** | Verified test fee schedules (`sandbox_a`: 250 bps + 500; `sandbox_b`: 110 bps + 100); `cost` policy active | `sandbox_b` selected with exact `estimated_cost_minor` breakdown in `routing_decisions` | `cost_selected_provider=sandbox_b status=SUCCEEDED` |
| **F — Unknown Outcome** | `sandbox_a: ambiguous_timeout` (`ErrAmbiguousOutcome`) | Attempt stored as `unknown`; payment stays `PROCESSING` (`failure_code=ambiguous_outcome`); `sandbox_b` **not** invoked; resolved via `VerifyPayment` (or signed webhook) once | `initial_status=PROCESSING failure_code=ambiguous_outcome provider=sandbox_a` → `after_verify_status=SUCCEEDED provider=sandbox_a` |
| **G — No Eligible Providers** | All `card`-supporting providers disabled | Request rejected cleanly with `422 no_eligible_provider`; zero ledger movement | `http_status=422 error_code=no_eligible_provider`; final balance = `900000 INR` (`9 * 100000`) |

### Additional Live Webhook Settlement Verification
- Created a `PENDING` payment via `sandbox_a` (`150000` INR minor units), signed a `payment.succeeded` payload using `sandbox_a`'s Standard-Webhooks HMAC secret, and posted to `POST /v1/webhooks/providers/sandbox_a`.
- `webhook` verified the signature (`received=True, duplicate=False`), dispatched over NATS RPC `wallet.internal.provider_events.v1` to `wallet`, settled `SUCCEEDED` into the merchant wallet (`wallet_balance=150000`), and `reconcile` reported `{"checks": 8, "discrepancies": []}`.
