# Issue #05 — Iteration E: Controlled Cancellation Pilot, Reconciliation & Outer-Loop Learning

### Intent & Pilot Protocol
- **Objective:** Execute a controlled 20-order paid cancellation pilot (`pilot-cohort-1`) in an isolated production-like environment (real HTTP API + PostgreSQL 17 dual roles + deterministic provider simulator with controllable clock) to validate real business outcomes against Stage 02 criteria from Issue #04.
- **Risk & owners:** High (staged rollout of money-moving feature + operational recovery)
  - Feature owner: Orders & Payments Leads
  - Rollout owner: Release Lead (controls `ORDER_CANCELLATION_ENABLED` cohort flag)

### Pilot Rollout Criteria (from Issue #04)
- **Cohort isolation:** Enable `ORDER_CANCELLATION_ENABLED` ONLY for `pilot-cohort-1` (control tenant `tenant_control` must remain disabled with `503`).
- **Technical health signals:** HTTP 5xx rate, API p95 latency, `/healthz`.
- **Business outcome signals:**
  - Refunds confirmed within 10-minute SLA (`T+10m`).
  - Duplicate provider transfers (must be `0`).
  - Redundant manual review tasks opened by matching late webhooks (must be `0`).
- **Pause condition:** Any refund unconfirmed past `T+10m` or any duplicate/conflicting refund -> immediately revoke cohort flag, run Payments reconciliation, investigate root cause, and encode durable fixes before running Pilot 2.

### Outer-Loop Intent Revision (Recorded After Pilot 1 Failure)
*(Updated explicitly after Pilot 1 observed 0% HTTP 5xx yet 2/20 refunds overdue at T+10m and 2 redundant `late_webhook_after_confirmed` manual tasks at T+18m.)*
1. **Proactive pre-deadline provider lookup (`T+8m` before `10m` SLA):** Add `Payments.SweepPreDeadlineRefunds(ctx, minAge)` so `SUBMITTED`/`AMBIGUOUS` refunds waiting on delayed provider webhooks are checked via read-only `LookupByIdempotencyKey` before breaching the 10-minute customer SLA (0 duplicate provider calls).
2. **Dual late-webhook handling on already-`CONFIRMED` refunds:**
   - Matching late confirmation (`provider_ref`, `amount_minor`, `currency`, `key` match): acknowledge silently (`refund.late_webhook_acknowledged` audit event + `refund_late_webhooks_acknowledged_total` counter), **0 manual review tasks**.
   - Conflicting late confirmation (amount, currency, or ref differs): preserve recorded `CONFIRMED` refund intact, append `refund.webhook_mismatch` audit event, and open an `OPEN` `refund_webhook_mismatch` alert task for Payments.
3. **Durable repo upgrades:** Promote regression tests to `tests/protected/late_webhook_test.go`, publish `docs/runbooks/refund-reconciliation.md`, route it in `AGENTS.md`, and prune redundant prose in `AGENTS.md`.
