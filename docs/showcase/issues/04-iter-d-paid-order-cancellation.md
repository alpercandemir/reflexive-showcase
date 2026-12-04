# Issue #04 — Iteration D: Paid Order Self-Service Cancellation & Asynchronous Refund

### Intent & Contract
- **Problem:** Customers cannot cancel paid orders awaiting warehouse dispatch without contacting support.
- **Observable outcome:**
  - Customers can submit `POST /v1/orders/{id}/cancel` (scoped by `X-Tenant-ID` and `X-Customer-ID`) for paid orders that have not yet been committed to dispatch.
  - Observable states:
    - Order `CANCELLED`: order cannot be dispatched; exactly one refund instruction is recorded.
    - Refund `PENDING` / `SUBMITTED`: refund instruction recorded in transactional outbox; provider settlement in progress or awaiting confirmation.
    - Refund `CONFIRMED`: Payments matched an issued provider transfer to the cancellation.
    - Refund `NEEDS_RECONCILIATION`: provider outcome unresolved (e.g., past 24h replay window with no confirmed match); escalated to `payments.reconciliation_tasks` without unsafe resubmission.
- **Risk & owners:** High (money movement, irreversible external provider refunds, concurrent order-state transitions)
  - Feature / merge owner: Orders & Payments Leads (remote CODEOWNERS approval pending)
  - Rollout owner: Release Lead (separate authorization required before enabling pilot cohort)

### Acceptance & Failure Cases
1. **Cancel commits before dispatch:** Order transitions `PAID -> CANCELLED`, subsequent `DispatchOrder` is refused (`409 Conflict`), exactly 1 refund instruction is persisted, and Payments worker issues 1 provider refund transfer.
2. **Dispatch commits before cancel (concurrent race):** Warehouse commits `PAID -> DISPATCHED` while customer submits cancel concurrently -> order remains `DISPATCHED`, cancel is refused (`409 Conflict`), and **0 refund instructions / 0 provider transfers** are created.
3. **Duplicate cancel clicks:** Repeating `POST /v1/orders/{id}/cancel` on an already-cancelled order returns `200 OK` with existing cancellation and refund status, issuing at most 1 refund instruction and at most 1 provider transfer.
4. **Authorization boundaries:** Customer B cannot cancel Customer A's order (`403 Forbidden`); Tenant B cannot cancel Tenant A's order (`404 Not Found`); unpaid `CREATED` orders cannot be cancelled via paid-cancellation refund flow (`409 Conflict`).
5. **Worker crash / dropped provider reply within 24h replay window:** Worker persists deterministic `RefundID` and namespaced `ProviderRefundKey` BEFORE outbound provider call. If provider commits transfer and drops reply (or worker crashes before recording `provider_refund_ref`), restarting and replaying within 24h returns the original transfer -> **1 total provider refund**.
6. **Provider idempotency window expiry (>24h):** If a pending/ambiguous refund is retried after the 24h provider replay window expires, Payments **must NOT blindly resubmit** `provider.Refund`; it must perform `LookupByIdempotencyKey` and either confirm the matched transfer or escalate to `NEEDS_RECONCILIATION` (`payments.reconciliation_tasks`).
7. **Duplicate/delayed provider webhook:** `refund.confirmed` webhooks deduplicate by `event_id` and transition `SUBMITTED`/`AMBIGUOUS` refunds to `CONFIRMED`.

### Invariants (Hard Blockers)
- At most one monetary refund transfer per cancelled order across concurrent requests, retries, and worker restarts.
- A dispatched order can never have a cancellation refund instruction issued.
- A customer may cancel only their own order within their tenant.
- Total refunded amount for a payment can never exceed `captured_amount_minor`.
- Orders module still writes only `orders.*` (`orders.orders`, `orders.refund_instructions`, `orders.audit_events`) via `orders_role`; Payments reads/updates handoff status on `orders.refund_instructions` and writes `payments.*` via `payments_role`, never touching `orders.orders`.

### Rollout & Pause Criteria
- **Merge strategy:** Inactive behind feature flag `ORDER_CANCELLATION_ENABLED=false` by default (flag check returns `403`/`503` when disabled for tenant/cohort).
- **Pilot cohort:** 20-order staffed cohort (`pilot-cohort-1`), separately enabled in Iteration E.
- **Customer signal to watch:** 100% of refunds confirmed within 10 minutes of cancellation; 0 duplicate transfers; >=90% of eligible cancellations complete without manual support.
- **Pause & reconcile if:** Any refund remains unconfirmed past 10 minutes or any duplicate/conflicting refund occurs -> pause intake flag immediately; Payments reconciles in-flight refunds.

### Out of Scope
- Post-dispatch returns and partial goodwill refunds (partial refunds deferred to Iteration F).
- Proactive pre-deadline lookup before 10-minute SLA (evaluated during Iteration E pilot).
