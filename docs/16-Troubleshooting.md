# 16 — Troubleshooting Guide

Real issues encountered and resolved while building and verifying Episodes 01–24 on Windows 11 + Docker Desktop:

## 1. Episode 05: `000002_wallets.up.sql` fails with duplicate `(bank, USD)`
- **Symptom**: `pq: could not create unique index "accounts_system_name_currency_idx", Key (name, currency)=(bank, USD) is duplicated`.
- **Cause**: Episodes 03–04 integration tests ran against the shared local `wallet` DB, inserting multiple `bank`/`alice`/`bob` accounts with `owner_id IS NULL`. Migration 2 treats `owner_id IS NULL` rows as unique system accounts.
- **Solution**: Reset the test DB down to clean state (`migrate force 1`, `make migrate-down`, `make migrate-up`) before running Episode 05 (resolved permanently in Episode 15 via isolated Testcontainers).

## 2. Episode 10: `ratelimit.lua` fails with `Wrong number of args calling Redis command`
- **Symptom**: `TestLimiter` and `TestLimiterIsAtomic` fail with `@user_script: 22: Wrong number of args calling Redis command From Lua script`.
- **Cause**: A legacy Windows `Redis` service (`v3.0.504`) listening on `0.0.0.0:6379` intercepts `localhost:6379` ahead of Docker `payments-redis` (`8.12.2`). Redis 3.0 does not support multi-field `HSET key f1 v1 f2 v2`.
- **Solution**: Keep `redis:6379` intact inside Docker Compose networking and add a gitignored `docker-compose.override.yml` using `!override` to expose Docker Redis 8 on `127.0.0.1:6380:6379`, setting `REDIS_TEST_URL=redis://localhost:6380/1` and host Redis URLs in `.env` to `:6380`.

## 3. Episode 15: `go test -race` fails with `Illegal System DLL Relocation`
- **Symptom**: `cgo: exec gcc: fork/exec C:\MinGW\bin\gcc.exe: {Illegal System DLL Relocation}` (same for legacy 32-bit `GnuWin32\bin\make.exe`).
- **Cause**: 32-bit legacy `MinGW` / `GnuWin32` binaries fail under Windows ASLR/sandbox when invoked by 64-bit Go.
- **Solution**: Use 64-bit `ezwinports.make` (`v4.4.1`) and prepend 64-bit MSYS2 UCRT64 `C:\msys64\ucrt64\bin` (`gcc 16.2.0`) ahead of `C:\MinGW\bin` in `PATH`.

## 4. Episode 23: Helm `wallet` Deployment pods stuck in `Init:CrashLoopBackOff` (`Dirty database version 10`)
- **Symptom**: `helm upgrade --install --wait` times out with `migrate: Dirty database version 10` and `INVALID` `entries_account_id_created_at_idx`.
- **Cause**: `deployment.yaml` ran `-migrate` in `initContainers` across 2 `wallet` replicas simultaneously. Postgres logs revealed an AB-BA deadlock: Replica 1 held `pg_advisory_lock` while running `000010` (`CREATE INDEX CONCURRENTLY`), waiting on Replica 2's `virtualxid` held while Replica 2 blocked on `SELECT pg_advisory_lock($1)`.
- **Solution** (committed in `57c0c8c`): Moved `-migrate` out of `deployment.yaml` `initContainers` into single-pod Helm `pre-install,pre-upgrade` Jobs (`deploy/helm/payments/templates/migrate-job.yaml`). For step-by-step Job inspection, dirty `schema_migrations` recovery, and invalid concurrent index cleanup, see [12 — Kubernetes and Helm](12-Kubernetes-and-Helm.md#migration-execution-failure-handling--recovery).

## 5. Episode 24: `chaos/gameday.sh` fails under Windows Git `core.autocrlf=true`
- **Symptom**: `sh chaos/gameday.sh` fails on `set -eu\r` if checked out with CRLF line endings.
- **Solution**: Added `.gitattributes` enforcing `*.sh text eol=lf` so shell scripts preserve Unix LF endings on Windows.
