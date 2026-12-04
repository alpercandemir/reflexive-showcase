# Orders Module (`internal/orders`)

Owns order creation, retrieval, explicit lifecycle transitions, and dispatch eligibility.

## Boundaries

- Connects to PostgreSQL strictly via `orders_role` (`orders.*` schema only, including transactional outbox `orders.refund_instructions`).
- NEVER imports `internal/payments`, `internal/provider`, or `internal/httpapi`.
- All queries require a validated `domain.TenantID`.
- All state transitions (`CREATED -> PAID -> DISPATCHED | CANCELLED`) are serialized under `SELECT ... FOR UPDATE`, validated through `Status.CanTransitionTo`, and append an audit event to `orders.audit_events`.
