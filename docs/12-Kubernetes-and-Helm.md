# 12 — Kubernetes and Helm

## Local Cluster (`deploy/kind/cluster.yaml`, `deploy/kind/infra.yaml`)
- **Cluster (`payments`)**: 3 `kind` nodes (`payments-control-plane` + `payments-worker` + `payments-worker2`) mapping `127.0.0.1:8080` to gateway NodePort `30080`.
- **In-cluster Infra (`infra.yaml`)**: `postgres` & `nats` StatefulSets (PVCs via `local-path`), `redis` & `mailpit` Deployments, plus `NetworkPolicy/infra` restricting Postgres/Redis/NATS ingress solely to pods labeled `app.kubernetes.io/part-of: payments`.

## Helm Chart (`deploy/helm/payments`)
One DRY chart drives all 6 services via `.Values.services` (for GHCR images published on `main`, pass `--set image.repository=ghcr.io/architag1503/payments --set image.tag=<git-sha>` to pull `ghcr.io/architag1503/payments/<service>:<git-sha>`):
- `templates/configmap.yaml`: Per-service ConfigMap (`APP_ENV`, `LOG_FORMAT`, `*_DRAIN_DELAY`, service URLs) checksummed into pod annotations (`checksum/env`) to trigger rollouts on config edits.
- `templates/migrate-job.yaml` *(added in `57c0c8c`)*: Single-pod `helm.sh/hook: pre-install,pre-upgrade` Jobs running `-migrate` as `*_owner` before Deployments start.
  - **Why**: Running `-migrate` inside multi-replica `Deployment` `initContainers` caused an AB-BA PostgreSQL deadlock between `pg_advisory_lock` (Replica 2) and `CREATE INDEX CONCURRENTLY` (`000010_entries_by_time`, Replica 1). Moving migrations to pre-upgrade Jobs prevents concurrent migration races and keeps HPA pod startup fast.
- `templates/deployment.yaml`: Non-root Distroless pods (`runAsUser: 65532`, `readOnlyRootFilesystem: true`, `capabilities: {drop: [ALL]}`), `GOMEMLIMIT` from memory limits, `startupProbe`/`livenessProbe`/`readinessProbe`, `maxUnavailable: 0` rolling updates, `topologySpreadConstraints`.
- `templates/service.yaml`: ClusterIP services, `wallet-grpc` headless service (`clusterIP: None`) for client-side gRPC round-robin balancing, and `gateway-public` (`NodePort 30080` in `values-kind.yaml`).
- `templates/hpa.yaml` & `templates/pdb.yaml`: CPU HPA (`2`–`4` replicas at `70%`) for `wallet` and `PodDisruptionBudget` (`maxUnavailable: 1`) across all services.

## Migration Execution, Failure Handling & Recovery
- **Execution order & locking**:
  1. `templates/migrate-job.yaml` runs a single-pod `Job` (`completions: 1`, `parallelism: 1`, `backoffLimit: 3`) per database service during `helm.sh/hook: pre-install,pre-upgrade`.
  2. Application `Deployment` pods (`templates/deployment.yaml`) have no migration `initContainers`, so replicas only start or roll out after the pre-install/pre-upgrade Jobs succeed, and HPA scale-outs (`2`–`4` replicas) never execute migrations.
  3. Database-level advisory locking via `golang-migrate` (`internal/platform/postgres/migrate.go`) remains active inside each migration run.
- **When a migration Job fails**:
  - `helm upgrade --install --wait` aborts before modifying `Deployment` pods, keeping existing replicas serving traffic.
  - Inspect Job status and logs:
    ```bash
    kubectl get jobs -l app.kubernetes.io/part-of=payments
    kubectl describe job wallet-migrate
    kubectl logs job/wallet-migrate
    ```
- **Recovering from a dirty migration or failed `CREATE INDEX CONCURRENTLY`**:
  1. Connect to PostgreSQL as the service's `*_owner` role (using the `owner-url` key from `<service>-db` Secret) and check `schema_migrations` (`SELECT version, dirty FROM schema_migrations;`).
  2. If `000010_entries_by_time` (or any `CONCURRENTLY` index migration) failed mid-build, check `pg_index` (`indisvalid = false`) and drop any invalid index:
     ```sql
     DROP INDEX CONCURRENTLY IF EXISTS entries_account_id_created_at_idx;
     ```
  3. Clear the dirty state back to the last clean version using `golang-migrate`:
     ```bash
     migrate -path db/<service>/migrations -database "$OWNER_URL" force <last_clean_version>
     ```
  4. Re-run `helm upgrade --install ...` (with `helm.sh/hook-delete-policy: before-hook-creation`, Helm deletes the failed hook Job and runs a fresh single-pod Job) or revert via `helm rollback payments <revision>` if a chart rollback is needed.

## Neon Database Secrets (`<service>-db`)
When deploying the Helm chart against managed Neon PostgreSQL instead of in-cluster Postgres (`deploy/kind/infra.yaml`), create one `<service>-db` Secret per service with both the pooled runtime URL (`url`) and direct migration owner URL (`owner-url`), leaving `values.yaml` and `ConfigMap`s free of credentials:

```bash
for s in wallet auth transfer notification webhook; do
  kubectl create secret generic "${s}-db" \
    --from-literal=url="$(neon connection-string production --database-name "${s}" --role-name "${s}_app" --pooled)" \
    --from-literal=owner-url="$(neon connection-string production --database-name "${s}" --role-name "${s}_owner")" \
    --dry-run=client -o yaml | kubectl apply -f -
done
```
