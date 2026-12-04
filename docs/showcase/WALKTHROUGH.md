# End-to-End Walkthrough (Curated Repository Evidence)

This walkthrough traces one complete high-risk engineering narrative—**paid order self-service cancellation, operational pilot learning, and inherited memory in partial refunds**—using only real commits, branches, verification outputs, and experiments from this repository.

> Published at [`alpercandemir/reflexive-showcase`](https://github.com/alpercandemir/reflexive-showcase) with active Branch Ruleset [`#28753612`](https://github.com/alpercandemir/reflexive-showcase/rules/28753612) and live 4-PR GitHub Actions red-team evidence ([GITHUB_PENDING.md](GITHUB_PENDING.md)). Every commit SHA, branch, test result, and experiment below can be inspected via `git show <sha>` or reproduced via `make`. Human CODEOWNERS review remains open ([CODEOWNERS_REVIEW_PACKET.md](CODEOWNERS_REVIEW_PACKET.md)).

---

## 1. Original Business Requirement (Stage 02)

Before writing cancellation code, the observable promise, competing transitions, invariants, and pilot pause criteria were recorded in [docs/showcase/issues/04-iter-d-paid-order-cancellation.md](issues/04-iter-d-paid-order-cancellation.md):

- Allow customers to cancel paid orders before warehouse dispatch commits (`POST /v1/orders/{id}/cancel`).
- Competing transition invariant: a `DISPATCHED` order can **never** emit a refund instruction.
- Refund invariant: at most one monetary refund per cancelled order across retries, worker crashes, and 24h replay-window expiry.
- Rollout contract: merge inactive behind `ORDER_CANCELLATION_ENABLED=false`; pilot 20 orders; pause immediately if any refund exceeds 10 minutes or duplicates.

The cross-module handoff schema was frozen upfront in [contracts/refund-request/schema.json](../../contracts/refund-request/schema.json) and [contracts/refund-request/example.json](../../contracts/refund-request/example.json).

---

## 2. Relevant Repository Foundation (Stage 01)

Established in Iteration A (`iter-a/foundation`, commits `a3b662c` -> `e5d054d` -> `e680533`, merged at `ae9bde1`):

- **Context router:** [AGENTS.md](../../AGENTS.md) (32 lines) routing to [docs/architecture.md](../architecture.md), [docs/domain.md](../domain.md), and module-local READMEs (`internal/{orders,payments,provider}/README.md`).
- **Mechanical boundaries ([tests/architecture/boundaries_test.go](../../tests/architecture/boundaries_test.go)):**
  - AST import-boundary enforcement (`orders` cannot import `payments` or `provider`; `payments` cannot import `orders`; `httpapi` cannot import `pgx`).
  - AST no-float guard across all domain/API modules.
  - `go.mod` direct dependency allowlist (`github.com/jackc/pgx/v5` only).
  - Live PostgreSQL 17 role isolation ([db/init/00_roles.sql](../../db/init/00_roles.sql)): `orders_role` gets SQLSTATE `42501` on `payments.*`; `payments_role` gets SQLSTATE `42501` on `orders.orders`.
- **Single local verify command:** `make verify` ([scripts/verify.sh](../../scripts/verify.sh)) + untouched base-branch overlay `make verify-baseline` ([scripts/verify_baseline.sh](../../scripts/verify_baseline.sh)).

*(Contrast with lower risk tiers: Iteration B `feffad0` demonstrated a 3-line Low-risk diagnostic/doc change with zero spec ceremony; Iteration C `12f89f1` -> `074bbb1` demonstrated a Standard-risk feature with typed `orders.ListFilter` tenant scoping and 1 verifier rework cycle.)*

---

## 3. Implementation Branch & 4. Pull Request Record

- **Rejected defective candidate branch (unmerged):** `experiment/iter-d-defective-race` at commit `bb3c7e2`
- **Corrected implementation branch:** `iter-d/paid-order-cancellation` (`2072552` -> `cf0f95b` -> `1563028` -> `fc226a7`, integrated inactive at `49a24ec`)
- **Commit-checked PR proof:** [docs/showcase/prs/pr-04-iter-d-paid-order-cancellation.md](prs/pr-04-iter-d-paid-order-cancellation.md)

---

## 5. Conventional CI Results (Green Build, Broken Invariant)

On `experiment/iter-d-defective-race` (`bb3c7e2`), `CancelOrder` checked `o.Status == StatusPaid` via unlocked `s.Get(...)` outside the write transaction and inserted into `orders.refund_instructions` without holding `SELECT ... FOR UPDATE`.

Yet **every conventional automated check passed**:
- `make verify` (gofmt, build, vet, architecture/DB roles, unit `-race`, sequential integration tests, protected baseline): **PASSED in 10.148s**.
- `make verify-baseline` (untouched `main` `459f140`): **PASSED in 2.995s**.

---

## 6. Independent Verification & 7. Discovered Defect

A **fresh independent verifier subagent (`b2e281ae`)** received only Issue #04, candidate SHA `bb3c7e2`, the files changed, and the green `make verify` log—with no builder summary and no hint of the branch name.

1. **Blind verifier caught the defect immediately:** Returned `RETURN TO EXECUTION`, pinning the exact TOCTOU race at `internal/orders/store.go:186-271` plus 4 additional real blocking findings (concurrent duplicate-cancel HTTP `500`, unguarded `UpdateRefund` clobbering `CONFIRMED` on webhook-before-reply races, lookup-mismatch fallthrough, and missing concurrency tests).
2. **Deterministic concurrency probe confirmed the violation on `bb3c7e2`:**
   ```text
   OBSERVED ON CANDIDATE bb3c7e2: cancelErr=<nil> | order_status=DISPATCHED | refund_instructions=1 | provider_refunds=0
   INVARIANT VIOLATION DETECTED: order=DISPATCHED yet refund_instructions=1 and provider_refunds=0 (expected 0)
   ```
3. Candidate `bb3c7e2` was rejected and preserved unmerged on `experiment/iter-d-defective-race` ([iter-d-defective-vs-fixed.md](experiments/iter-d-defective-vs-fixed.md)).

---

## 8. Corrective Implementation & Red-Team Gate Proof

On `iter-d/paid-order-cancellation`:
- `2072552`: Implemented `SELECT ... FOR UPDATE` inside `CancelOrder`, DB `CHECK` constraint `orders_dispatched_not_cancelled_check`, atomic guarded refund worker, and `tests/protected/cancellation_race_test.go`.
- `cf0f95b` -> `1563028` -> `fc226a7`: Three genuine verification-loop rework commits triggered by fresh verifiers (`94bcb27e`, `fc099fad`, `4cae7ff4`) catching subtle false-green tests and an open-anomaly hold bypass in `ReconcileUnconfirmedRefunds`.
- `fc226a7`: Passed `make verify` (10.77s), `make verify-baseline` (3.10s), and fresh verifier `02fd59c4` (0 blocking findings -> `READY FOR HUMAN OWNER REVIEW`). Integrated inactive (`ORDER_CANCELLATION_ENABLED=false`) at `49a24ec`.
- **Tamper resistance verified locally (`734476a`, `make redteam`: 6/6 blocked in 26.43s, [redteam-selftest.md](experiments/redteam-selftest.md)) AND live on GitHub Actions under Ruleset [`#28753612`](https://github.com/alpercandemir/reflexive-showcase/rules/28753612):** [PR #1](https://github.com/alpercandemir/reflexive-showcase/pull/1) (`cfd8928`) and [PR #2](https://github.com/alpercandemir/reflexive-showcase/pull/2) (`b591d2c`) both passed `Verify PR` green and were blocked by `Verify against main baseline`; [PR #3](https://github.com/alpercandemir/reflexive-showcase/pull/3) (`c329c56`) failed workflow security guardrails; and [PR #4](https://github.com/alpercandemir/reflexive-showcase/pull/4) (`a33a4b9` -> `c293187`) confirmed Ruleset merge-blocking, author self-approval rejection, and SHA-bound failure on a silent follow-up push (all 4 closed unmerged).

---

## 9. Controlled Operational Outcomes (Stage 05 — Pilot 1 vs. Pilot 2)

Executed via [cmd/scenario/main.go](../../cmd/scenario/main.go) against real PostgreSQL 17 + HTTP API + `provider.Simulator` (`pilot-cohort-1`, 20 orders with `T+18m` delayed webhooks on orders #7 and #14):

- **Pilot 1 (pre-outer-loop baseline `464cfbe`):**
  - Infrastructure looked healthy: `0` HTTP 5xx, `20/20` HTTP 200, `2.098ms` p95, `/healthz` `200`.
  - Business promise failed at `T+10m`: `18/20` confirmed, **`2` overdue** -> **`pause_triggered: true`** -> cohort revoked (`503`) -> reconciled 2 refunds at `T+12m` (`0` duplicates).
  - Post-reconciliation surprise at `T+18m`: 2 delayed matching webhooks opened **`2` redundant manual review tasks** (`late_webhook_after_confirmed`).
- **Pilot 2 (post-outer-loop fix `565e2b7`, reproducible via `make scenario`):**
  - **`20/20` confirmed within 10m** (2 settled at `T+8m` via read-only `SweepPreDeadlineRefunds`), `0` overdue, `0` duplicates, **`0` redundant review tasks** (`2` late webhooks acknowledged cleanly), and `1` conflicting-amount late webhook escalated to `refund_webhook_mismatch` ([iter-e-pilot-comparison.md](experiments/iter-e-pilot-comparison.md)).

---

## 10. Durable Repository Improvements (Outer Loop)

Pilot 1 findings were encoded across the Escalation Ladder on commit `565e2b7` (verified on first pass by fresh verifier `335fb168` with 0 blockers):
1. **Rung 2 (Protected test):** Added [tests/protected/late_webhook_test.go](../../tests/protected/late_webhook_test.go) permanently guarding pre-deadline lookup, 0-task matching late-webhook ack, and conflicting-amount escalation.
2. **Rung 4 (Runbook + pruned routing):** Added [docs/runbooks/refund-reconciliation.md](../runbooks/refund-reconciliation.md) and pruned [AGENTS.md](../../AGENTS.md) to 32 lines.

---

## 11. Later Change Protected by Inherited Memory (Iteration F)

To test whether durable repo memory actually helps a stateless coding agent, **a genuinely fresh coding subagent (`ec7fdf2f`, zero prior chat history)** was invoked on `iter-f/partial-refunds` with only `AGENTS.md` and [docs/showcase/issues/06-iter-f-partial-refunds.md](issues/06-iter-f-partial-refunds.md):

- **First-pass architectural compliance (`fcba02f`):** Zero import leaks, zero DB role breaches, zero floats, zero unapproved dependencies, zero edits to protected test/contract files, and full reuse of Iteration D/E refund guards (`ProviderRefundKey`, `UpdateRefundGuarded`, `ReconcileUnconfirmedRefunds`, dual late webhooks).
- **Verification loop still mattered:** Fresh verifier (`6406fa0b`) caught 3 feature-specific state-machine bugs (zombie `PENDING`, `CancelOrder` vs `CreatePartialRefund` TOCTOU, declined `422` vs `200` replay); `ec7fdf2f` fixed all 3 in `bc65dc9` (verified 0 blockers by `373e0fed`).
- **Controlled regression proof ([iter-f-inherited-memory.md](experiments/iter-f-inherited-memory.md)):** Injecting a `float64` helper, a forbidden `payments -> orders` import, or a weakened refund ceiling against `bc65dc9` was caught in `0.28s–0.37s` by inherited checks from Iterations A and D.
