# Payments Module (`internal/payments`)

Owns payment authorization, capture, idempotency tracking, provider webhook ingestion, and reconciliation of ambiguous external outcomes.

## Boundaries

- Connects to PostgreSQL strictly via `payments_role` (`payments.*` schema only).
- NEVER imports `internal/orders` or `internal/httpapi`.
- Uses `domain.Clock` (never `time.Now()` directly) so provider replay windows and timeouts stay deterministic.
- Never silently retries an `AMBIGUOUS` operation with a fresh provider key; resolve via `ProviderClient.LookupByIdempotencyKey` / reconciliation.
- Namespace all external provider idempotency keys by `tenant_id` (and `payment_id` for captures) via `ProviderAuthKey`/`ProviderCaptureKey`.
