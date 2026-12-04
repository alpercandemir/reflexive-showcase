# PR #04 — Iteration D: Paid Order Cancellation & Asynchronous Refund Worker

## Intent & Risk
- **Issue / Intent:** `docs/showcase/issues/04-iter-d-paid-order-cancellation.md`
- **Branch:** `iter-d/paid-order-cancellation` -> `main` (local sandbox inactive merge; remote CODEOWNERS & Release Lead approvals pending)
- **Risk tier:** `[x] High` · `[x] Meta-change (CI / tests / policy)`
- **Key trade-offs:**
  - Serialized competing `CancelOrder` and `DispatchOrder` transitions via PostgreSQL `SELECT ... FOR UPDATE` inside `orders.orders` plus a `CHECK` constraint preventing `DISPATCHED` orders from holding cancellation metadata.
  - Preserved strict DB role boundaries: `orders_role` writes `orders.refund_instructions` (transactional outbox) and remains denied on `payments.*`; `payments_role` gets narrow `SELECT` and handoff-column `UPDATE` on `orders.refund_instructions` while remaining strictly denied (`42501`) on `orders.orders` and `orders.audit_events`.
  - Persisted deterministic `RefundID` + tenant-namespaced `ProviderRefundKey` BEFORE outbound provider calls, enforced 23h safe replay ceiling with lookup/escalation past 24h expiry, and enforced atomic open-anomaly holds inside `UpdateRefundGuarded`.

## Verification & Revision Trail (SHA-Bound Proof)

| Candidate SHA | Branch | `make verify` | `make verify-baseline` | Independent Verification | Verdict |
| --- | --- | --- | --- | --- | --- |
| `bb3c7e2a00339a2106760bdf6960868045e64815` | `experiment/iter-d-defective-race` (UNMERGED) | **PASSED** (10.15s) | **PASSED** (3.00s) | Blind verifier `b2e281ae` caught TOCTOU race (`store.go:186-271`) + 4 other blockers; race probe confirmed `order=DISPATCHED` with `refund_instructions=1` | **REJECTED / RETURN TO EXECUTION** |
| `2072552f9e457e40ac730558fd42cfef2663c664` | `iter-d/paid-order-cancellation` | PASSED (10.05s) | PASSED (3.06s) | `94bcb27e` — **5 blocking findings** (sequential hook before `tx.Begin`, unguarded `SUBMITTED -> AMBIGUOUS`, fail-open status, webhook audit/mismatch ordering, reconciler 0-match escalation) | **RETURN TO EXECUTION** |
| `cf0f95bc8caff03ad8b14d7e93c2b4a5f11ba932` | `iter-d/paid-order-cancellation` | PASSED (10.76s) | PASSED (3.09s) | `fc099fad` — **4 blocking findings** (false-green 24h worker test masked by reconciler running first, split-tx escalation, blanket task resolution, `SUBMITTED` crash loop) | **RETURN TO EXECUTION** |
| `15630281273656db5c7a9f3251203ad7a49f0a7e` | `iter-d/paid-order-cancellation` | PASSED (9.94s) | PASSED (3.12s) | `4cae7ff4` — **3 blocking findings** (`ReconcileUnconfirmedRefunds` bypassed open-anomaly hold, `provider_refund_ref` consistency check/overwrite, secondary anomaly on `NEEDS_RECONCILIATION`) | **RETURN TO EXECUTION** |
| `fc226a79ef0aea2089208c2d4ed73dc99085e87f` | `iter-d/paid-order-cancellation` | **PASSED** (10.77s) | **PASSED** (3.10s vs `main` `459f140`) | `02fd59c4` — **0 blocking findings** across all 4 dimensions | **READY FOR HUMAN OWNER REVIEW** |

## Protected Paths Modified (CODEOWNERS Review Required)
- `contracts/invariants.md` (added Invariants #8–#11)
- `contracts/refund-request/schema.json` & `example.json` (new frozen outbox contract)
- `db/migrations/002_cancellation_and_refund_outbox.sql` (new schema & narrow role grants)
- `tests/architecture/boundaries_test.go` (expanded DB role denial checks)
- `tests/protected/cancellation_race_test.go` (new protected concurrency, crash, expiry, anomaly-hold suite)
- `scripts/verify_baseline.sh` (clean schema reset before re-applying base `00_roles.sql` to match fresh CI Postgres)

## Merge vs. Rollout Separation
- **Pre-merge checks (`fc226a7`):** PASSED locally; remote CI pending.
- **Merge decision:** Inactive merge (`ORDER_CANCELLATION_ENABLED=false` by default). Remote CODEOWNERS approval pending.
- **Exposure decision:** **SEPARATE APPROVAL PENDING** — 20-order pilot cohort (`pilot-cohort-1`) executed in Iteration E under explicit 10-minute SLA pause criteria.

## Explicit Untested Gaps
- `provider_ref_mismatch` escalation paths and secondary anomaly escalation onto already-`NEEDS_RECONCILIATION` refunds lack direct unit/integration tests.
- Live `cmd/server` ticker + graceful shutdown and `cmd/reconcile` refund CLI against shared `provider_state.json` (exercised in Iteration E operational scenarios).
- Cryptographic webhook signature validation (external processor boundary out of simulator scope) and remote GitHub rulesets.
