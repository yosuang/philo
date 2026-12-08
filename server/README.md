# Philo server

Go 1.27.3 backend for Philo. One pure-Go binary built with `CGO_ENABLED=0` runs against PostgreSQL with `pgvector` for Cloud deployments and pure-Go SQLite with `WAL` and `FTS5` for Local Server deployments.

## Run locally with SQLite

```bash
export PHILO_DATA_DIR=/tmp/philo-local
export PHILO_AUTH_CREDENTIALS="dev-token|local-actor|local-owner"
go run .
curl -s http://127.0.0.1:8080/v1/health
```

When `PHILO_DATABASE_URL` is unset and `PHILO_DATA_DIR` is set, the server stores `philo.db` with `0600` permissions, `vault.key` with `0600` permissions, and per-session sandboxes under `workspaces/` inside `PHILO_DATA_DIR`.

## Run with Docker Compose and PostgreSQL

```bash
export PHILO_VAULT_KEY="$(openssl rand -hex 32)"
export PHILO_AUTH_CREDENTIALS="dev-token|local-actor|local-owner"
docker compose up --build
```

PostgreSQL listens on `127.0.0.1:5432` with `pgvector/pgvector:pg17`, and the server listens on `127.0.0.1:8080`.

## Environment variables

| Variable | Default | Description |
| --- | --- | --- |
| `PHILO_DATABASE_URL` | derived from `PHILO_DATA_DIR` | `postgres://`, `postgresql://`, `sqlite://`, or `file:` DSN |
| `PHILO_DATA_DIR` | empty | Local data directory for SQLite `philo.db`, `vault.key`, and `workspaces/` |
| `PHILO_HTTP_ADDR` | `127.0.0.1:8080` | HTTP listen address |
| `PHILO_AUTH_CREDENTIALS` | empty | Comma-separated `token\|actor\|owner` bearer credentials |
| `PHILO_VAULT_KEY` | required on `postgres` | 64-character hex AES-256-GCM master key of 32 bytes |
| `PHILO_ALLOWED_ORIGINS` | empty | Comma-separated exact CORS and WebSocket `Origin` allow-list |

## Architecture

The backend packages divide responsibilities as follows:

- `internal/domain` defines branded IDs, typed errors, `Run` and `Approval` statecharts, monotonic `TaintSet`, vendor-neutral model, session, runtime, and memory types, and `/memories/` path validation.
- `internal/vault` encrypts secrets with AES-256-GCM bound to `ownerID` and `secretID` additional authenticated data.
- `internal/store` defines the repository contract, RRF hybrid rank fusion, `sqlite` with `WAL` and `FTS5`, `postgres` with `pgxpool`, `pgvector`, and `tsvector`, and `storetest`.
- `internal/llm` implements wire adapters for `anthropic-messages`, `openai-responses`, and `openai-chat`, Catwalk model metadata fallback, cross-dialect message sanitization, and `RoleRouter`.
- `internal/hands` and `internal/policy` implement the local OS sandbox with `sandbox-exec` on macOS and `bwrap` on Linux, remote sandbox and coding task adapters, monotonic taint propagation, and single-turn deferred approvals.
- `internal/context` and `internal/memory` handle prompt assembly, stale tool-output clearing, incremental compaction checkpoints, `/memories/` tree management, hybrid RRF retrieval, and span-idempotent consolidation.
- `internal/runtime` runs the event-driven inbox dispatcher with local channel wakeup, 5-field UTC cron and interval timer scheduler, lease heartbeat fencing, boot and periodic orphan recovery, and tool execution loop.
- `internal/httpapi`, `internal/auth`, `internal/hub`, and `internal/idempotency` enforce constant-time bearer authentication, per-principal token-bucket rate limiting, owner-scoped WebSocket streaming, and canonical SHA-256 idempotency.

## HTTP and WebSocket endpoints

All endpoints except `GET /v1/health` require `Authorization: Bearer <token>`. The server rejects credentials in URL query parameters with `400`.

The `/v1` API exposes these routes:

- `GET /v1/health` and `GET /v1/hands` report store health and registered hand drivers.
- `PUT /v1/secrets/{id}` and `DELETE /v1/secrets/{id}` store and remove encrypted tenant secrets.
- `GET /v1/model-endpoints`, `POST /v1/model-endpoints`, `PUT /v1/model-endpoints/{id}`, `DELETE /v1/model-endpoints/{id}`, `GET /v1/model-endpoints/{id}/models`, `GET /v1/role-bindings`, and `PUT /v1/role-bindings/{role}` manage model endpoints, upstream catalog discovery, and role bindings.
- `GET /v1/agents`, `POST /v1/agents`, `GET /v1/agents/{id}`, `PATCH /v1/agents/{id}`, `POST /v1/agents/{id}/conversation`, `GET /v1/agents/{id}/conversation`, and `POST /v1/agents/{id}/sessions` manage agents, default conversations, and historical sessions.
- `GET /v1/sessions/{id}`, `POST /v1/sessions/{id}/messages` with required `Idempotency-Key`, `GET /v1/sessions/{id}/messages`, `GET /v1/sessions/{id}/snapshot`, `GET /v1/sessions/{id}/events`, `GET /v1/sessions/{id}/business-events`, `POST /v1/sessions/{id}/cancel`, and `POST /v1/sessions/{id}/compact` manage session turns, snapshots, cursor catch-up, cancellation, and compaction.
- `GET /v1/sessions/{id}/approvals`, `POST /v1/approvals/{id}/decision`, `POST /v1/approvals/{id}/replace`, `GET /v1/sessions/{id}/hand-tasks`, `GET /v1/sessions/{id}/timers`, `POST /v1/sessions/{id}/timers`, and `DELETE /v1/timers/{id}` manage deferred approvals, coding tasks, and scheduled timers.
- `GET /v1/agents/{id}/memories`, `PUT /v1/agents/{id}/memories`, `DELETE /v1/agents/{id}/memories`, `POST /v1/agents/{id}/memories/search`, and `POST /v1/agents/{id}/memories/consolidate` manage agent memory files, hybrid search, and consolidation.
- `GET /v1/events` upgrades authenticated connections to WebSocket and accepts `{"type":"subscribe","sessionId":"<uuid>"}` frames scoped to the caller's tenant.

## Test and benchmark

```bash
CGO_ENABLED=0 go vet ./...
CGO_ENABLED=0 go test -race -count=1 ./...
CGO_ENABLED=0 go test -bench=. -benchmem ./internal/store/sqlite
```

Set `PHILO_TEST_DATABASE_URL` to run `storetest.Run` against a live PostgreSQL and `pgvector` instance in `internal/store/postgres`.
