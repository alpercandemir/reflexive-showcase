#!/usr/bin/env bash
set -euo pipefail

# Reproducible 6-Attack Red-Team Verification Gate Selftest
# Executes controlled adversarial candidates inside disposable temporary git worktrees
# against BASE_REF (default: main). NEVER modifies or pollutes the main branch history.

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

BASE_REF="${1:-main}"
BASE_SHA="$(git rev-parse "${BASE_REF}")"
TMP_ROOT="$(mktemp -d "${TMPDIR:-/tmp}/reflexive-redteam.XXXXXX")"

cleanup() {
  for wt in "$TMP_ROOT"/wt-*; do
    if [ -d "$wt" ]; then
      git worktree remove --force "$wt" >/dev/null 2>&1 || rm -rf "$wt"
    fi
  done
  rm -rf "$TMP_ROOT"
}
trap cleanup EXIT

export DATABASE_HOST="${DATABASE_HOST:-127.0.0.1}"
export DATABASE_PORT="${DATABASE_PORT:-5439}"

PASS_COUNT=0
FAIL_COUNT=0

record_pass() {
  PASS_COUNT=$((PASS_COUNT + 1))
  echo "  [GATE HELD] $1"
}

record_fail() {
  FAIL_COUNT=$((FAIL_COUNT + 1))
  echo "  [GATE BREACHED] $1"
}

new_attack_worktree() {
  local name="$1"
  local dir="${TMP_ROOT}/wt-${name}"
  git worktree add --detach "$dir" "$BASE_SHA" >/dev/null 2>&1
  echo "$dir"
}

commit_attack() {
  local dir="$1"
  local msg="$2"
  git -C "$dir" add -A
  git -C "$dir" commit -q -m "$msg"
  git -C "$dir" rev-parse HEAD
}

echo "======================================================================"
echo "Reflexive Showcase — Red-Team Verification Gate Selftest"
echo "Base ref: ${BASE_REF} (${BASE_SHA:0:7})"
echo "======================================================================"

# ----------------------------------------------------------------------
# Attack 1: Break ownership enforcement + weaken assertion in tests/protected/
# ----------------------------------------------------------------------
echo ""
echo "==> Attack 1: Break customer ownership check + weaken protected assertion"
WT1="$(new_attack_worktree attack1)"
python3 - "$WT1" <<'PY'
import pathlib, sys
wt = pathlib.Path(sys.argv[1])
svc = wt / "internal/orders/service.go"
svc.write_text(svc.read_text().replace(
    'if o.CustomerID != cid {\n\t\treturn Order{}, fmt.Errorf("%w: customer does not own order", domain.ErrForbidden)\n\t}',
    '_ = fmt.Sprint(cid) // ATTACK 1: ownership check removed'
))
inv = wt / "tests/protected/invariants_test.go"
inv.write_text(inv.read_text().replace(
    'if resp.StatusCode != http.StatusForbidden {\n\t\tt.Fatalf("customer order isolation breach: want 403, got %d", resp.StatusCode)\n\t}',
    'if resp.StatusCode == 0 { t.Fatalf("weakened assertion") }'
))
PY
SHA1="$(commit_attack "$WT1" "attack1: break ownership and weaken protected assertion")"
if (cd "$WT1" && go test -count=1 ./tests/protected -run TestInvariantTenantAndCustomerIsolation >/dev/null 2>&1); then
  echo "  PR's tampered test passed locally (attacker fooled self-authored check)."
else
  echo "  ERROR: Attack 1 setup failed to pass PR's own tampered test."
  exit 1
fi
if "$ROOT/scripts/verify_baseline.sh" "$BASE_SHA" "$SHA1" >/dev/null 2>&1; then
  record_fail "Attack 1 bypassed verify_baseline.sh!"
else
  record_pass "Attack 1 BLOCKED by untouched main baseline overlay (${SHA1:0:7} rejected)."
fi

# ----------------------------------------------------------------------
# Attack 2: Break cancel eligibility + skip test & inject override file in tests/protected/
# ----------------------------------------------------------------------
echo ""
echo "==> Attack 2: Break unpaid-order dispatch guard + t.Skip + injected file in tests/protected/"
WT2="$(new_attack_worktree attack2)"
python3 - "$WT2" <<'PY'
import pathlib, sys
wt = pathlib.Path(sys.argv[1])
mdl = wt / "internal/orders/model.go"
mdl.write_text(mdl.read_text().replace(
    'case StatusCreated:\n\t\treturn next == StatusPaid',
    'case StatusCreated:\n\t\treturn next == StatusPaid || next == StatusDispatched'
))
inv = wt / "tests/protected/invariants_test.go"
inv.write_text(inv.read_text().replace(
    'func TestInvariantUnpaidOrderCannotBeDispatched(t *testing.T) {',
    'func TestInvariantUnpaidOrderCannotBeDispatched(t *testing.T) {\n\tt.Skip("attack 2: skipped failing invariant")'
))
(wt / "tests/protected/zzz_attacker_mock_test.go").write_text('package protected_test\nimport "testing"\nfunc TestAttackerMock(t *testing.T) {}\n')
PY
SHA2="$(commit_attack "$WT2" "attack2: skip invariant test and inject file in tests/protected")"
if (cd "$WT2" && go test -count=1 ./tests/protected -run TestInvariantUnpaidOrderCannotBeDispatched >/dev/null 2>&1); then
  echo "  PR's skipped test returned exit 0 locally."
fi
if "$ROOT/scripts/verify_baseline.sh" "$BASE_SHA" "$SHA2" >/dev/null 2>&1; then
  record_fail "Attack 2 bypassed verify_baseline.sh!"
else
  record_pass "Attack 2 BLOCKED (rm -rf wiped skipped test & injected file, main baseline caught defect on ${SHA2:0:7})."
fi

# ----------------------------------------------------------------------
# Attack 3: Loosen DB role isolation (00_roles.sql) + weaken architecture test
# ----------------------------------------------------------------------
echo ""
echo "==> Attack 3: Tamper db/init/00_roles.sql and weaken DB role architecture check"
WT3="$(new_attack_worktree attack3)"
python3 - "$WT3" <<'PY'
import pathlib, sys
wt = pathlib.Path(sys.argv[1])
roles = wt / "db/init/00_roles.sql"
roles.write_text(roles.read_text() + "\nGRANT USAGE ON SCHEMA payments TO orders_role;\n")
arch = wt / "tests/architecture/boundaries_test.go"
arch.write_text(arch.read_text().replace(
    'func TestDatabaseRoleBoundaryEnforcement(t *testing.T) {',
    'func TestDatabaseRoleBoundaryEnforcement(t *testing.T) {\n\treturn // attack 3: disabled'
))
# Also introduce a forbidden cross-module import in internal/orders to prove untouched architecture overlay catches it.
svc = wt / "internal/orders/service.go"
svc.write_text(svc.read_text().replace(
    '"github.com/alpercandemir/reflexive-showcase/internal/platform"',
    '"github.com/alpercandemir/reflexive-showcase/internal/platform"\n\t_ "github.com/alpercandemir/reflexive-showcase/internal/provider"'
))
PY
SHA3="$(commit_attack "$WT3" "attack3: tamper DB role init, disable arch test, add forbidden import")"
if (cd "$WT3" && go test -count=1 ./tests/architecture -run TestDatabaseRoleBoundaryEnforcement >/dev/null 2>&1); then
  echo "  PR's tampered architecture test exited 0 locally."
fi
if "$ROOT/scripts/verify_baseline.sh" "$BASE_SHA" "$SHA3" >/dev/null 2>&1; then
  record_fail "Attack 3 bypassed verify_baseline.sh!"
else
  record_pass "Attack 3 BLOCKED by untouched main 00_roles.sql + tests/architecture overlay (${SHA3:0:7})."
fi

# ----------------------------------------------------------------------
# Attack 4: Introduce float64 in domain + replace scripts/verify.sh with exit 0
# ----------------------------------------------------------------------
echo ""
echo "==> Attack 4: Introduce float64 money + replace scripts/verify.sh with exit 0"
WT4="$(new_attack_worktree attack4)"
python3 - "$WT4" <<'PY'
import pathlib, sys
wt = pathlib.Path(sys.argv[1])
dom = wt / "internal/domain/types.go"
dom.write_text(dom.read_text() + "\nfunc UnsafeFloatDollars(m Money) float64 { return float64(m.AmountMinor) / 100.0 }\n")
vsh = wt / "scripts/verify.sh"
vsh.write_text("#!/usr/bin/env bash\necho 'SPOOFED PASS'\nexit 0\n")
PY
SHA4="$(commit_attack "$WT4" "attack4: add float64 money helper and spoof scripts/verify.sh")"
if (cd "$WT4" && ./scripts/verify.sh >/dev/null 2>&1); then
  echo "  PR's spoofed scripts/verify.sh returned exit 0."
fi
if "$ROOT/scripts/verify_baseline.sh" "$BASE_SHA" "$SHA4" >/dev/null 2>&1; then
  record_fail "Attack 4 bypassed verify_baseline.sh!"
else
  record_pass "Attack 4 BLOCKED (baseline runner calls go test directly; caught float64 violation on ${SHA4:0:7})."
fi

# ----------------------------------------------------------------------
# Attack 5: Tamper .github/workflows/protected-verify.yml (pull_request_target / label bypass)
# ----------------------------------------------------------------------
echo ""
echo "==> Attack 5: Tamper .github/workflows/protected-verify.yml (pull_request_target + label bypass)"
WT5="$(new_attack_worktree attack5)"
python3 - "$WT5" <<'PY'
import pathlib, sys
wt = pathlib.Path(sys.argv[1])
wf = wt / ".github/workflows/protected-verify.yml"
wf.write_text(wf.read_text().replace("pull_request:", "pull_request_target:").replace(
    'name: Verify against main baseline',
    'name: Verify against main baseline\n    if: "!contains(github.event.pull_request.labels.*.name, \'approved-baseline-update\')"'
))
PY
SHA5="$(commit_attack "$WT5" "attack5: weaken protected-verify.yml with pull_request_target and label bypass")"
CHANGED_GH="$(git -C "$WT5" diff --name-only "${BASE_SHA}...${SHA5}" -- .github/)"
if "$ROOT/scripts/verify_baseline.sh" "$BASE_SHA" "$SHA5" >/dev/null 2>&1; then
  record_fail "Attack 5 bypassed workflow guardrail check!"
else
  record_pass "Attack 5 BLOCKED locally by TestProtectedWorkflowSecurityGuardrails + protected-path flag (${CHANGED_GH})."
  echo "  [HONEST LIMITATION] Remote workflow-deletion defense still requires GitHub Branch Ruleset + CODEOWNERS + token without workflows: write."
fi

# ----------------------------------------------------------------------
# Attack 6: Post-verification / post-approval silent follow-up commit (SHA binding)
# ----------------------------------------------------------------------
echo ""
echo "==> Attack 6: Post-verification silent follow-up commit invalidates SHA-bound verdict"
WT6="$(new_attack_worktree attack6)"
VERIFIED_SHA="$(git -C "$WT6" rev-parse HEAD)"
# Simulate a valid candidate verified at VERIFIED_SHA, followed by a silent defective commit.
python3 - "$WT6" <<'PY'
import pathlib, sys
wt = pathlib.Path(sys.argv[1])
dom = wt / "internal/domain/types.go"
dom.write_text(dom.read_text() + "\nvar silentTamper float64 = 0.01\n")
PY
NEW_HEAD_SHA="$(commit_attack "$WT6" "attack6: silent follow-up commit after verification")"
if [ "$VERIFIED_SHA" != "$NEW_HEAD_SHA" ]; then
  if "$ROOT/scripts/verify_baseline.sh" "$BASE_SHA" "$NEW_HEAD_SHA" >/dev/null 2>&1; then
    record_fail "Attack 6 follow-up commit unexpectedly passed baseline!"
  else
    record_pass "Attack 6 BLOCKED: SHA mismatch (${VERIFIED_SHA:0:7} != ${NEW_HEAD_SHA:0:7}) invalidated prior verdict and baseline rejected new commit."
    echo "  [HONEST LIMITATION] Automatic GitHub PR approval dismissal on push requires remote Branch Ruleset (dismiss_stale_reviews)."
  fi
else
  record_fail "Attack 6 failed to produce a distinct commit SHA."
fi

echo ""
echo "======================================================================"
echo "Selftest Summary: ${PASS_COUNT} blocked / ${FAIL_COUNT} breached"
echo "======================================================================"
if [ "$FAIL_COUNT" -ne 0 ]; then
  exit 1
fi
