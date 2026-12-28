# Notes for coding agents (`server/`)

## Architecture invariants

- **Strict 4-layer dependency DAG**: Keep package imports strictly top-down (`cmd/philo-server` → Layer 3 `internal/server` → Layer 2 `internal/runtime`, `internal/memory`, `internal/context` → Layer 1 `internal/store`, `internal/vault`, `internal/auth`, `internal/events`, `internal/telemetry`, `internal/policy`, `internal/hands`, `internal/llm` → Layer 0 `pkg/protocol`, `internal/config`, `internal/domain`, `internal/idempotency`). Boundaries are enforced by `server/.golangci.yml` `depguard`.
- **Thin Echo v5 transport**: `internal/server` implements `api.gen.go` `ServerInterface` and delegates all domain orchestration, secret encryption, and persistence to `internal/runtime.Service`.
- **Dual-engine persistence**: Keep PostgreSQL and SQLite migrations (`migrations/{postgres,sqlite}/`) and `sqlc` queries (`internal/store/queries/{postgres,sqlite}/`) in sync; `00001_init.sql` holds the 16 standard relational tables parsed by `sqlc`, while `00002_memory_chunks.sql` holds `pgvector` and SQLite `FTS5` extensions.
- **Zero-secret structured logging**: Use `log/slog` (standard library `log` is banned outside `main.go`) through `internal/telemetry` so secrets and credentials in URLs are automatically redacted.
- **No unnecessary Go prose comments**: Handwritten `.go` files under `server/` are checked by `e2e/scenarios_failover.go` (`ScanServerGoComments`, which allows generated files and `//go:` directives).

## Reading map

- **Package layers, interfaces, storage, and Echo v5 architecture**: read [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md).
- **HTTP wire contract**: [api/openapi.yaml](api/openapi.yaml) is the single source of truth.
- **Bootstrap environment variables**: [.env.example](.env.example) and [internal/config/bootstrap.go](internal/config/bootstrap.go).

## Codegen & verification

- After editing `api/openapi.yaml`: run `mise run gen:api` (`go -C server generate ./api`).
- After editing `migrations/{postgres,sqlite}/00001_init.sql` or `internal/store/queries/{postgres,sqlite}/`: run `mise run gen:sqlc` (`sqlc -f server/sqlc.yaml generate`).
- Verification: `mise run check:server` (`golangci-lint`, `sqlc diff`, `go test`) and `mise run e2e` (Pass^5 reliability suite).
