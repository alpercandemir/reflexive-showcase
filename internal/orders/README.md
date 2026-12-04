# Orders Module (`internal/orders`)

Owns order creation, retrieval, explicit lifecycle transitions, and dispatch eligibility.

## Boundaries

- Connects to PostgreSQL strictly via `orders_role` (`orders.*` schema only).
- NEVER imports `internal/payments`, `internal/provider`, or `internal/httpapi`.
- All queries require a validated `domain.TenantID`.
- All state transitions are validated through `Status.CanTransitionTo` and append an audit event to `orders.audit_events`.
