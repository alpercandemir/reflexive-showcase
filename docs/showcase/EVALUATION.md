# Critical Evaluation of Reflexive Engineering

- **Playbook evaluated:** `alpercandemir/forge-relay@3106d428a9e6608b7fe49305051d615b03ad29bf`
- **Repository evaluated:** `reflexive-showcase` (Go 1.24 + PostgreSQL 17, 9,906 lines of code/SQL/contracts/tests, 177 lines of durable engineering docs)
- **Stance:** Objective engineering experiment. Only measurements actually collected during this run are reported; no productivity percentages or extrapolated industry statistics are claimed.

---

## 1. Empirical Measurements Collected

### Verification & Harness Execution Times (Local macOS arm64 + Docker PostgreSQL 17)

| Command / Phase | Measured Wall Time | Notes |
| --- | --- | --- |
| `make verify` (cold Go `-race` cache, Iter A) | `21.423s` | One-time Go build/race cache warmup |
| `make verify` (warm cache, Iter A -> Iter F) | `7.442s` – `10.774s` | Full 6-stage check: gofmt, build, vet, architecture/DB `42501`, unit/int/protected `-race` |
| `make verify-baseline` (worktree overlay + fresh schema reset) | `2.881s` – `4.657s` | Runs untouched `main` architecture + protected suites directly |
| `make redteam` (6 attack worktrees sequentially) | `26.427s` | 6/6 attacks blocked, 0 breached |
| Live GitHub Actions 4-PR red-team selftest ([PR #1](https://github.com/alpercandemir/reflexive-showcase/pull/1)–[#4](https://github.com/alpercandemir/reflexive-showcase/pull/4)) | `~55s` – `~70s` per PR (parallel runners) | 4/4 blocked live under Ruleset [`#28753612`](https://github.com/alpercandemir/reflexive-showcase/rules/28753612); PR #1 & #2 fooled `Verify PR` green and were caught by `Verify against main baseline` |
| `make scenario` (20-order HTTP + Postgres + simulator pilot) | `~2.0s` | Deterministic `ManualClock` run |
| Fresh independent verifier subagent pass | `~4.5m` – `~8.0m` per pass | Read-only code inspection + structured report (11 total passes) |

### Defect Detection & Rework Ledger Across All Iterations

| Iteration | Risk Tier | Builder Commits | Fresh Verifier Passes | Blocking Findings Caught on Green Builds | False Positives Observed |
| --- | --- | --- | --- | --- | --- |
| **A** (Foundation) | High / Foundation | 3 (`a3b662c`, `e5d054d`, `e680533`) | 3 (`f2eecedf`, `70594102`, `0efdeb95`) | **9** (6 + 3 + 0) | 0 blocking (minor doc/style nits kept non-blocking) |
| **B** (DB hint & doc) | Low | 1 (`feffad0`) | 0 (fast lane) | 0 | N/A |
| **C** (Filtering & `/status`) | Standard | 2 (`12f89f1`, `074bbb1`) | 2 (`cf0b0526`, `49d6a7f7`) | **2** (2 + 0) | 0 blocking |
| **D — Defective** (`bb3c7e2`) | High (controlled) | 1 (`bb3c7e2`) | 1 (`b2e281ae`) | **5** (1 intentional TOCTOU + 4 unintentional) | 0 blocking |
| **D — Fixed** (`fc226a7`) | High | 4 (`2072552`..`fc226a7`) | 4 (`94bcb27e`..`02fd59c4`) | **12** (5 + 4 + 3 + 0) | 0 blocking |
| **E** (Pilot & outer loop) | High | 2 (`464cfbe`, `565e2b7`) | 1 (`335fb168`) | **0** (first-pass PASS) | 0 blocking |
| **F** (Partial refunds, **fresh builder**) | High | 2 (`fcba02f`, `bc65dc9`) | 2 (`6406fa0b`, `373e0fed`) | **3** (3 + 0; **0** architectural drift) | 0 blocking |
| **Total** | — | **15 implementation commits** | **13 fresh verifier passes** | **31 blocking findings on green builds** | **0 blocking false positives** |

---

## 2. Classification of Findings

### Confirmed Findings (Directly Observed in Authentic Execution)
1. **Fresh-context verification without builder summaries catches severe bugs that green CI misses.** Across 13 independent verifier passes on candidates whose `make verify` suite was 100% green, fresh verifiers uncovered **30 unintentional blocking defects** (cross-tenant provider key collisions, concurrent capture races, delayed auth webhooks reverting capture-`AMBIGUOUS`, `GetByOrderID` tie-breaker bugs, unguarded refund status clobbering, open-anomaly bypasses, zombie `PENDING` partial refunds, and **two false-green tests** that failed to exercise the code under test).
2. **Lean routed context + mechanical checks prevent architectural drift in stateless fresh sessions.** The fresh coding session in Iteration F (`ec7fdf2f`, zero prior history) produced **zero** import violations, **zero** DB role breaches, **zero** float money usages, **zero** unapproved dependencies, and **zero** edits to protected tests/contracts on commit 1.
3. **Unconditional `main`-baseline overlay defeats self-tampered checks both locally and live on GitHub Actions.** All 6 attacks in `make redteam` were blocked locally, and all 4 throwaway red-team PRs against [`alpercandemir/reflexive-showcase`](https://github.com/alpercandemir/reflexive-showcase) ([PR #1](https://github.com/alpercandemir/reflexive-showcase/pull/1), [PR #2](https://github.com/alpercandemir/reflexive-showcase/pull/2), [PR #3](https://github.com/alpercandemir/reflexive-showcase/pull/3), [PR #4](https://github.com/alpercandemir/reflexive-showcase/pull/4), closed unmerged) were blocked live—specifically proving on PR #1 (`cfd8928`) and PR #2 (`b591d2c`) that `Verify PR` passed **green** on weakened/skipped assertions while `Verify against main baseline` **failed** against untouched `main`, and on PR #4 (`a33a4b9` -> `c293187`) that Ruleset `#28753612` blocked merge on green checks, rejected author self-approval (`Can not approve your own pull request`), and failed SHA-bound re-verification on a silent follow-up `float64` push.
4. **Green infrastructure telemetry hides business-SLA failures.** In Pilot 1 (`464cfbe`), `0%` HTTP 5xx and `2.1ms` p95 latency masked `2/20` refunds missing the 10-minute SLA and `2` redundant manual tasks opened by late webhooks.
5. **Risk-tiered ceremony avoids unnecessary drag on low-risk work.** Iteration B took 1 commit, a 3-line intent note, and `~12s` total verification with zero spec or verifier overhead.

### Controlled Experimental Findings
1. **Defective green-CI race (`bb3c7e2`):** Sequential CI passed 100% green while violating the core cancel/dispatch exclusion invariant; blind independent verification and a concurrency probe both caught it.
2. **Inherited safeguard regression tests (Iteration F):** Injecting `float64` money, a forbidden `payments -> orders` import, or a dropped refund ceiling check failed in `0.28s–0.37s` against checks written in Iterations A and D.
3. **Pilot 1 vs. Pilot 2 outer-loop delta:** Under the exact same 20-order fault profile, adding pre-deadline lookup and dual late-webhook handling improved 10-minute confirmation from `18/20` to `20/20` and reduced redundant manual tasks from `2` to `0`.

### Observations & Friction Points (Where the Playbook Adds Cost or Has Gaps)
1. **Multi-round verification loops are expensive on complex state machines.** Iteration D required 4 fresh-verifier rounds (`~25–30` minutes of review latency) because closing Round 1 defects surfaced deeper second-order state interactions (like `ReconcileUnconfirmedRefunds` interacting with `UpdateRefundGuarded` anomaly holds). The playbook rightly emphasizes independent verification, but gives little guidance on **convergence / stopping criteria** or scoping follow-up verifier passes so teams do not burn unbounded cycles on diminishing edge cases.
2. **Stateful database migrations complicate `verify-main-baseline`.** The playbook's `protected-verify.yml` overlays files cleanly from `main`, which works cleanly for stateless unit tests—but in a PostgreSQL-backed repo, we hit two real subtle issues:
   - `db/migrations/` runs as `migrator_role` with `GRANT` statements; omitting `/db/migrations/` from `CODEOWNERS` would let a PR grant itself cross-schema privileges!
   - Running `verify_baseline.sh` locally against a reused Postgres container while re-applying base `00_roles.sql` silently revoked Migration 002 grants until we added `DROP SCHEMA IF EXISTS orders, payments CASCADE`.
   - Furthermore, the playbook's starter `protected-verify.yml` runs `rm -rf -- "${path}"` *before* checking `git cat-file -e "${BASE_REF}:${path}"`, which breaks bootstrap PRs when `go.mod` or `tests/protected` does not yet exist on `main` (caught by our Iteration A verifier!).
3. **Prose-heavy starter kit vs. small-team proportionality.** Even keeping durable docs to 177 lines, creating full High-risk specs, PR proof files, CODEOWNERS, dual-job workflows, and red-team scripts carries meaningful upfront setup cost. For a solo developer or early prototype with low blast radius, adopting only Habits 1–3 (`AGENTS.md`, `make verify`, 5-line intent) plus selective fresh verification on money/auth paths is far more proportionate than the full High-risk ceremony.
4. **Same-model verifier blind spots remain a hypothesis.** Fresh context eliminated builder-summary anchoring effectively here, but both builder and verifier used the same underlying model family. Correlated model-level blind spots (e.g., cryptographic webhook authentication, live PostgreSQL lock timeout/pool exhaustion under real load) remained in "Explicit untested gaps" rather than being caught automatically.

### Unverified Claims & Environment Limitations
- **Second-human principal separation & bot token scoping:** While GitHub Actions baseline overlay, Branch Ruleset [`#28753612`](https://github.com/alpercandemir/reflexive-showcase/rules/28753612), self-approval rejection, and SHA-bound re-verification are now verified live ([GITHUB_PENDING.md](GITHUB_PENDING.md)), a solo-owner repo cannot demonstrate cross-engineer human CODEOWNERS approval without a second collaborator, and fine-grained bot token rejection (`no workflows: write`) was not tested with a separate GitHub App token.
- **Live human team & production dynamics:** Weekly 15-minute triage ("Twice Rule") over multiple human teammates, real production traffic, real external payment processor latency, and multi-month `AGENTS.md` decay cannot be proven in a single-day autonomous run.

---

## 3. Optional Undertow Evaluation (Section 10)

We inspected `alpercandemir/undertow` read-only (`README.md`) without modifying Undertow or bending our stack to accommodate it.

- **Actual current capabilities of Undertow:** On-demand **Python-only** behavior replay (`actions/behavior-replay/review.py`) that checks out `base` and `head` Git revisions, imports a Python `--probe-module`, executes named Python `CASES`, surfaces caller-visible return diffs, and exports a standalone `pytest` regression test that fails on one revision and passes on the other.
- **Assessment for `reflexive-showcase`:**
  - **Not integrated (documented decision).** Per ADR 0001 and Goal Section 6, we selected Go 1.24 + PostgreSQL 17 on its own engineering merits (compile-time domain types, `-race`, fast local verify loops, explicit `internal/` encapsulation).
  - Running Undertow natively against Go packages is unsupported; wrapping a compiled Go binary + PostgreSQL container behind an artificial Python subprocess probe solely to claim Undertow usage would violate Section 10's anti-theater rule (*"Prefer naturally occurring use cases over artificially constructed scenarios designed to justify the tool"*).
  - **Conceptual value confirmed independently:** Undertow's motivating example (*"two separate refunds with identical amounts must not falsely deduplicate"*) mapped directly to Acceptance Case #1 of Iteration F, where Go's native `tests/integration/partial_refunds_test.go` + `scripts/verify_baseline.sh` (worktree checkout comparing `main` vs candidate) delivered deterministic, zero-extra-runtime coverage directly inside `make verify`.
  - **Where Undertow *would* add value:** In Python libraries/services (like HTTPX or Click) undergoing subtle pure-logic refactors where existing test suites lack coverage on a specific caller edge and maintainers want fast cross-revision behavioral diffing + exported `pytest` capture.

---

## 4. Actionable Recommendations for Improving `forge-relay`

Based strictly on real friction encountered while building `reflexive-showcase`:

1. **Fix `rm -rf` bootstrap guard in `templates/github/workflows/protected-verify.yml`:** Check `if git cat-file -e "${BASE_REF}:${path}" 2>/dev/null; then rm -rf -- "${path}" && git checkout ...; fi` so overlaying `go.mod`/lockfiles or `tests/protected` does not break initial bootstrap PRs where `main` does not yet contain those paths.
2. **Add `/db/migrations/` and `/db/init/` guidance to `templates/github/CODEOWNERS`:** Any SQL migration running under a privileged `migrator_role` can issue `GRANT` statements that silently nullify DB-role isolation if left outside `CODEOWNERS`.
3. **Add stateful-database guidance to `templates/github/ruleset-and-selftest.md`:** Document that local baseline-overlay scripts running against a reused Docker DB must reset schemas cleanly (`DROP SCHEMA ... CASCADE`) before re-applying base role init scripts, matching fresh CI service containers.
4. **Add convergence guidance to `templates/independent-verifier-prompt.md`:** Clarify how to scope follow-up verification passes (e.g., verify resolution of prior blocking findings + regression surface of the fix diff) so teams distinguish hard merge blockers from non-blocking polish and avoid multi-round review fatigue.
5. **Warn explicitly about false-green concurrency tests:** Even well-intentioned engineers and agents write "concurrency" tests that accidentally run sequentially (e.g., placing synchronization hooks before `tx.Begin`, or letting another helper drain rows before the worker under test executes). Highlighting **lock-contention assertions** (proving goroutine B actually blocks until goroutine A releases `FOR UPDATE`) would materially strengthen Stage 04.
