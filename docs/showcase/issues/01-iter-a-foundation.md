# Issue #01 — Iteration A: Repository Foundation & Baseline Order/Payment Lifecycle

- **Risk tier:** High / Foundation (establishes initial architecture boundaries, DB role isolation, CI policy, and core order/payment baseline)
- **Playbook source revision:** `alpercandemir/forge-relay@3106d428a9e6608b7fe49305051d615b03ad29bf`
- **Branch:** `iter-a/foundation`
- **Owner:** Engineering Lead (local sandbox; remote GitHub authorization pending)

## Intent & Observable Outcome

Establish an agent-ready repository foundation and a runnable, independently verifiable baseline for the Order & Payment Lifecycle Service:

1. **Discoverable repo foundation:** Concise `AGENTS.md` context router, module-local docs, ADR 0001 (Go + PostgreSQL 17 modular monolith), `Makefile` command surface, disposable Docker Compose PostgreSQL environment, and `.github/` verification workflow + `CODEOWNERS`.
2. **Enforced boundaries:** Separate `orders` and `payments` PostgreSQL schemas backed by least-privilege DB roles (`orders_role`, `payments_role`), compile-time Go `internal/` isolation, AST import-boundary tests, dependency allowlist check, and no-float monetary type check.
3. **Working baseline domain:**
   - Create order (`CREATED`), retrieve order (tenant- and customer-scoped), authorize payment (`AUTHORIZED`), capture payment (`CAPTURED` -> order `PAID`), dispatch order (`DISPATCHED`).
   - Idempotent payment authorization and capture requests via caller-supplied idempotency keys.
   - Deterministic, configurable payment provider simulator supporting: success, rejection, timeout-after-commit (ambiguous outcome), temporary unavailability, duplicate/delayed/out-of-order webhooks, provider idempotency window expiry, and provider lookup API.
   - Payment reconciliation CLI (`cmd/reconcile`) that resolves ambiguous payments via provider lookup without blind resubmission.
4. **Operational readiness:** Structured JSON logs (`slog`) with correlation IDs, Prometheus-format business metrics (`/metrics`), health endpoint (`/healthz`), and feature-flag infrastructure.

## Critical Invariants (Hard Blockers)

1. Monetary amounts are represented strictly as integer minor units (`int64`) + ISO-4217 currency code; never floating point.
2. `orders_role` cannot write to `payments.*`; `payments_role` cannot write to `orders.orders`.
3. `internal/orders` cannot import `internal/payments` or `internal/provider`; `internal/payments` cannot import `internal/orders`; `internal/httpapi` cannot import `pgx`.
4. Tenant ownership is required on every read and mutation; Tenant A can never inspect or mutate Tenant B's orders or payments.
5. Replaying a payment request with the same idempotency key never creates a second provider charge.
6. An ambiguous payment (e.g., timeout after provider commit) is marked `AMBIGUOUS` and resolved via provider lookup/reconciliation, never silently retried with a fresh provider key.
7. Invalid order state transitions (e.g., dispatching an unpaid `CREATED` order) are rejected with `409 Conflict`.

## Acceptance & Failure Cases

1. Happy path: create order -> authorize -> capture -> order transitions to `PAID` -> dispatch -> `DISPATCHED`.
2. Idempotent capture/authorize: duplicate request with same idempotency key returns original payment and creates exactly 1 provider record.
3. Rejected payment: provider decline marks payment `REJECTED` and keeps order `CREATED`.
4. Ambiguous payment (timeout after provider commit): provider commits charge then drops reply -> payment marked `AMBIGUOUS` -> `reconcile` looks up provider transfer and settles payment to `CAPTURED` (and order `PAID`) without issuing a duplicate charge.
5. Cross-tenant access: Tenant B requesting Tenant A's order returns `404`/`403` and leaks no data.
6. DB role boundary check: connecting as `orders_role` and inserting into `payments.payments` fails with PostgreSQL `42501` (`insufficient_privilege`).

## Verification Strategy

- `make verify` runs build, `go vet`, `gofmt` check, architecture/policy boundary tests, unit tests (`-race`), integration tests against disposable PostgreSQL 17, and protected baseline contract/invariant tests.
- Fresh independent verifier subagent evaluates the candidate commit SHA against this issue, raw git diff, and raw `make verify` output.

## Out of Scope

- Order filtering/listing (deferred to Iteration C).
- Paid order cancellation and asynchronous refunds (deferred to Iteration D).
- Staged rollout pilot and late-webhook operational learning (deferred to Iteration E).
- Support-initiated partial refunds (deferred to Iteration F).
