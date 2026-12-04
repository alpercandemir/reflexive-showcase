#!/usr/bin/env bash
set -euo pipefail

# Local reproduction of the GitHub Actions `verify-main-baseline` job.
# Unconditionally overlays BASE_REF's untouched protected tests, contracts,
# architecture checks, dependency lockfiles, and DB role init into a clean
# temporary git worktree, re-applies base DB role permissions, then runs
# go test directly against the candidate code.

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

BASE_REF="${1:-main}"
CANDIDATE_REF="${2:-HEAD}"

BASE_SHA="$(git rev-parse "${BASE_REF}")"
CANDIDATE_SHA="$(git rev-parse "${CANDIDATE_REF}")"

WORKTREE_DIR="$(mktemp -d "${TMPDIR:-/tmp}/reflexive-baseline.XXXXXX")"
cleanup() {
  git worktree remove --force "$WORKTREE_DIR" >/dev/null 2>&1 || rm -rf "$WORKTREE_DIR"
}
trap cleanup EXIT

git worktree add --detach "$WORKTREE_DIR" "$CANDIDATE_SHA" >/dev/null

BASELINE_PATHS=(
  "tests/protected"
  "tests/architecture"
  "contracts"
  "go.mod"
  "go.sum"
  "db/init/00_roles.sql"
)

echo "==> Overlaying untouched baseline from ${BASE_REF} (${BASE_SHA:0:7}) onto candidate ${CANDIDATE_REF} (${CANDIDATE_SHA:0:7})"
for p in "${BASELINE_PATHS[@]}"; do
  if git cat-file -e "${BASE_SHA}:${p}" 2>/dev/null; then
    rm -rf -- "${WORKTREE_DIR}/${p}"
    git -C "$WORKTREE_DIR" checkout "${BASE_SHA}" -- "${p}"
  fi
done

# Reset schemas cleanly and re-apply base DB role grants inside the local disposable container
# so local baseline verification mirrors a fresh GitHub Actions PostgreSQL service container.
if [ -f "${WORKTREE_DIR}/db/init/00_roles.sql" ] && docker ps --format '{{.Names}}' | grep -qx 'reflexive-showcase-postgres'; then
  docker exec -i reflexive-showcase-postgres psql -v ON_ERROR_STOP=1 -U postgres -d reflexive_showcase -c "DROP SCHEMA IF EXISTS orders, payments CASCADE;" >/dev/null
  docker exec -i reflexive-showcase-postgres psql -v ON_ERROR_STOP=1 -U postgres -d reflexive_showcase < "${WORKTREE_DIR}/db/init/00_roles.sql" >/dev/null
fi

export DATABASE_HOST="${DATABASE_HOST:-127.0.0.1}"
export DATABASE_PORT="${DATABASE_PORT:-5439}"

echo "==> Running base-revision architecture and protected suites directly via go test"
(
  cd "$WORKTREE_DIR"
  go test -race -count=1 ./tests/architecture/... ./tests/protected/...
)

echo "PASS: Candidate ${CANDIDATE_SHA:0:7} passed untouched ${BASE_REF} (${BASE_SHA:0:7}) protected baseline."
