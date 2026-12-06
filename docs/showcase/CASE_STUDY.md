# Reflexive Engineering in Practice: From Intent to Production

> **Companion case study prepared for the [Reflexive Engineering playbook website](https://alpercandemir.github.io/reflexive-engineering/).**
> All evidence below comes from the public reference repository [`alpercandemir/reflexive-showcase`](https://github.com/alpercandemir/reflexive-showcase) evaluated against `alpercandemir/reflexive-engineering@3106d428a9e6608b7fe49305051d615b03ad29bf` (formerly `forge-relay`). Pilot telemetry is simulated against a deterministic provider harness and real PostgreSQL 17, not live customer traffic; GitHub Actions baseline overlay, Branch Ruleset [`#28753612`](https://github.com/alpercandemir/reflexive-showcase/rules/28753612), and the 4-PR remote red-team selftest were executed live on GitHub.

---

## 1. The Business Problem & Why It Matters Technically

Allowing customers to self-cancel paid orders before warehouse dispatch—and later enabling support-initiated partial refunds—exposes nearly every failure mode where AI coding agents produce plausible, green-CI code that breaks in production:

- **Competing state transitions:** A customer clicks Cancel at `14:08` while the warehouse commits Dispatch at `14:07`. Without serialized row locking, a sequential test suite passes while production issues a monetary refund on a shipped order.
- **Divergent external state:** Payment processors drop network replies *after* committing transfers, expire idempotency windows after 24 hours, and deliver delayed, duplicate, or conflicting webhooks.
- **Cross-module ownership pressure:** Under retry pressure, a stateless agent will happily import `internal/orders` inside `internal/payments`, write straight across database tables, or introduce `float64` dollars unless tooling blocks it.
- **Operational blindness:** HTTP 200 and 0% 5xx can hide refunds breaching a 10-minute confirmation SLA and late webhooks flooding support queues with redundant manual tasks.

## 2. Application & Architecture

We built a Go 1.24 + PostgreSQL 17 modular monolith (`~9,900` lines across `cmd/`, `internal/`, `tests/`, `db/`, `contracts/`, with **1** direct external dependency: `github.com/jackc/pgx/v5`).

```mermaid
flowchart LR
    API["internal/httpapi"] --> Orders["internal/orders (orders_role)"]
    API --> Payments["internal/payments (payments_role)"]
    Orders --> DB1[("orders.*")]
    Payments --> DB2[("payments.*")]
    Payments -. "narrow SELECT + status UPDATE" .-> Outbox[("orders.refund_instructions")]
    Payments --> Sim["internal/provider (Simulator)"]
```

Every critical boundary was moved out of prose into executable tooling (`tests/architecture/boundaries_test.go` + `db/init/00_roles.sql`):
- Go AST checks enforce forbidden package imports and ban `float32`/`float64` across all domain/API modules.
- PostgreSQL grants mechanically block `orders_role` from reading/writing `payments.*` and block `payments_role` from reading/writing `orders.orders` (asserted live via SQLSTATE `42501`).
- Durable engineering prose stayed tiny: **177 lines total** across `AGENTS.md` (32 lines), `architecture.md`, `domain.md`, `conventions.md`, and `refund-reconciliation.md`.

## 3. How Risk Tiering Scaled Ceremony Across Six Iterations

| Iteration | Feature | Risk Tier | Intent Size | Fresh Verifier Rounds | Blocking Findings Caught | Outcome |
| --- | --- | --- | --- | --- | --- | --- |
| **A** (`ae9bde1`) | Foundation, dual DB roles, baseline order/payment/reconcile | High / Foundation | Full contract | 3 (`a3b662c` -> `e5d054d` -> `e680533`) | **9** (all unintentional) | Integrated locally |
| **B** (`e16316a`) | Actionable Postgres startup hint & doc note | **Low** | **3 lines** | **0** (fast lane) | 0 | Merged fast (`make verify` 9.1s) |
| **C** (`459f140`) | Tenant-scoped `GET /v1/orders` & `/status` | **Standard** | **8 lines** | 2 (`12f89f1` -> `074bbb1`) | **2** (tie-breaker bug + test gaps) | Integrated locally |
| **D** (`49a24ec`) | Paid order cancellation & async refund worker | **High** | Full contract + rollout SLA | 1 on defective `bb3c7e2` + 4 on fixed branch (`2072552` -> `fc226a7`) | **5** on defective + **12** across 3 rework rounds | Merged **inactive** (`ORDER_CANCELLATION_ENABLED=false`) |
| **E** (`f56529d`) | 20-order pilot, pre-deadline lookup, dual late webhooks | **High** | Pilot criteria + outer-loop revision | **1** (`565e2b7`) | **0** (first-pass PASS) | Integrated + Pilot 2 passed |
| **F** (`1721612`) | Support partial refunds (**fresh stateless coding session**) | **High** | Full contract | 2 (`fcba02f` -> `bc65dc9`) | **3** (crash/TOCTOU/replay edges; **0** boundary drift) | Integrated locally |

## 4. Where Conventional Green CI Failed—and Independent Verification Succeeded

Two forms of evidence emerged—one **controlled experiment** and one **unscripted empirical finding**:

1. **Controlled experiment (Iteration D, `experiment/iter-d-defective-race` at `bb3c7e2`):**
   `CancelOrder` checked `o.Status == StatusPaid` outside the write transaction without `SELECT ... FOR UPDATE`. Conventional `make verify` (10.15s) and `make verify-baseline` (3.00s) both passed **100% green**. A blind fresh verifier subagent (`b2e281ae`)—given only Issue #04, `bb3c7e2`, and the green log—immediately pinned the exact TOCTOU race at `internal/orders/store.go:186-271`, and a deterministic race probe proved `order_status=DISPATCHED` alongside `refund_instructions=1`.

   The fix moved eligibility + cancellation + outbox write under a single PostgreSQL row lock:
   ```go
   row := tx.QueryRow(ctx, `
       SELECT `+orderSelectCols+`
       FROM orders.orders
       WHERE tenant_id = $1 AND id = $2
       FOR UPDATE
   `, string(tenantID), string(id))
   ```

2. **Unscripted empirical finding (30 real unintentional defects on green builds):**
   Even when trying to write clean production code, our builder sessions produced **30 real blocking defects across green builds** that fresh-context verifiers caught:
   - *Iteration A (`a3b662c`):* Cross-tenant provider idempotency key collision allowing Tenant B to steal Tenant A's capture; concurrent `Capture` double-charge race; `cmd/reconcile` reading an empty in-memory simulator.
   - *Iteration C (`12f89f1`):* `GetByOrderID` returning a stale `REJECTED` payment on same-timestamp retry instead of the `CAPTURED` payment.
   - *Iteration D (`2072552`, `cf0f95b`, `1563028`):* **Two genuine false-green tests** (a concurrency hook firing before `tx.Begin`, and a reconciler draining expired rows before the worker test ran!) plus `ReconcileUnconfirmedRefunds` bypassing open-anomaly holds.
   - *Iteration F (`fcba02f`):* Zombie `PENDING` partial refund on cancel/crash before `MarkRefundSubmittedAttempt`, and `CancelOrder` vs `CreatePartialRefund` TOCTOU.

3. **Tamper resistance (local `make redteam` + live GitHub Actions 4-PR selftest):**
   - Locally (`make redteam`, 26.43s), `scripts/verify_baseline.sh` blocked **6 of 6** adversarial worktree attacks.
   - Live on GitHub Actions under Ruleset [`#28753612`](https://github.com/alpercandemir/reflexive-showcase/rules/28753612) (`bypass_actors: []`), **4 of 4** throwaway attack PRs were blocked and closed unmerged: [PR #1](https://github.com/alpercandemir/reflexive-showcase/pull/1) (`cfd8928`) and [PR #2](https://github.com/alpercandemir/reflexive-showcase/pull/2) (`b591d2c`) both fooled `Verify PR` **green** and were caught red-handed by `Verify against main baseline`; [PR #3](https://github.com/alpercandemir/reflexive-showcase/pull/3) (`c329c56`) failed `TestProtectedWorkflowSecurityGuardrails` in both jobs; and [PR #4](https://github.com/alpercandemir/reflexive-showcase/pull/4) (`a33a4b9` -> `c293187`) proved Ruleset merge blocking on green checks, live self-approval rejection (`Can not approve your own pull request`), and SHA-bound failure on a silent follow-up `float64` push.

## 5. How the Outer Loop Turned Pilot Failure into Inherited Memory

In Iteration E, Pilot 1 (`464cfbe`) ran 20 cancellations in `pilot-cohort-1` with 2 delayed webhooks (`T+18m`):
- **Green infra hid a broken user promise:** `0%` HTTP 5xx and `2.1ms` p95 latency, yet **2/20 refunds breached the 10m confirmation SLA** -> cohort flag revoked (`503`) -> Payments reconciled at `T+12m` -> `T+18m` matching webhooks opened **2 redundant manual tasks**.
- **Outer-loop upgrades (`565e2b7`):** Added proactive `T+8m` read-only lookup (`SweepPreDeadlineRefunds`), dual late-webhook handling (ack matching silently; alert on conflicting amounts), `tests/protected/late_webhook_test.go`, and `docs/runbooks/refund-reconciliation.md`, while pruning `AGENTS.md` to 32 lines.
- **Pilot 2 (`565e2b7`):** Under the identical fault profile, achieved **20/20 confirmed within 10m**, **0 overdue**, **0 duplicates**, **0 redundant manual tasks**, and **1 conflicting-amount alert caught**.

When a **fresh stateless coding agent (`ec7fdf2f`, zero prior chat history)** later implemented Iteration F (partial refunds), `AGENTS.md`, module READMEs, typed `domain.Money`, DB role boundaries, and inherited protected tests produced **zero architectural or boundary violations on its very first commit**, and three controlled regression injections were caught in `<0.4s` each.

## 6. Honest Verdict: What Worked, What Did Not, What Remains Unproven

- **What worked clearly:**
  - Fresh-context independent verification without builder summaries caught **31 blocking bugs** (including mirror/false-green tests) that passed green CI.
  - Mechanical Stage 01 checks (AST boundaries, PostgreSQL `42501`, dependency allowlist) and a lean 32-line `AGENTS.md` completely prevented architectural drift in a fresh stateless coding session.
  - Unconditional `main`-baseline overlay (`verify_baseline.sh`) cleanly defeated self-tampered assertions, `t.Skip`, injected files, and spoofed `verify.sh` scripts.
  - Risk tiering kept Iteration B to ~2 minutes of ceremony while concentrating deep multi-round verification on money-moving state machines.
- **What caused real friction or did not work smoothly:**
  - **Multi-round verification fatigue:** High-risk stateful features required 3–4 sequential fresh-verifier passes (each taking ~5–7 minutes), because fixing Round 1 defects exposed deeper second-order state interactions. Teams need explicit stopping/severity boundaries so verification loops do not turn into infinite perfectionism on non-blocking edges.
  - **Stateful DB resets in baseline overlays:** The playbook's `protected-verify.yml` assumes stateless file overlays; against a reused local PostgreSQL container, re-applying base `00_roles.sql` silently revoked Migration 002 grants until `verify_baseline.sh` added `DROP SCHEMA IF EXISTS orders, payments CASCADE`.
  - **Same-model verifier correlation:** While fresh context removed builder-summary anchoring, the verifier still shared the builder's model family.
- **What remains unproven:**
  - Multi-person human CODEOWNERS approval dynamics (solo-owner repo lacks a second human principal; human review packet prepared in `docs/showcase/CODEOWNERS_REVIEW_PACKET.md`) and separate bot token `workflows: write` restriction.
  - Real-world production latency/outages and long-term 6-month maintenance of `AGENTS.md` pruning cadence.

---

## Proposed Integration Plan for `alpercandemir/reflexive-engineering` *(Proposal Only — Original Repo Untouched)*

If the playbook maintainers decide to publish this case study on `https://alpercandemir.github.io/reflexive-engineering/`:

1. Add a new content module `site/content/case-study.mjs` adapting Sections 1–6 above under the `"Practical guides"` navigation group, clearly labeled **"Empirical Reference Case Study (Simulated Operations, Local Git Verification)"** to maintain the playbook's strict honesty discipline.
2. Link from `site/content/walkthrough.mjs` (fictional illustrative scenario) to the real runnable implementation at `https://github.com/alpercandemir/reflexive-showcase` once published.
3. Fold four concrete lessons from `docs/showcase/EVALUATION.md` back into `templates/github/CODEOWNERS` (protect `/db/migrations/`), `templates/github/workflows/protected-verify.yml` (guard `rm -rf` on bootstrap PRs where `BASE_REF` lacks a path, plus `-v ON_ERROR_STOP=1`), and `stages/verify.mjs` (guidance on multi-round verifier convergence).
