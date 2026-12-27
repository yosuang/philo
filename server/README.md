# Philo server

Go 1.27 backend for Philo. One pure-Go binary built with `CGO_ENABLED=0` runs against PostgreSQL with `pgvector` for Cloud deployments and pure-Go SQLite with `WAL` and `FTS5` for Local Server deployments.

For detailed package layers, `depguard` rules, and codegen contracts, see [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md).

## Run locally with SQLite

```bash
export PHILO_DATA_DIR=/tmp/philo-local
export PHILO_AUTH_CREDENTIALS="dev-token|local-actor|local-owner"
go run ./cmd/philo-server
curl -s http://127.0.0.1:8080/v1/health
```

When `PHILO_DATABASE_URL` is unset and `PHILO_DATA_DIR` is set, the server stores `philo.db` with `0600` permissions, `vault.key` with `0600` permissions, and per-session sandboxes under `workspaces/` inside `PHILO_DATA_DIR`.

## Run with Docker Compose and PostgreSQL

```bash
# Start shared PostgreSQL (pgvector) dependency only
mise run up:deps

# Or run the full containerized stack (Postgres + philo-server)
export PHILO_VAULT_KEY="$(openssl rand -hex 32)"
export PHILO_AUTH_CREDENTIALS="dev-token|local-actor|local-owner"
docker compose --profile app up --build
```

## Environment variables

See [.env.example](.env.example) for the complete list, including `*_FILE` secret file injection (`PHILO_DATABASE_URL_FILE`, `PHILO_VAULT_KEY_FILE`, `PHILO_AUTH_CREDENTIALS_FILE`), `PHILO_LOG_LEVEL`, `PHILO_LOG_FORMAT`, and `PHILO_SHUTDOWN_TIMEOUT_SEC`.

## Architecture

- `cmd/philo-server` is the composition root with LIFO graceful shutdown (`Echo → Runtime → Events Hub → Store`).
- `api/` holds `openapi.yaml` (single source of truth), `oapi-codegen` configs, and zero-drift tests (`go generate ./api`).
- `pkg/protocol` holds shared HTTP/WS wire DTOs (`types.gen.go`), error codes, and WebSocket frame types.
- `migrations/{postgres,sqlite}/` holds embedded `goose` SQL migrations (`00001_init.sql` + `00002_memory_chunks.sql`).
- `internal/` enforces a strict 4-layer DAG guarded by `.golangci.yml` `depguard`:
  - **Layer 0**: `config`, `domain`, `idempotency`
  - **Layer 1**: `telemetry`, `vault`, `auth`, `events`, `store` (`pgdb`/`sqlitedb` via `sqlc`), `policy`, `hands`, `llm`
  - **Layer 2**: `context`, `memory`, `runtime` (`Service` control plane + `Runtime` background executor)
  - **Layer 3**: `server` (Echo v5 transport, security/CORS/rate-limit/wide-event middleware, `/livez`, `/readyz`, `/openapi.yaml`, `/v1/*`)
- `e2e/` houses the Pass^5 reliability evaluation suite.

## Codegen, lint, and test

```bash
mise run gen            # Regenerate OpenAPI models/routes and dual-engine sqlc code
mise run check:go       # Run golangci-lint (depguard), sqlc diff, and unit tests
mise run e2e            # Run Pass^5 reliability suite (4 scenarios x 5 trials)
CGO_ENABLED=0 go test -bench=. -benchmem ./internal/store
```

Set `PHILO_TEST_DATABASE_URL` to run `storetest.Run` against a live PostgreSQL and `pgvector` instance.
