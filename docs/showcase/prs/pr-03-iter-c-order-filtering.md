# PR #03 — Iteration C: Tenant-Scoped Order Filtering & Combined Status Reporting

## Intent & Risk
- **Issue / Intent:** `docs/showcase/issues/03-iter-c-order-filtering.md`
- **Branch:** `iter-c/order-filtering-and-status` -> `main` (local sandbox integration; remote GitHub PR approval pending)
- **Risk tier:** `[x] Standard`
- **Key trade-offs:**
  - Enforced tenant scoping at the type level via `orders.ListFilter` with unexported `tenantID` (`NewListFilter(tenantID)` — Escalation Ladder Rung 1).
  - Composed `GET /v1/orders/{id}/status` inside `internal/httpapi` so `orders` and `payments` retain zero cross-imports and isolated DB roles.
  - Mapped `domain.ErrProviderDeclined` to HTTP `422` (PR #01 follow-up).

## Verification & Revision Trail (SHA-Bound Proof)

| Candidate SHA | `make verify` | `make verify-baseline` (vs `main` `e16316a`) | Fresh Independent Verifier | Verdict |
| --- | --- | --- | --- | --- |
| `12f89f18b4763b6ae5212f20499977b4ed7cdc9c` | PASSED (8.64s) | PASSED (2.88s) | `cf0b0526` — **2 blocking findings** (`GetByOrderID` returned stale `REJECTED` row on same-timestamp retry; missing coverage for HTTP `422`, `/status` authz, `limit` truncation, malformed timestamps) | **RETURN TO EXECUTION** |
| `074bbb1cd5f4c1051573bf5fe9974196223d9fe3` | PASSED (8.61s) | PASSED (2.92s) | `49d6a7f7` — **0 blocking findings** (5 non-blocking observations recorded) | **READY FOR HUMAN OWNER REVIEW** |

- **Protected paths modified:** `false` (all baseline tests, contracts, DB init/migrations, and workflows untouched).
- **Explicit untested gaps:** Combined multi-filter queries simultaneously, header-only `X-Customer-ID` without `?customer_id=` assertion (restored coverage recommended in follow-up), customer composite DB index under high cardinality, and remote GitHub CI execution.
