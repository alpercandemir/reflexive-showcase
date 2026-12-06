# Execution Boundaries, Retry Rules & Trust Matrix

Supporting reference for `reflexive-execute`. Load on demand during execution and verification handoff.

## 1. Hard Prohibitions During Execution

The execution agent must NEVER silently:

1. **Change business requirements** or invent behavior to resolve a business contradiction.
2. **Expand authorized scope** into unrelated modules, refactors, or opportunistic cleanups.
3. **Introduce unnecessary dependencies or abstractions** when existing repo utilities already fit.
4. **Weaken verification gates** — no deleting or loosening assertions, adding `skip` to failing checks, mocking away real failure modes, or padding timeouts to hide races.
5. **Modify protected verification mechanisms** (`.github/`, `tests/protected/`, `contracts/`, `scripts/verify*`, `AGENTS.md`, or agent-routed docs) to make a failing build pass.
6. **Escalate its own permissions** or bypass OS sandboxes, VCS token scopes, or branch rulesets.
7. **Discard unrelated user changes** in the working tree (`git reset --hard`, `git checkout -- .`, etc.).
8. **Merge, deploy, publish, or mutate production systems** (always leave merge and release authorization to human owners and protected CI).

## 2. Retry Budget & Clean Reset Policy

- Default `retry_budget` is `3` local verification repair attempts (configurable in `spec.md` / `execution.md`).
- **Attempt 1–2:** Diagnose root cause from raw output, apply a surgical fix inside authorized scope, and re-run the full local verification command.
- **Tangle detection (Attempt 2–3):** If fixes start adding speculative workarounds, duplicating state, or fighting existing architecture, stop patching, discard only your own tangled edits to the change's files, re-read `spec.md` and module contracts, and re-implement cleanly.
- **Budget exhaustion:** When `retries_used == retry_budget` and checks still fail, STOP. Set `lifecycle_state: failed_or_stopped`, record exact failing test/command outputs, root-cause hypotheses, and candidate diff state in `execution.md`, and hand back to the developer.

## 3. Mid-Execution Gap Triage

| Discovery during implementation | Classification | Action |
| --- | --- | --- |
| Reversible local detail (internal helper name, log format, non-contract edge ordering already constrained by conventions) | Minor assumption (`WARNING` or implementation note) | Document in `execution.md` under `Recorded Assumptions During Execution` and continue. |
| Assumption that changes observable API/UI behavior, error codes, authorization, data ownership, or risk tier | `BLOCKER` (escalated) | Stop affected work; append `OPEN` `BLOCKER` to `spec.md`; set `readiness: BLOCKED` and `lifecycle_state: blocked`; route back to `reflexive-init`. |
| Spec contradicts actual repository code or contracts | `BLOCKER` | Stop immediately; document exact contradiction with file:line evidence; set `readiness: BLOCKED`, mark prior approval `stale` if applicable, set `lifecycle_state: blocked`, and route back to `reflexive-init`. |
| Unrelated pre-existing defect in another module | `INFO` | Do not expand scope to fix it unless it blocks verification; record as `INFO` observation. |

## 4. Five-Layer Verification Trust Boundaries

Never collapse these five distinct layers into a single "verified" claim:

| Layer | Who executes it | What it proves | Can builder self-certify? |
| --- | --- | --- | --- |
| **1. Local implementation checks** | Implementation agent / developer (`make verify`) | Fast inner-loop build, lint, unit/integration checks on local tree | Yes (reported strictly as **local** evidence) |
| **2. Protected verification** | CI (`Verify against main baseline` + `CODEOWNERS` + branch ruleset) | Untouched `main` protected baseline (`tests/protected/`, `contracts/`) still passes against PR code | **No** (enforced server-side) |
| **3. Independent evaluation** | Fresh context-isolated verifier session or cold peer engineer | Diff satisfies original `spec.md` intent, handles adversarial edge cases, and did not weaken checks | **No** (builder context must be withheld) |
| **4. Human approval** | Accountable reviewer / Code Owner / Domain Owner | Risk acceptance, maintainability, and merge authority bound to exact commit SHA | **No** |
| **5. Production validation** | Release owner & behavioral telemetry (cohort/pilot) | Real customer outcomes meet Stage 02 pause/expand criteria | **No** |

### Required Handoff for High-Risk & Meta-Change Work

When `execution.md` transitions to `awaiting_independent_verification`, provide clean, revision-bound inputs matching `templates/independent-verifier-prompt.md`:

1. Path to original `spec.md` (with `base_revision` and `approval_status`).
2. Exact candidate commit SHA (or explicit note that changes are uncommitted `working-tree` and must be committed before CI/independent sign-off).
3. Command to inspect raw diff (`git diff <base_revision>...HEAD` or `git diff`).
4. Verbatim raw output excerpt and exit code of the local verification harness.
5. Explicit list of untested gaps (for example, production pilot, cross-model review, or live provider sandbox).

Withhold builder chain-of-thought and persuasive rationale from fresh-context verifiers so correlated blind spots do not carry over.
