# Philo desktop

Philo desktop is a native Rust NSH client for `philo-server`. The desktop binary renders the three-column interface and syncs all state over `/v1/*` HTTP routes and the `/v1/events` WebSocket stream. It holds no local database, writes no local session files, and never spawns a background server process on its own.

## Requirements

- Rust 1.97 or newer with Cargo on `PATH`.
- macOS 14 or newer with Xcode Command Line Tools, or Linux with GTK 4.14, Pango, PangoCairo, and `pkg-config`.
- A reachable Cloud or Local `philo-server` URL and an actor bearer token.

## Run the client

Use `mise run dev` or `scripts/dev.sh` when you want to connect to an existing Cloud or Local server. Set `PHILO_SERVER_URL` and `PHILO_ACTOR_TOKEN` in your shell, or enter them inside **Settings**.

```bash
PHILO_SERVER_URL=https://api.philo.sh PHILO_ACTOR_TOKEN=your-token bash scripts/dev.sh
```

The window persists only `serverUrl` and `appearance` in NSH storage. The bearer token stays in memory only. Pressing **Disconnect** in **Settings** closes the event socket and clears the bearer token from memory.

## Run the local stack

Use `mise run stack` or `scripts/dev.sh stack` to run a local server and the desktop client together with zero Docker or Postgres setup.

```bash
bash scripts/dev.sh stack
```

The stack command creates `.philo-dev-data` with mode `0700`, loads or generates a matching credential pair in `.env.local` with mode `0600`, starts `philo-server` on `127.0.0.1:8080` backed by SQLite, waits for `GET /v1/health`, launches the desktop window, and stops the server process group when the window exits.

## Interface layout

- The left sidebar lists your bots from `GET /v1/agents`, filters them by search query, opens the **New bot** form, and shows a live connection badge for **Cloud**, **Local server**, or **Disconnected**.
- The center column renders the virtualized conversation thread, live `message.delta` streaming, inline non-blocking **Approval** cards, the **New bot** and **Edit bot** forms, and **Settings**. Pending approvals never lock the message composer.
- The right **Details** drawer shows session taint badges, WebSocket sync status, configured sandbox and coding hand drivers, live hand tasks, tool and thinking activity, `/memories/` files, and session timers.

## Configure model endpoints

Open **Settings** to register standard `anthropic-messages`, `openai-responses`, or `openai-chat` endpoints. When you enter an API key, the client stores it encrypted on the server via `PUT /v1/secrets/{id}` and references only `apiKeySecretId` on the endpoint record. Press **Discover models** on an endpoint to query `GET /v1/model-endpoints/{id}/models` and bind `brain.primary` with one click.

## Run the tests

Run the unit and contract suite with Cargo:

```bash
cargo test --manifest-path desktop/Cargo.toml --lib
```

Run the live server sync and snapshot benchmark integration test against a real `philo-server` binary:

```bash
cargo test --manifest-path desktop/Cargo.toml --test live_sync
```
