# Issue #06 — Iteration F: Support-Initiated Partial Refunds (Inherited Repository Memory)

### Intent & Contract
- **Problem:** Support operators need to issue partial refunds (e.g., damaged item, shipping fee adjustment, goodwill credit) on captured orders—including orders already `DISPATCHED`—without cancelling the entire order.
- **Observable outcome:**
  - `POST /v1/orders/{id}/refunds` (tenant-scoped via `X-Tenant-ID`) accepts JSON `{ "amount_minor": <int64>, "currency": "<ISO-4217>", "reason": "<string>", "idempotency_key": "<string>" }` (or `Idempotency-Key` header) and returns `201 Created` with the created/settled `payments.Refund` record (`200 OK` or `201 Created` on idempotent replay returning the exact same `Refund`).
  - Allowed on orders in `PAID` or `DISPATCHED` status (with a `CAPTURED` payment). Rejected with `409 Conflict` on `CREATED` or `CANCELLED` orders (or when payment is not `CAPTURED`).
  - Multiple partial refunds are allowed on the same order as long as `SUM(non-failed refunds) <= captured_amount_minor`.
  - **Two distinct partial refunds with identical amounts** (different `idempotency_key`s, e.g., two separate \$10.00 partial refunds on a \$50.00 order) MUST BOTH SUCCEED as distinct refund records and distinct provider transfers—never falsely deduplicated by amount alone!
  - Repeating the same `idempotency_key` for the same tenant+order+amount+currency+reason returns the existing refund idempotently with 0 additional provider transfers; reusing the same `idempotency_key` with a different order, amount, or currency returns `409 Conflict`.
  - Partial refunds reuse the exact same provider safety properties: integer `domain.Money` (no floats), stable persisted `RefundID` + tenant-namespaced `ProviderRefundKey` persisted BEFORE outbound provider call, fail-closed `AMBIGUOUS` handling on provider timeout/503 (resolved via lookup/reconciliation, never blind retry), and full audit trail with `correlation_id`.
- **Risk & owners:** High (money movement, cumulative refund ceiling, idempotency semantics)
  - Feature / merge owner: Payments Lead (remote CODEOWNERS review pending if any migration/protected path is added)

### Acceptance & Failure Cases
1. **Two distinct partial refunds with identical amounts:** On a \$50.00 (`5000`) `DISPATCHED` order, issue \$15.00 (`1500`, key `part_1`) then another \$15.00 (`1500`, key `part_2`) -> both succeed (`CONFIRMED` or `SUBMITTED`), 2 distinct refund IDs, 2 provider refund transfers, total refunded = `3000`.
2. **Cumulative refund ceiling (`SUM <= captured_amount_minor`):** A third partial refund of \$25.00 (`2500`, key `part_3`) on the same \$50.00 order (`3000 + 2500 > 5000`) MUST be rejected with `409 Conflict` and issue 0 provider transfers; a third partial refund of exactly \$20.00 (`2000`, key `part_4`) MUST succeed (total = `5000`).
3. **Idempotent replay & payload mismatch:** Replaying `part_1` returns the original `Refund` with no additional provider transfer; reusing `part_1` for a different order or different amount returns `409 Conflict`.
4. **Concurrent ceiling protection:** Two concurrent partial refund requests of \$30.00 (`3000`) each on a \$50.00 order (`3000 + 3000 > 5000`) -> strictly ONE succeeds and ONE fails with `409 Conflict`, never exceeding \$50.00 at the provider!
5. **Ambiguous partial refund + reconciliation + late webhook:** Provider timeout-after-commit on a partial refund persists `AMBIGUOUS` (never blind retry); `ReconcileUnconfirmedRefunds` confirms it via lookup with 1 transfer; matching late `refund.confirmed` webhook acknowledges cleanly with 0 redundant manual tasks!
6. **Tenant & status boundaries:** Cross-tenant `POST /v1/orders/{id}/refunds` returns `404 Not Found`; unpaid `CREATED` or `CANCELLED` order returns `409 Conflict`; `0`/negative amount or mismatched currency returns `400 Bad Request`.

### Invariants (Hard Blockers)
- All existing baseline invariants (`contracts/invariants.md` #1–#11) must continue to pass untouched (`make verify` and `make verify-baseline`).
- Do NOT edit `tests/protected/`, `tests/architecture/`, `contracts/`, `.github/`, or `scripts/verify*`.
- Preserve `orders_role` vs `payments_role` DB isolation, `internal/` import boundaries, dependency allowlist (`pgx/v5` only), and no-float money rules.

### Out of Scope
- Changing full paid-order cancellation behavior (`POST /v1/orders/{id}/cancel`).
- Adding new third-party Go dependencies.
