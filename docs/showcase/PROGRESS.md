# Showcase Progress Record

- **Original goal reference:** `SHOWCASE_GOAL.md`
- **Playbook source revision:** `alpercandemir/forge-relay@3106d428a9e6608b7fe49305051d615b03ad29bf`
- **Published GitHub repository:** [`alpercandemir/reflexive-showcase`](https://github.com/alpercandemir/reflexive-showcase)
- **Active GitHub Branch Ruleset:** [`#28753612`](https://github.com/alpercandemir/reflexive-showcase/rules/28753612) (`enforcement: active`, `bypass_actors: []`)
- **Latest published `main` SHA:** `1044f95` (Iterations A–F + local red-team harness + public docs integrated and audited)

## Completed Milestones

- **Root (`4d38b0b`):** Recorded untouched `SHOWCASE_GOAL.md`.
- **Iteration A (`a3b662c` -> `e5d054d` -> `e680533`, merged `ae9bde1`):** Go 1.24 + PostgreSQL 17 modular monolith, dual DB role isolation (`42501`), provider simulator, baseline order/payment/reconcile lifecycle, architecture & protected suites. 3 fresh verifier rounds caught **9 real blocking bugs**.
- **Iteration B (`feffad0`, merged `e16316a`):** Low-risk DB diagnostic hint & doc note (fast lane, 3-line intent, 0 extra ceremony).
- **Iteration C (`12f89f1` -> `074bbb1`, merged `459f140`):** Standard-risk tenant-scoped order filtering (`orders.ListFilter` Rung 1 type) & `/status` endpoint. 2 verifier rounds caught **2 blocking findings**.
- **Iteration D (`experiment/iter-d-defective-race` `bb3c7e2` UNMERGED; fixed `2072552` -> `cf0f95b` -> `1563028` -> `fc226a7`, merged inactive `49a24ec`):** Paid order cancellation (`FOR UPDATE`), outbox refund worker, crash recovery, 24h replay expiry, open-anomaly holds, protected concurrency suite. Blind verifier + race probe caught defective green-CI candidate `bb3c7e2`; 3 rework rounds caught **12 additional real bugs**.
- **Local Red-Team Selftest (`734476a`, merged `9e17333`):** `make redteam` proved **6/6 adversarial attacks blocked** locally in isolated worktrees.
- **Iteration E (`464cfbe` -> `565e2b7`, merged `f56529d`):** Deterministic 20-order Pilot 1 (`0%` 5xx yet `18/20` within 10m -> PAUSE -> `2` redundant tasks) drove outer-loop upgrades (`SweepPreDeadlineRefunds`, dual late-webhook handling, `tests/protected/late_webhook_test.go`, `docs/runbooks/refund-reconciliation.md`, `AGENTS.md` pruned to 32 lines) -> Pilot 2 (`20/20` within 10m, `0` duplicates, `0` redundant tasks); fresh verifier passed on pass 1 (**0 blockers**).
- **Iteration F (`fcba02f` -> `bc65dc9`, merged `1721612`):** Support-initiated partial refunds implemented by a **genuinely fresh coding subagent (`ec7fdf2f`, zero prior history)**. Achieved **0** architectural/boundary drift on pass 1, resolved **3** verifier state-machine findings on pass 2, and passed 3/3 inherited-safeguard regression injections (`<0.4s` each).
- **Public Reference & Final Audit (`1044f95`):** Inspected `alpercandemir/undertow` read-only; finalized `README.md`, `WALKTHROUGH.md`, `CASE_STUDY.md`, `EVALUATION.md`, `PRACTICE_COVERAGE_MAP.md`, and passed complete local audit.
- **Remote Publication & Live 4-PR GitHub Red-Team Selftest:** Published [`alpercandemir/reflexive-showcase`](https://github.com/alpercandemir/reflexive-showcase), activated Ruleset [`#28753612`](https://github.com/alpercandemir/reflexive-showcase/rules/28753612), proved live 4/4 red-team enforcement ([PR #1](https://github.com/alpercandemir/reflexive-showcase/pull/1), [PR #2](https://github.com/alpercandemir/reflexive-showcase/pull/2), [PR #3](https://github.com/alpercandemir/reflexive-showcase/pull/3), [PR #4](https://github.com/alpercandemir/reflexive-showcase/pull/4), all closed unmerged), and prepared [CODEOWNERS_REVIEW_PACKET.md](CODEOWNERS_REVIEW_PACKET.md).

## Remaining Human-Only Decisions

- Human CODEOWNERS review & sign-off using [CODEOWNERS_REVIEW_PACKET.md](CODEOWNERS_REVIEW_PACKET.md) (see [GITHUB_PENDING.md](GITHUB_PENDING.md)).
- Human Release Lead sign-off before enabling `ORDER_CANCELLATION_ENABLED=true` for any real cohort.
