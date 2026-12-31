# Philo desktop

Philo desktop is a native TSX NSH (`nsh 0.12.0`) client for `philo-server`. The desktop app renders the three-column interface in native system UI (AppKit on macOS, GTK4 on Linux, WinUI on Windows) and syncs all state over `/v1/*` HTTP routes and the `/v1/events` WebSocket stream. It holds no local database, writes no local session files, and never spawns a background server process on its own.

## Requirements

- [mise](https://mise.jdx.dev/) (installs `nsh 0.12.0`, Go, and Rust automatically via `.mise.toml`), or `nsh 0.12.0` + Rust/Cargo (required to build `nsh-icon` and `nsh-icon-lucide` native modules) on `PATH`.
- macOS 14 or newer with Xcode Command Line Tools, or Linux with GTK 4.14, Pango, PangoCairo, and `pkg-config`.
- A reachable Cloud or Local `philo-server` URL and an actor bearer token.

## Project structure

- `App.tsx` — Root entry component, window lifecycle (`keepMainWindow`), native menu bar (`setupAppMenu`), and initial `store.boot()`.
- `nsh.json` / `nsh.lock` — NSH manifest, least-privilege capabilities (`process.env`, `network`, `clipboard`, `openUrl`, `application`), and `nsh-icon` / `nsh-icon-lucide` dependencies.
- `theme.json` — Grok Bot Sand light & dark theme palette.
- `src/state/` — Wire types (`types.ts`), pure protocol decoders & helpers (`protocol.ts`), `/v1/*` HTTP + `/v1/events` WebSocket client (`client.ts`), reactive signal store (`store.ts`), and native application menu (`app-menu.ts`).
- `src/ui/` — Shared design tokens, theme helpers, Lucide & SVG bot icons, tooltips, controls, settings widgets, and markdown renderer.
- `src/pages/` — Shell layout (`Shell.tsx`), bot sidebar (`Sidebar.tsx`), virtualized chat thread & inline approvals (`ChatColumn.tsx`), create/edit bot form (`AgentForm.tsx`), details drawer (`DetailsDrawer.tsx`), and full-window settings (`SettingsShell.tsx`).
- `App.test.tsx` & `tests/` — Headless UI behavior tests, window lifecycle tests, pure protocol/store/menu unit tests, and the live `philo-server` integration & 200-message snapshot benchmark (`tests/live_sync.test.ts`).

## Run the client

Use `mise run dev` or `scripts/dev.sh` when you want to connect to an existing Cloud or Local server with NSH hot reload. Set `PHILO_SERVER_URL` and `PHILO_ACTOR_TOKEN` in your shell, or enter them inside **Settings**.

```bash
PHILO_SERVER_URL=https://api.philo.sh PHILO_ACTOR_TOKEN=your-token mise run dev
```

The window persists only `serverUrl` and `appearance` in NSH `Storage`. The bearer token stays in memory only. Pressing **Disconnect** in **Settings** closes the event socket and clears the bearer token from memory.

## Run the local stack

Use `mise run stack` or `scripts/dev.sh stack` to run a local server and the desktop client together with zero Docker or Postgres setup.

```bash
mise run stack
```

The stack command creates `.philo-dev-data` with mode `0700`, loads or generates a matching credential pair in `.env.local` with mode `0600`, starts `philo-server` on `127.0.0.1:8080` backed by SQLite, waits for `GET /v1/health`, launches the desktop window via `nsh dev`, and stops the server process group when the window exits.

## Interface layout

- The left sidebar lists your bots from `GET /v1/agents`, filters them by search query, opens the **New bot** form, and shows a live connection badge for **Cloud**, **Local server**, or **Disconnected**.
- The center column renders the virtualized conversation thread, live `message.delta` streaming, inline non-blocking **Approval** cards, the **New bot** and **Edit bot** forms, and **Settings**. Pending approvals never lock the message composer.
- The right **Details** drawer shows session taint badges, WebSocket sync status, configured sandbox and coding hand drivers, live hand tasks, tool and thinking activity, `/memories/` files, and session timers.

## Configure model endpoints

Open **Settings** to register standard `anthropic-messages`, `openai-responses`, or `openai-chat` endpoints. When you enter an API key, the client stores it encrypted on the server via `PUT /v1/secrets/{id}` and references only `apiKeySecretId` on the endpoint record. Press **Discover models** on an endpoint to query `GET /v1/model-endpoints/{id}/models` and bind `brain.primary` with one click.

## Build, type-check, and test

Run TypeScript type checking and the unit + headless UI test suite:

```bash
mise run check:desktop
```

Build the production NSH bundle:

```bash
mise run build:desktop
```

Run the live server sync and 200-message snapshot benchmark against a real `philo-server` binary:

```bash
mise run test:desktop:live
```
