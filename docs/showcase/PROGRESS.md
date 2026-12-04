# Showcase Progress Record

- **Original goal reference:** `SHOWCASE_GOAL.md`
- **Playbook source revision:** `alpercandemir/forge-relay@3106d428a9e6608b7fe49305051d615b03ad29bf`
- **Current iteration:** Iteration B — Low-risk change (`iter-b/low-risk-docs-diagnostic`)
- **Latest verified state:** Iteration A (`e680533`) verified cleanly by `make verify` and fresh independent verifier (`0efdeb95`: 0 blocking findings), integrated into local sandbox `main`.

## Completed Milestones

- Root commit (`4d38b0b`): Recorded initial `SHOWCASE_GOAL.md`.
- Iteration A (`a3b662c` -> `e5d054d` -> `e680533`): Established modular monolith, PostgreSQL 17 dual-role isolation (`42501` verified), provider simulator, baseline order/payment/reconcile lifecycle, architecture/protected suites, and `.github/` templates. Authentic verification loop caught **9 total blocking bugs across 2 verifier rounds** despite 100% green `make verify`!

## Remaining Requirements

- Iteration B: Low-risk docs/diagnostic improvement (fast lane, minimal ceremony).
- Iteration C: Standard-risk tenant-scoped order filtering & status reporting + independent verification.
- Iteration D: High-risk paid order cancellation + defective green-CI race candidate vs fixed candidate + protected concurrency tests.
- Red-team verification gate selftest (4 controlled attacks via isolated worktrees).
- Iteration E: Controlled 20-order pilot rollout, overdue refund pause, reconciliation, late-webhook outer-loop upgrade, Pilot 2 comparison, `AGENTS.md` pruning.
- Iteration F: Partial refunds implemented by a fresh coding agent session relying solely on repository memory + controlled regression check.
- Undertow optional evaluation (read-only inspection of `alpercandemir/undertow`).
- Finalize README, curated walkthrough, companion case study, critical evaluation, coverage map, and final audit.

## Open Issues & Blockers

- Remote GitHub repository creation, Actions execution, CODEOWNERS, and branch rulesets require human authorization (`docs/showcase/GITHUB_PENDING.md`).

## Next Actionable Step

Create Iteration B branch `iter-b/low-risk-docs-diagnostic` with a concise 3-line Low-risk intent note.
