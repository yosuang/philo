#!/usr/bin/env bash
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
MISE_GO="${HOME}/.local/share/mise/installs/go/1.27.3/bin/go"

resolve_go() {
  if command -v go >/dev/null 2>&1; then
    local path_go
    path_go="$(command -v go)"
    if "$path_go" version 2>/dev/null | grep -q 'go1\.27\.'; then
      printf '%s\n' "$path_go"
      return 0
    fi
  fi
  if [[ -x "$MISE_GO" ]]; then
    printf '%s\n' "$MISE_GO"
    return 0
  fi
  if command -v go >/dev/null 2>&1; then
    command -v go
    return 0
  fi
  printf 'error: Go 1.27.3 toolchain not found on PATH or at %s\n' "$MISE_GO" >&2
  exit 1
}

GO_BIN="$(resolve_go)"
export PATH="$(dirname "$GO_BIN"):${PATH}"

printf '==> Using Go toolchain: %s (%s)\n' "$GO_BIN" "$("$GO_BIN" version)"
printf '==> Running Philo pass^5 reliability suite (4 scenarios x 5 isolated trials = 20 runs)...\n\n'

CGO_ENABLED=0 "$GO_BIN" -C "$REPO_ROOT/server" test -v -count=1 -run TestPassPowerFiveReliabilitySuite ./internal/eval
