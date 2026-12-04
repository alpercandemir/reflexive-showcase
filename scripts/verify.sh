#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

export DATABASE_HOST="${DATABASE_HOST:-127.0.0.1}"
export DATABASE_PORT="${DATABASE_PORT:-5439}"

echo "==> [1/6] Formatting check (gofmt)"
UNFORMATTED="$(gofmt -l cmd internal tests)"
if [ -n "$UNFORMATTED" ]; then
  echo "FAIL: Unformatted Go files:"
  echo "$UNFORMATTED"
  exit 1
fi

echo "==> [2/6] Build & static analysis (go build, go vet)"
go build ./...
go vet ./...

echo "==> [3/6] Architecture, dependency allowlist, DB role & CI policy checks"
go test -race -count=1 ./tests/architecture/...

echo "==> [4/6] Unit tests (-race)"
go test -race -count=1 ./internal/...

echo "==> [5/6] Integration tests against disposable PostgreSQL (-race)"
go test -race -count=1 ./tests/integration/...

echo "==> [6/6] Protected baseline invariants & contracts (-race)"
go test -race -count=1 ./tests/protected/...

echo "PASS: Full verification suite succeeded at commit $(git rev-parse --short HEAD 2>/dev/null || echo 'uncommitted')"
