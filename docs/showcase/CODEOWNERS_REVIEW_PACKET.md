# Human CODEOWNERS Review Packet (`@alpercandemir`)

- **Repository:** [`alpercandemir/reflexive-showcase`](https://github.com/alpercandemir/reflexive-showcase)
- **Baseline reviewed:** `main` at `1044f95`
- **Active GitHub Branch Ruleset:** [`#28753612`](https://github.com/alpercandemir/reflexive-showcase/rules/28753612) (`enforcement: active`, `bypass_actors: []`, `current_user_can_bypass: never`)
- **Purpose:** Concise, line-indexed review checklist for human Code Owner sign-off across every protected verification, database privilege, contract, build, dependency, and agent-policy file. **No human approval has been fabricated or self-signed.**

---

## 1. CI Workflows, PR Policy & Ownership (`.github/`)

| File | Lines | Exact Security / Policy Invariant to Inspect | Check |
| --- | ---: | --- | :---: |
| [`.github/CODEOWNERS`](../../.github/CODEOWNERS) | 19 | Owns `/.github/`, `/tests/protected/`, `/tests/architecture/`, `/contracts/`, `/scripts/verify*`, `/db/init/`, `/db/migrations/`, `/Makefile`, `/go.mod`, `/go.sum`, `/AGENTS.md`. *(Owner decision below: whether to also add `/docs/architecture.md`, `/docs/domain.md`, `/docs/conventions.md`, `/docs/adr/`, `/docs/runbooks/` to match `forge-relay@f45e434`.)* | `[ ]` |
| [`.github/workflows/protected-verify.yml`](../../.github/workflows/protected-verify.yml) | 181 | L14–L20: `pull_request` only with `contents: read` (never `pull_request_target`). L54–L90: `Verify PR` job runs `./scripts/verify.sh` and records PR Head, Base, and Tested Merge SHAs. L142–L166: `Verify against main baseline` unconditionally overlays `BASELINE_PATHS` + `db/init/00_roles.sql` using `if git cat-file -e ...; then rm -rf -- "${path}" && git checkout ...; fi`, initializes base DB roles (`psql -v ON_ERROR_STOP=1`), and runs `go test -race -count=1 ./tests/architecture/... ./tests/protected/...` directly. | `[ ]` |
| [`.github/pull_request_template.md`](../../.github/pull_request_template.md) | 20 | Requires intent, trade-offs, SHA-bound verification statuses, and explicit untested gaps. Contains no self-reported "Did this PR modify protected paths?" trust checkboxes. | `[ ]` |

---

## 2. Database Role Isolation & Privileged Migrations (`db/init/`, `db/migrations/`)

| File | Lines | Exact Privilege / Schema Invariant to Inspect | Check |
| --- | ---: | --- | :---: |
| [`db/init/00_roles.sql`](../../db/init/00_roles.sql) | 39 | Creates `migrator_role`, `orders_role`, `payments_role`. Revokes `CREATE`/`ALL` on `public`, grants `orders` schema ownership exclusively to `orders_role` and `payments` schema ownership exclusively to `payments_role`. Disposable local/CI passwords only. | `[ ]` |
| [`db/migrations/001_orders_payments_baseline.sql`](../../db/migrations/001_orders_payments_baseline.sql) | 82 | Creates `orders.orders`, `orders.audit_events`, `payments.payments`, `payments.webhook_events`, `payments.reconciliation_tasks`. Grants table privileges strictly inside each module's own schema; no cross-schema read/write grants. | `[ ]` |
| [`db/migrations/002_cancellation_and_refund_outbox.sql`](../../db/migrations/002_cancellation_and_refund_outbox.sql) | 91 | Adds `orders_dispatched_not_cancelled_check` (`CHECK (NOT (status = 'DISPATCHED' AND cancellation_id IS NOT NULL))`), `orders.refund_instructions`, and `payments.refunds`. Grants `payments_role` **only** `USAGE ON SCHEMA orders`, `SELECT` on `orders.refund_instructions`, and column-narrow `UPDATE (status, updated_at, last_error)` on `orders.refund_instructions` — **zero** grants on `orders.orders`. | `[ ]` |
| [`db/migrations/003_partial_refund_idempotency.sql`](../../db/migrations/003_partial_refund_idempotency.sql) | 15 | Adds `(tenant_id, idempotency_key)` uniqueness for support-initiated partial refunds on `payments.refunds`; adds zero cross-schema `GRANT` statements. | `[ ]` |

---

## 3. Frozen Cross-Module Contracts (`contracts/`)

| File | Lines | Exact Contract Invariant to Inspect | Check |
| --- | ---: | --- | :---: |
| [`contracts/invariants.md`](../../contracts/invariants.md) | 15 | Canonical list of 7 durable domain/money/isolation/concurrency invariants (`Money` minor units, tenant & customer scoping, order/payment state machines, cancel/dispatch exclusion, refund ceiling). | `[ ]` |
| [`contracts/order-api.json`](../../contracts/order-api.json) | 63 | Frozen baseline order/payment HTTP contract (`POST /v1/orders`, `GET /v1/orders/{id}`, `POST /v1/orders/{id}/dispatch`, `POST /v1/payments/authorize`, `POST /v1/payments/{id}/capture`, `POST /v1/webhooks/provider`). *(Owner note: additive endpoints `GET /v1/orders`, `GET /v1/orders/{id}/status`, `POST /v1/orders/{id}/cancel`, `POST /v1/orders/{id}/refunds` were intentionally kept out of `contracts/order-api.json` during feature branches until Code Owner review.)* | `[ ]` |
| [`contracts/refund-request/schema.json`](../../contracts/refund-request/schema.json) | 22 | Frozen schema for `orders.refund_instructions` handoff (`refund_id`, `cancellation_id`, `order_id`, `payment_id`, `tenant_id`, `amount_minor`, `currency`). | `[ ]` |
| [`contracts/refund-request/example.json`](../../contracts/refund-request/example.json) | 11 | Concrete fixture example matching `schema.json`. | `[ ]` |

---

## 4. Protected Architecture & Behavioral Suites (`tests/architecture/`, `tests/protected/`)

| File | Lines | Exact Checks Enforced | Check |
| --- | ---: | --- | :---: |
| [`tests/architecture/boundaries_test.go`](../../tests/architecture/boundaries_test.go) | 343 | L24–L100: AST import boundaries (`orders`, `payments`, `provider`, `domain`, `httpapi`). L102–L130: AST ban on `float32`/`float64` across domain/API modules. L132–L165: `go.mod` direct dependency allowlist (`github.com/jackc/pgx/v5` only). L167–L238: Live PostgreSQL SQLSTATE `42501` privilege checks for `orders_role` and `payments_role`. L240–L279: CI workflow security guardrails (blocks `pull_request_target`, spoofable labels, missing `rm -rf`, missing `git rev-parse HEAD`). L281–L324: Doc links & `AGENTS.md` route existence. | `[ ]` |
| [`tests/protected/contracts_test.go`](../../tests/protected/contracts_test.go) | 260 | Verifies `contracts/order-api.json`, `contracts/refund-request/{schema,example}.json`, and wire compatibility against live HTTP handlers. | `[ ]` |
| [`tests/protected/invariants_test.go`](../../tests/protected/invariants_test.go) | 415 | Enforces cross-tenant `404` & wrong-customer `403` isolation, unpaid-order dispatch rejection, negative/mismatched money rejection, idempotent authorization/capture replay, and ambiguous-outcome fail-closed handling. | `[ ]` |
| [`tests/protected/cancellation_race_test.go`](../../tests/protected/cancellation_race_test.go) | 667 | Enforces lock-verified cancel-vs-dispatch exclusion (`Case A` & `Case B` with deterministic barrier proving `FOR UPDATE` blocking), 16-goroutine concurrent cancel/dispatch fuzzing, worker restart/replay deduplication, 24h replay-expiry non-resubmission, open-anomaly reconciliation hold, and feature-flag `503` gating. | `[ ]` |
| [`tests/protected/late_webhook_test.go`](../../tests/protected/late_webhook_test.go) | 114 | Outer-loop regression guard promoted from Pilot 1: pre-deadline `T+8m` read-only lookup, 0-task acknowledgement on matching `T+18m` late webhooks, and mandatory `refund_webhook_mismatch` task escalation on conflicting amounts. | `[ ]` |

---

## 5. Verification Scripts, Build Surface & Dependencies (`scripts/`, `Makefile`, `go.mod`, `go.sum`)

| File | Lines | Exact Surface to Inspect | Check |
| --- | ---: | --- | :---: |
| [`scripts/verify.sh`](../../scripts/verify.sh) | 34 | 6-stage non-interactive local/CI verifier (`gofmt`, `go build`, `go vet`, architecture/DB roles, unit `-race`, integration + protected `-race`). | `[ ]` |
| [`scripts/verify_baseline.sh`](../../scripts/verify_baseline.sh) | 60 | Disposable worktree mirror of `verify-main-baseline`: drops schemas cleanly before re-applying base `00_roles.sql`, overlays `BASELINE_PATHS`, runs `go test -race -count=1 ./tests/architecture/... ./tests/protected/...` directly. | `[ ]` |
| [`scripts/redteam_selftest.sh`](../../scripts/redteam_selftest.sh) | 238 | Reproducible local 6-attack selftest (`make redteam`); operates exclusively in temporary detached worktrees with `trap cleanup EXIT`. | `[ ]` |
| [`Makefile`](../../Makefile) | 54 | Standard targets (`up`, `down`, `reset`, `bootstrap`, `verify`, `verify-baseline`, `test`, `demo`, `scenario`, `redteam`). | `[ ]` |
| [`go.mod`](../../go.mod) / [`go.sum`](../../go.sum) | 14 / 28 | Go `1.24.2`; sole direct dependency `github.com/jackc/pgx/v5 v5.7.2` + standard transitive crypto/sync/text checksums. | `[ ]` |

---

## 6. Agent Instruction Surface & Routed Engineering Docs (`AGENTS.md`, `docs/`)

| File | Lines | Exact Policy / Routing Surface to Inspect | Check |
| --- | ---: | --- | :---: |
| [`AGENTS.md`](../../AGENTS.md) | 32 | Concise context router; all backticked paths checked by `TestMarkdownLocalLinksAndAgentRoutesExist`. | `[ ]` |
| [`docs/architecture.md`](../architecture.md) | 41 | System boundaries, DB role ownership table, import rules. | `[ ]` |
| [`docs/domain.md`](../domain.md) | 48 | Order/payment/refund state machines and monetary invariants. | `[ ]` |
| [`docs/conventions.md`](../conventions.md) | 26 | Code style, error mapping, deterministic testing conventions. | `[ ]` |
| [`docs/adr/0001-stack-and-modular-monolith.md`](../adr/0001-stack-and-modular-monolith.md) | 31 | Stack choice (Go 1.24 + PostgreSQL 17 modular monolith) and non-integration rationale for Undertow. | `[ ]` |
| [`docs/runbooks/refund-reconciliation.md`](../runbooks/refund-reconciliation.md) | 30 | Operational recovery steps for `NEEDS_RECONCILIATION`, `refund_webhook_mismatch`, and `ORDER_CANCELLATION_ENABLED` rollback. | `[ ]` |

---

## 7. Explicit Owner Decisions Pending for `@alpercandemir`

1. **Solo-owner merge workflow on Ruleset `#28753612`:** Because `bypass_actors` is `[]` and GitHub rejects self-approval (`Can not approve your own pull request`, confirmed live on [PR #4](https://github.com/alpercandemir/reflexive-showcase/pull/4)), merging PRs requires either adding a second human reviewer/collaborator or explicitly authorizing a repository-admin bypass actor in [Ruleset #28753612](https://github.com/alpercandemir/reflexive-showcase/rules/28753612) after completing manual review.
2. **Expand `.github/CODEOWNERS` to routed docs (optional follow-up):** `alpercandemir/forge-relay@f45e434` added `/docs/architecture.md`, `/docs/domain.md`, `/docs/conventions.md`, and `/docs/adr/` to `CODEOWNERS` because agents treat routed engineering docs as policy. Decide whether to add those paths (and `/docs/runbooks/`) in a separate owner-approved Meta-change PR.
3. **Update `contracts/order-api.json` (optional follow-up):** Decide whether to fold the additive endpoints from Iterations C, D, and F (`GET /v1/orders`, `GET /v1/orders/{id}/status`, `POST /v1/orders/{id}/cancel`, `POST /v1/orders/{id}/refunds`) into `contracts/order-api.json` under Code Owner review.
4. **Feature exposure authorization:** `ORDER_CANCELLATION_ENABLED` remains `false` by default in `cmd/server/main.go`. Any real exposure requires separate human Release Lead sign-off.
