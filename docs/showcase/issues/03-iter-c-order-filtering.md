# Issue #03 — Iteration C: Tenant-Scoped Order Filtering & Order Status Reporting

### Intent
- **Outcome:** Callers can filter orders via `GET /v1/orders` (by optional `status`, `customer_id`, `from`/`to` RFC3339 timestamps, and `limit`) and inspect a combined order + latest payment summary via `GET /v1/orders/{id}/status` without breaching Orders/Payments module boundaries. Also map `ErrProviderDeclined` to HTTP `422` (follow-up from PR #01).
- **Edge cases to handle:**
  1. Cross-tenant isolation: `GET /v1/orders` under Tenant B never returns Tenant A's orders; passing `X-Customer-ID` restricts results strictly to that customer and rejects conflicting `customer_id` query overrides (`403 Forbidden`).
  2. Validation edges: invalid `status`, malformed RFC3339 `from`/`to`, `from > to`, or out-of-range `limit` (`<= 0` or `> 100`) returns `400 Bad Request`; order with no payment yet returns `payment: null` on `/status`.
- **Invariant (must stay true):** Tenant isolation (`ListOrders` requires a validated `domain.TenantID` via typed `orders.ListFilter`), Orders/Payments import and DB role separation remain intact (`httpapi` composes `/status` across services without cross-module coupling).
- **Out of scope:** Cursor pagination tokens, full-text search, cancellation/refunds (Iteration D).
- **Owner & risk:** Engineering Lead · Standard
- **Independent check:** `make verify`, `make verify-baseline` against `main`, plus fresh independent verifier subagent reviewing the candidate SHA against this issue.
