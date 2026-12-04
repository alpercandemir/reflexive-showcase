# Experiment Log: Iteration E — Pilot 1 vs. Pilot 2 Operational Comparison

All measurements below were collected from deterministic executions of `cmd/scenario` against real PostgreSQL 17 (`orders_role` & `payments_role`), real HTTP API handlers, real `RefundWorker`, and deterministic `provider.Simulator` with controllable `ManualClock`. These are **simulated operational experiments**, not live customer production traffic.

## Fault Profile (Identical Across Both Pilots)

- Cohort: `pilot-cohort-1` (20 paid orders requesting self-service cancellation; `ORDER_CANCELLATION_ENABLED` disabled for `tenant_control`).
- Orders #1–#6, #8–#13, #15–#20 (18 orders): async provider settlement (`PENDING` -> `refund.confirmed` webhook at `T+1m..T+3m`).
- Orders #7 and #14 (2 orders): async provider settlement with delayed `refund.confirmed` webhook at `T+18m` (past the `10m` customer SLA).
- Conflicting late-webhook probe on already-confirmed Order #1: `refund.confirmed` arriving with `amount_minor - 500`.

## Observed Side-by-Side Outcomes

| Signal / Metric | Pilot 1 (Commit `464cfbe`, pre-outer-loop) | Pilot 2 (Commit `565e2b7`, post-outer-loop) |
| --- | --- | --- |
| Control tenant (`tenant_control`) blocked (`503`) | `true` | `true` |
| HTTP 5xx errors / 2xx successes | `0` / `20` (`0%` 5xx) | `0` / `20` (`0%` 5xx) |
| Local API p95 latency | `2.098 ms` | `2.901 ms` |
| `/healthz` status | `200` | `200` |
| **Refunds confirmed within 10m SLA** | **`18 / 20`** | **`20 / 20`** (2 settled via `T+8m` pre-deadline lookup) |
| **Refunds overdue at `T+10m`** | **`2`** | **`0`** |
| **Pause criterion triggered?** | **`true`** (cohort revoked; follow-up blocked `503`) | **`false`** |
| Manual reconciliations required at `T+12m` | `2` | `0` |
| Provider refund transfers / duplicates | `20` / `0` | `20` / `0` |
| Delayed matching webhooks arriving at `T+18m` | `2` | `2` |
| **Redundant manual review tasks opened** | **`2`** (`late_webhook_after_confirmed`) | **`0`** |
| Late webhooks cleanly acknowledged metric | `0` | `2` |
| Conflicting-amount late webhook escalated | `true` (`refund_webhook_mismatch`) | `true` (`refund_webhook_mismatch`) |
| Simulated rollout verdict | `HOLD_AND_PAUSE` | `ELIGIBLE_FOR_EXPANSION` *(human Release Lead sign-off still pending for real production)* |

## Outer-Loop Durable Repository Upgrades

1. **Code + Worker (Stage 03):** `payments.Service.SweepPreDeadlineRefunds(ctx, minAge)` wired into `cmd/server/main.go` + dual matching/conflicting late-webhook handling in `ApplyRefundWebhookTx`.
2. **Protected Regression Suite (Stage 04, Rung 2):** `tests/protected/late_webhook_test.go` permanently guards pre-deadline lookup, 0-task matching late-webhook ack, and conflicting-amount escalation.
3. **Runbook & Pruned Context (Stage 01, Rung 4):** Added `docs/runbooks/refund-reconciliation.md`, routed it in `AGENTS.md`, and pruned `AGENTS.md` to 32 concise lines.

## Reproduction

```bash
make up
make scenario         # Runs Pilot 2 (20-order post-outer-loop scenario)
git show 464cfbe      # Inspect Pilot 1 pre-outer-loop baseline commit
```
