# 12 — Kubernetes and Helm

## Local Cluster (`deploy/kind/cluster.yaml`, `deploy/kind/infra.yaml`)
- **Cluster (`payments`)**: 3 `kind` nodes (`payments-control-plane` + `payments-worker` + `payments-worker2`) mapping `127.0.0.1:8080` to gateway NodePort `30080`.
- **In-cluster Infra (`infra.yaml`)**: `postgres` & `nats` StatefulSets (PVCs via `local-path`), `redis` & `mailpit` Deployments, plus `NetworkPolicy/infra` restricting Postgres/Redis/NATS ingress solely to pods labeled `app.kubernetes.io/part-of: payments`.

## Helm Chart (`deploy/helm/payments`)
One DRY chart drives all 6 services via `.Values.services`:
- `templates/configmap.yaml`: Per-service ConfigMap (`APP_ENV`, `LOG_FORMAT`, `*_DRAIN_DELAY`, service URLs) checksummed into pod annotations (`checksum/env`) to trigger rollouts on config edits.
- `templates/migrate-job.yaml` *(added in `57c0c8c`)*: Single-pod `helm.sh/hook: pre-install,pre-upgrade` Jobs running `-migrate` as `*_owner` before Deployments start.
  - **Why**: Running `-migrate` inside multi-replica `Deployment` `initContainers` caused an AB-BA PostgreSQL deadlock between `pg_advisory_lock` (Replica 2) and `CREATE INDEX CONCURRENTLY` (`000010_entries_by_time`, Replica 1). Moving migrations to pre-upgrade Jobs prevents concurrent migration races and keeps HPA pod startup fast.
- `templates/deployment.yaml`: Non-root Distroless pods (`runAsUser: 65532`, `readOnlyRootFilesystem: true`, `capabilities: {drop: [ALL]}`), `GOMEMLIMIT` from memory limits, `startupProbe`/`livenessProbe`/`readinessProbe`, `maxUnavailable: 0` rolling updates, `topologySpreadConstraints`.
- `templates/service.yaml`: ClusterIP services, `wallet-grpc` headless service (`clusterIP: None`) for client-side gRPC round-robin balancing, and `gateway-public` (`NodePort 30080` in `values-kind.yaml`).
- `templates/hpa.yaml` & `templates/pdb.yaml`: CPU HPA (`2`–`4` replicas at `70%`) for `wallet` and `PodDisruptionBudget` (`maxUnavailable: 1`) across all services.
