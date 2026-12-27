# Episode 23 — Kubernetes Deployment with Helm

1. **What was implemented**: Added `deploy/kind/{cluster,infra}.yaml`, full Helm chart `deploy/helm/payments` (`Chart.yaml`, `values.yaml`, `values-kind.yaml`, `templates/{_helpers.tpl,configmap,deployment,service,hpa,pdb}.yaml`), graceful draining adjustments (`natsx.go`, `grpcx/interceptors.go`, `consume.go`, `fanout.go`), and our Helm fix commit (`57c0c8c`) extracting `-migrate` into single-pod `pre-install,pre-upgrade` Jobs (`templates/migrate-job.yaml`).
2. **Why the feature is required**: Runs all 6 microservices across multi-node Kubernetes with rolling zero-downtime updates, ConfigMap/Secret separation, network policies, PDBs, and CPU autoscaling.
3. **Architecture & design decisions**:
   - `wallet-grpc` uses a headless Service (`clusterIP: None`) so gRPC clients balance across ready `wallet` pod IPs.
   - `NetworkPolicy/infra` restricts `postgres`, `redis`, and `nats` access to pods labeled `app.kubernetes.io/part-of: payments`.
   - `migrate-job.yaml` runs schema migrations once per release before pods start (`pre-install,pre-upgrade` hook).
4. **Important files**:
   - `deploy/kind/{cluster,infra}.yaml`
   - `deploy/helm/payments/{Chart,values,values-kind}.yaml` & `templates/{deployment,migrate-job,service,configmap,hpa,pdb,_helpers.tpl}`
5. **Important Go concepts**: Graceful connection draining (`grpc.GracefulStop`, `nats.Drain`, `DRAIN_DELAY`), `GOMEMLIMIT` awareness.
6. **Commands executed**:
   - `git merge --ff-only origin/ep23`, `helm lint`, `go vet ./...`, `make test`
   - `kind create cluster --config deploy/kind/cluster.yaml`, applied `postgres-init`, `infra.yaml`, `k8s-secrets`
   - Built & loaded all 6 images (`payments/<svc>:ca16964`), `helm upgrade --install payments ... --wait --timeout 5m`
   - Tested live E2E transfer on `http://127.0.0.1:8080` (`state=completed`, Alice `7500`, Bob `2500`, 2 Mailpit emails)
   - Committed `fix(episode-23): run Helm migrations as single-pod pre-upgrade Jobs` (`57c0c8c`).
7. **Tests performed**: `helm lint` (`0` failed); all 5 pre-install migration Jobs `Completed`; all 12 pods across 6 services `1/1 Running` (`0` restarts); live NodePort transfer & Mailpit notification verified.
8. **Common errors & solutions**: Original `deployment.yaml` `initContainers: migrate` deadlocked Postgres (`pg_advisory_lock` in Replica 2 vs `CREATE INDEX CONCURRENTLY` in Replica 1 -> `Dirty database version 10`); fixed by moving migrations into `templates/migrate-job.yaml` (`57c0c8c`). Deleted temporary `payments` kind cluster afterward so Docker Compose could bind port `8080` for Episode 24.
9. **Relevant interview questions**: Why is `initContainers` unsafe for `CREATE INDEX CONCURRENTLY` migrations in multi-replica Deployments? Why does gRPC need a headless Kubernetes Service (`clusterIP: None`)?
10. **Git commit hashes**: `ca16964` (upstream Ep 23) and `57c0c8c` (Helm migration-Job fix)
