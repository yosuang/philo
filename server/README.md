# Philo server

Go 1.27.3 backend for Philo. The server runs against PostgreSQL with `pgvector` for Cloud deployments and pure-Go SQLite (`WAL` + `FTS5`) for Local Server deployments.

## Run locally with SQLite

```bash
PHILO_DATA_DIR=/tmp/philo-local go run .
curl -s http://127.0.0.1:8080/v1/health
```

When `PHILO_DATABASE_URL` is unset and `PHILO_DATA_DIR` is set, the server stores `philo.db` (`0600`) and `vault.key` (`0600`) inside `PHILO_DATA_DIR`.

## Run with Docker Compose and PostgreSQL

```bash
export PHILO_VAULT_KEY="$(openssl rand -hex 32)"
docker compose up --build
```

PostgreSQL listens on `127.0.0.1:5432` using `pgvector/pgvector:pg17`, and the server listens on `127.0.0.1:8080`.

## Environment variables

| Variable | Default | Description |
| --- | --- | --- |
| `PHILO_DATABASE_URL` | derived from `PHILO_DATA_DIR` | `postgres://`, `postgresql://`, `sqlite://`, or `file:` DSN |
| `PHILO_DATA_DIR` | empty | Local data directory for SQLite (`philo.db`) and `vault.key` |
| `PHILO_HTTP_ADDR` | `127.0.0.1:8080` | HTTP listen address |
| `PHILO_AUTH_CREDENTIALS` | empty | Comma-separated `token\|actor\|owner` bearer credentials |
| `PHILO_VAULT_KEY` | required on `postgres` | 64-character hex AES-256-GCM master key (32 bytes) |
| `PHILO_ALLOWED_ORIGINS` | empty | Comma-separated exact WebSocket `Origin` values allowed in addition to empty `Origin` |

## Packages

- `internal/domain`: Branded IDs, typed errors, `Run` and `Approval` statecharts, monotonic `TaintSet`, vendor-neutral model/session/runtime/memory shapes, and `/memories/` path canonicalization.
- `internal/vault`: AES-256-GCM secret encryption with `(ownerID, secretID)` AAD binding.
- `internal/store`: Shared `Store` repository contract, RRF hybrid rank fusion, `sqlite` (WAL + FTS5 + IEEE-754 vector scan), `postgres` (`pgxpool` + `pgvector` + `tsvector`), and `storetest` conformance suite.
- `internal/auth`, `internal/config`, `internal/events`, `internal/hub`, `internal/idempotency`: Constant-time bearer token auth, fail-closed environment config, WebSocket hub origin enforcement, and canonical JSON SHA-256 payload hashing.

## Test and benchmark

```bash
CGO_ENABLED=0 go vet ./...
CGO_ENABLED=0 go test -race -count=1 ./...
CGO_ENABLED=0 go test -bench=. -benchmem ./internal/store/sqlite
```

Set `PHILO_TEST_DATABASE_URL` to run `storetest.Run` against a live PostgreSQL + `pgvector` instance in `internal/store/postgres`.
