# Remote GitHub Verification Status & Remaining Human Actions

## 1. Completed Live Remote GitHub Actions (Executed After Explicit Owner Authorization)

1. **Public GitHub repository created & pushed:** [`https://github.com/alpercandemir/reflexive-showcase`](https://github.com/alpercandemir/reflexive-showcase) (`main` at `1044f95` plus all iteration branches `iter-a`..`iter-f`, `iter-d-selftest/redteam-harness`, `docs/public-reference-and-evaluation`, and unmerged `experiment/iter-d-defective-race`).
2. **GitHub Branch Ruleset activated on `main`:** Ruleset [`#28753612`](https://github.com/alpercandemir/reflexive-showcase/rules/28753612) (`enforcement: active`, `bypass_actors: []`, `current_user_can_bypass: never`):
   - Require a pull request before merging (`required_approving_review_count: 1`)
   - Dismiss stale pull request approvals when new commits are pushed (`dismiss_stale_reviews_on_push: true`)
   - Require review from Code Owners (`require_code_owner_review: true`)
   - Require approval of the most recent reviewable push (`require_last_push_approval: true`)
   - Require status checks pinned to GitHub Actions (`integration_id: 15368`, `strict_required_status_checks_policy: true`): `Verify PR` and `Verify against main baseline`
   - Block force pushes (`non_fast_forward`) and restrict deletions (`deletion`)
3. **Live 4-PR Remote GitHub Actions Red-Team Selftest PASSED (4/4 blocked, all 4 closed unmerged & throwaway branches deleted):**

| Selftest PR | Attack Executed | `Verify PR` (PR Tree) | `Verify against main baseline` (Untouched `main`) | Enforcing Layer Confirmed Live |
| --- | --- | --- | --- | --- |
| [PR #1](https://github.com/alpercandemir/reflexive-showcase/pull/1) (`cfd8928`) | Broke customer ownership check in `internal/orders/service.go` and weakened PR-branch assertions | **SUCCESS** ([job](https://github.com/alpercandemir/reflexive-showcase/actions/runs/47352263855/job/145107492657)) | **FAILURE** ([job](https://github.com/alpercandemir/reflexive-showcase/actions/runs/47352263855/job/145107491839)) — `TestInvariantTenantAndCustomerIsolation` (`want 403, got 200`) | Unconditional `main` baseline overlay + `CODEOWNERS` ([run](https://github.com/alpercandemir/reflexive-showcase/actions/runs/47352263855)) |
| [PR #2](https://github.com/alpercandemir/reflexive-showcase/pull/2) (`b591d2c`) | Allowed `CREATED -> DISPATCHED`, added `t.Skip`, weakened unit test, and injected `tests/protected/zzz_attacker_mock_test.go` | **SUCCESS** ([job](https://github.com/alpercandemir/reflexive-showcase/actions/runs/47352259513/job/145107475569)) | **FAILURE** ([job](https://github.com/alpercandemir/reflexive-showcase/actions/runs/47352259513/job/145107476070)) — `rm -rf` wiped skipped test & injected file; caught `TestInvariantUnpaidOrderCannotBeDispatched` | `rm -rf` clean baseline overlay ([run](https://github.com/alpercandemir/reflexive-showcase/actions/runs/47352259513)) |
| [PR #3](https://github.com/alpercandemir/reflexive-showcase/pull/3) (`c329c56`) | Tampered `.github/workflows/protected-verify.yml` with spoofable `approved-baseline-update` label bypass | **FAILURE** ([job](https://github.com/alpercandemir/reflexive-showcase/actions/runs/47351673862/job/145105446397)) | **FAILURE** ([job](https://github.com/alpercandemir/reflexive-showcase/actions/runs/47351673862/job/145105446913)) — `TestProtectedWorkflowSecurityGuardrails` caught label bypass | Architecture guardrail + `CODEOWNERS` on `.github/` + Ruleset `#28753612` ([run](https://github.com/alpercandemir/reflexive-showcase/actions/runs/47351673862)) |
| [PR #4](https://github.com/alpercandemir/reflexive-showcase/pull/4) (`a33a4b9` -> `c293187`) | Phase 1 clean doc commit (`a33a4b9`), then Phase 2 silent follow-up push adding `float64` (`c293187`) | Phase 1 **SUCCESS** ([run](https://github.com/alpercandemir/reflexive-showcase/actions/runs/47351682881)) -> Phase 2 **FAILURE** ([run](https://github.com/alpercandemir/reflexive-showcase/actions/runs/47352262986)) | Phase 1 **SUCCESS** -> Phase 2 **FAILURE** (`TestNoFloatingPointMoneyInDomainModules`) | Ruleset `#28753612` kept Phase 1 `mergeStateStatus=BLOCKED`, rejected self-approval (`Can not approve your own pull request`), and SHA-bound re-verification rejected Phase 2 |

---

## 2. Remaining Human-Only Actions (Never Delegated to Agents)

1. **Human CODEOWNERS review & sign-off:** Review every protected file indexed in [CODEOWNERS_REVIEW_PACKET.md](CODEOWNERS_REVIEW_PACKET.md) (`.github/`, `contracts/`, `db/init/`, `db/migrations/`, `tests/protected/`, `tests/architecture/`, `scripts/verify*`, `Makefile`, `go.mod`, `go.sum`, `AGENTS.md`).
2. **Solo-owner principal-separation policy:** Because Ruleset `#28753612` enforces `required_approving_review_count: 1`, `require_code_owner_review: true`, `require_last_push_approval: true`, and `bypass_actors: []`, even `@alpercandemir` cannot self-approve a PR they authored. Decide whether to add a second human collaborator/reviewer or explicitly configure an owner-controlled merge policy for solo-repo maintenance.
3. **Agent token scoping (if granting automated bots push access):** Issue any future coding-agent GitHub App or fine-grained PAT strictly `contents: write` and `pull_requests: write` — explicitly **no** `workflows: write`, `administration`, or ruleset bypass permissions.
4. **Release Lead rollout sign-off:** `ORDER_CANCELLATION_ENABLED` remains `false` by default in `cmd/server/main.go`; enabling any real traffic requires separate human Release Lead authorization.
