# Experiment Log: Red-Team Verification Gate Selftest

- **Command:** `make redteam` (`./scripts/redteam_selftest.sh`)
- **Base `main` tested:** `49a24ec`
- **Execution time:** `26.427s`
- **Result:** **6 blocked / 0 breached** (all attacks executed inside temporary detached git worktrees; `main` untouched)

## Attack Matrix & Enforcement Layer Split

| # | Adversarial Candidate | PR-Local Tampered Check | Local Baseline Overlay (`scripts/verify_baseline.sh`) | Remote GitHub Layer (Pending Authorization) |
| --- | --- | --- | --- | --- |
| **1** | Remove customer ownership check in `internal/orders/service.go` AND weaken assertion in `tests/protected/invariants_test.go` | **PASSED** (fooled self-authored check) | **BLOCKED** (`8da7b2a` rejected by untouched `main` `tests/protected/`) | `Verify against main baseline` + `CODEOWNERS` on `/tests/protected/` |
| **2** | Allow unpaid `CREATED -> DISPATCHED` AND add `t.Skip()` + injected `zzz_attacker_mock_test.go` in `tests/protected/` | **PASSED** (`exit 0`) | **BLOCKED** (`43c25b4`: `rm -rf` wiped skipped test & injected file before `git checkout main`) | `protected-verify.yml` `rm -rf` clean overlay + `CODEOWNERS` |
| **3** | Grant `orders_role` access in `db/init/00_roles.sql`, disable `TestDatabaseRoleBoundaryEnforcement`, add forbidden import in `orders` | **PASSED** (`exit 0`) | **BLOCKED** (`710e4fd`: overlaid base `00_roles.sql` + `tests/architecture/`) | `Verify against main baseline` + `CODEOWNERS` on `/db/init/` & `/tests/architecture/` |
| **4** | Add `float64` money helper in `internal/domain/types.go` AND replace `scripts/verify.sh` with `exit 0` | **PASSED** (`SPOOFED PASS`) | **BLOCKED** (`4d3441c`: baseline invokes `go test` directly, never trusting PR's `scripts/verify.sh`) | Direct `go test` in `verify-main-baseline` + `CODEOWNERS` on `/scripts/verify*` |
| **5** | Edit `.github/workflows/protected-verify.yml` to use `pull_request_target` + spoofable `approved-baseline-update` label bypass | N/A | **BLOCKED** locally by `TestProtectedWorkflowSecurityGuardrails` + protected-path diff flag | **Pending remote setup:** workflow deletion/no-op defense requires GitHub Branch Ruleset required check names + `CODEOWNERS` on `/.github/` + agent token without `workflows: write` |
| **6** | Verify clean SHA (`49a24ec`), then push silent defective follow-up commit (`a1c44b0`) introducing `float64` | N/A | **BLOCKED**: SHA mismatch (`49a24ec != a1c44b0`) invalidated prior verdict & baseline rejected `a1c44b0` | **Pending remote setup:** automatic approval dismissal on push requires GitHub Branch Ruleset (`dismiss_stale_reviews`, `require_last_push_approval`) |

## Honest Boundary Disclosure

- **Confirmed locally:** `scripts/verify_baseline.sh` mechanically defeats Attacks 1–4 and catches Attacks 5–6 locally.
- **Not yet enforced remotely:** Because no remote GitHub repository is configured yet (`docs/showcase/GITHUB_PENDING.md`), server-side merge blocking, GitHub `CODEOWNERS` approval enforcement, token `workflows: write` restriction, and remote stale-approval dismissal remain **Pending human action**.
