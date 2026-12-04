# Showcase Progress Record

- **Original goal reference:** `SHOWCASE_GOAL.md`
- **Playbook source revision:** `alpercandemir/forge-relay@3106d428a9e6608b7fe49305051d615b03ad29bf`
- **Current iteration:** Iteration A — Repository Foundation & Baseline (`iter-a/foundation`)
- **Latest verified state:** Pending first `make verify` run on `iter-a/foundation`

## Completed Milestones

- Root commit (`4d38b0b`): Recorded initial `SHOWCASE_GOAL.md`.
- Read full Reflexive Engineering playbook (`forge-relay@3106d428a9e6608b7fe49305051d615b03ad29bf`).
- Authored ADR 0001 (Go 1.24 + PostgreSQL 17 modular monolith), `AGENTS.md`, architecture/domain/conventions docs, `.github/` templates/workflows, DB role isolation (`orders_role`, `payments_role`), provider simulator, baseline Orders/Payments services, HTTP API, reconciliation CLI, architecture tests, integration tests, and protected invariant/contract suites.

## Remaining Requirements

- Verify Iteration A via `make verify` and fresh independent verifier subagent, integrate to `main`.
- Iteration B: Low-risk docs/diagnostic improvement.
- Iteration C: Standard-risk tenant-scoped order filtering & status reporting.
- Iteration D: High-risk paid order cancellation + defective green-CI race candidate vs fixed candidate.
- Red-team verification gate selftest (4 controlled attacks via isolated worktrees).
- Iteration E: Controlled 20-order pilot rollout, overdue refund pause, reconciliation, late-webhook outer-loop upgrade, Pilot 2 comparison.
- Iteration F: Partial refunds implemented by a fresh coding agent session relying solely on repository memory + controlled regression check.
- Undertow optional evaluation (read-only inspection of `alpercandemir/undertow`).
- Finalize README, curated walkthrough, companion case study, critical evaluation, coverage map, and final audit.

## Important Decisions

- Selected Go 1.24 + PostgreSQL 17 + `pgx/v5` (1 direct external dependency) per ADR 0001.
- Remote GitHub repo `alpercandemir/reflexive-showcase` does not exist yet; local branches/issues/PR records are created authentically, and remote publication/rulesets are tracked as pending human authorization rather than mutating the user's GitHub account unprompted.

## Open Issues & Blockers

- Remote GitHub repository creation, remote Actions runs, and remote branch ruleset enforcement require explicit human authorization (documented in `docs/showcase/GITHUB_PENDING.md`).

## Next Actionable Step

Run `go mod tidy` and `make verify` on `iter-a/foundation`.
