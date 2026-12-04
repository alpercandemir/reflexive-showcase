# Payments Module (`internal/payments`)

Owns payment authorization, capture, idempotency tracking, provider webhook ingestion, and reconciliation of ambiguous external outcomes.

## Boundaries

- Connects to PostgreSQL strictly via `payments_role` (`payments.*` plus narrow handoff `SELECT`/status `UPDATE` on `orders.refund_instructions`; strictly DENIED on `orders.orders`).
- NEVER imports `internal/orders` or `internal/httpapi`.
- Uses `domain.Clock` (never `time.Now()` directly) so provider replay windows and timeouts stay deterministic.
- Persist deterministic `RefundID` and tenant-namespaced `ProviderRefundKey` BEFORE outbound provider calls; never resubmit blindly past the 24h replay window (lookup or escalate to `NEEDS_RECONCILIATION`).
- Namespace all external provider idempotency keys by `tenant_id` via `ProviderAuthKey`/`ProviderCaptureKey`/`ProviderRefundKey`.
