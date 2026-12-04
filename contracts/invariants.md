# Protected Domain Invariants

Changes to this file require CODEOWNERS review. Every invariant below is enforced by executable checks in `tests/protected/` and `tests/architecture/`.

1. **No floating-point money:** All monetary values use integer minor units (`int64`) with explicit ISO-4217 currency.
2. **Tenant isolation:** Every read and mutation is scoped by `domain.TenantID`. Cross-tenant reads or writes are denied.
3. **Database ownership isolation:** `orders_role` cannot write to `payments.*`; `payments_role` cannot write to `orders.orders`.
4. **Explicit order transitions:** Only valid state transitions succeed; dispatching an unpaid order is rejected (`409 Conflict`).
5. **Idempotent payments:** Repeating an authorize or capture call with the same idempotency key never creates a second external provider charge.
6. **Ambiguous outcome safety:** When a provider call times out or returns an ambiguous outcome, the payment is recorded as `AMBIGUOUS` and must be resolved via lookup/reconciliation rather than blindly resubmitting with a new key.
7. **Audit trail completeness:** State-changing order and payment mutations append immutable audit events with correlation IDs.
8. **Cancel/dispatch mutual exclusion:** Competing paid-order cancellation and warehouse dispatch serialize atomically; a `DISPATCHED` order can never receive a cancellation refund instruction.
9. **Single refund per cancellation:** Duplicate cancellation requests, retries, and worker restarts reuse a persisted deterministic `RefundID` and `ProviderRefundKey`, issuing at most one provider refund transfer.
10. **Refund ceiling:** Total non-failed refunds for a payment can never exceed `captured_amount_minor`.
11. **Replay-window expiry safety:** Never blindly resubmit a refund after the provider's 24h idempotency window expires; query via lookup and escalate unresolved transfers to `NEEDS_RECONCILIATION`.
