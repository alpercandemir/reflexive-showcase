# PR #05 — Iteration E: Controlled Pilot Rollout, Reconciliation & Outer-Loop Learning

## Intent & Risk
- **Issue / Intent:** `docs/showcase/issues/05-iter-e-pilot-reconciliation.md`
- **Branch:** `iter-e/pilot-reconciliation` -> `main` (local sandbox integration; remote CODEOWNERS & Release Lead approvals pending)
- **Risk tier:** `[x] High` · `[x] Meta-change (protected test & AGENTS.md)`
- **Key trade-offs:**
  - Added read-only `SweepPreDeadlineRefunds` (`T+8m` before `10m` SLA) reusing shared `reconcileRefundList` logic so delayed webhooks settle safely without ever re-invoking `provider.Refund`.
  - Distinguished matching late `refund.confirmed` webhooks (acknowledged cleanly with audit trail + metric, 0 manual tasks) from conflicting late webhooks (preserve recorded `CONFIRMED` refund + open `refund_webhook_mismatch` alert).
  - Promoted `tests/protected/late_webhook_test.go`, added `docs/runbooks/refund-reconciliation.md`, and pruned `AGENTS.md` to 32 lines.

## Verification & Revision Trail (SHA-Bound Proof)

| Commit SHA | Purpose | Verification | Fresh Independent Verifier |
| --- | --- | --- | --- |
| `464cfbe` | Pilot 1 baseline harness | `go run ./cmd/scenario -pilot=1`: `0%` 5xx, `18/20` within 10m, `2` overdue -> PAUSE -> `2` redundant review tasks | Operational failure evidence motivating outer-loop rework |
| `565e2b773b315b6016f831c73f773c2013aa82cd` | Outer-loop fixes, protected suite, runbook, Pilot 2 | `make verify` PASSED (9.94s); `make verify-baseline` PASSED (4.66s vs `main` `9e17333`); `cmd/scenario -pilot=2` `20/20` within 10m, `0` duplicates, `0` redundant tasks | `335fb168` — **ALL PASS, 0 blocking findings** -> **READY FOR HUMAN OWNER REVIEW** |

## Protected Paths Modified (CODEOWNERS Review Required)
- `tests/protected/late_webhook_test.go` (strictly additive regression suite)
- `AGENTS.md` (routed `docs/runbooks/refund-reconciliation.md` & pruned redundant wording)
- `Makefile` (added `make scenario`)

## Explicit Untested Gaps
- Background `30s` `sweepTicker` loop in `cmd/server/main.go` and concurrent sweep-vs-webhook race not executed end-to-end against live binaries.
- Non-amount conflicting late webhooks (currency/ref/key) verified by inspection only (`ApplyRefundWebhookTx`).
- Pilot evidence is deterministic simulation against `provider.Simulator`, not live customer traffic; real rollout expansion requires Release Lead sign-off.
