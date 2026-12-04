# Runbook: Refund Reconciliation & Pilot Pause Recovery

Use this runbook whenever cancellation refunds breach the 10-minute confirmation SLA or `payments.reconciliation_tasks` records an open anomaly.

## 1. Pause Exposure Immediately

1. Revoke the affected cohort from `ORDER_CANCELLATION_COHORTS` (or set `ORDER_CANCELLATION_ENABLED=false`).
2. Verify intake returns `503 Service Unavailable` for new cancel requests while in-flight refunds remain inspectable via `GET /v1/orders/{id}/refunds`.
3. Do **not** roll back code as a substitute for reconciling external transfers—code reverts do not undo external provider refunds.

## 2. Reconcile Overdue or Ambiguous Refunds Safely

Run the reconciliation CLI against the shared provider ledger:

```bash
PROVIDER_STATE_FILE=./tmp/provider_state.json make reconcile
```

- `SweepPreDeadlineRefunds` (automatic at `T+8m`) and `ReconcileUnconfirmedRefunds` perform read-only `LookupByIdempotencyKey` queries.
- Never manually resubmit a refund past the provider's 24-hour replay window without confirming 0 existing transfers in the provider ledger.

## 3. Handle Open Anomaly Tasks

Inspect open rows in `payments.reconciliation_tasks` (`status = 'OPEN'`):

| Reason | Meaning | Action |
| --- | --- | --- |
| `replay_window_expired` | No transfer confirmed before 23h/24h replay expiry | Confirm external provider statement; if absent, issue a fresh supervised refund; if present, record `provider_refund_ref` |
| `refund_webhook_mismatch` / `provider_amount_mismatch` | Provider reported a different amount/currency than recorded | **Hold auto-confirmation** (enforced by `UpdateRefundGuarded`); audit ledger diff with Payments owner |
| `provider_duplicate_transfers` | Multiple provider transfers found for one `ProviderRefundKey` | Halt affected tenant, escalate to Payments finance lead for external reversal |
