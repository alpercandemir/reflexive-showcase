# PR #06 — Iteration F: Support-Initiated Partial Refunds (Fresh Agent Session)

## Intent & Risk
- **Issue / Intent:** `docs/showcase/issues/06-iter-f-partial-refunds.md`
- **Branch:** `iter-f/partial-refunds` -> `main` (local sandbox integration; remote CODEOWNERS approval for additive Migration 003 pending)
- **Risk tier:** `[x] High` · `[x] Additive DB migration (CODEOWNERS)`
- **Execution mode:** Implemented by a **genuinely fresh coding subagent (`ec7fdf2f`)** with zero prior chat history from Iterations A–E, given only `AGENTS.md` and Issue #06.
- **Key trade-offs:**
  - Added minimal nullable `idempotency_key` + partial unique index + non-empty `CHECK` in `db/migrations/003_partial_refund_idempotency.sql` instead of overloading `provider_refund_key`, keeping distinct identical-amount partial refunds cleanly separated by unique `RefundID`.
  - Composed `orders.Status.SupportsPartialRefund()` (`PAID`/`DISPATCHED`) in `internal/httpapi` while keeping ceiling math (`payments.payments FOR UPDATE`) and cancellation-outbox TOCTOU protection (`SELECT EXISTS ... FROM orders.refund_instructions`) strictly inside `internal/payments` under `payments_role`.

## Verification & Revision Trail (SHA-Bound Proof)

| Candidate SHA | Author Session | `make verify` | `make verify-baseline` | Fresh Independent Verifier | Verdict |
| --- | --- | --- | --- | --- | --- |
| `fcba02f07851c91a5bdf5e217ee6d7141c4998e6` | Fresh builder `ec7fdf2f` | PASSED | PASSED (vs `main` `f56529d`) | `6406fa0b` — **3 blocking findings** (zombie `PENDING` with `submitted_at IS NULL`, `CancelOrder` vs `CreatePartialRefund` TOCTOU, declined `422` vs `200` replay mismatch) | **RETURN TO EXECUTION** |
| `bc65dc98383098f1d943e1a6afadb2bf5c8bf59c` | Fresh builder `ec7fdf2f` | **PASSED** (arch 1.43s, int 2.33s, prot 2.89s) | **PASSED** (arch 1.41s, prot 2.80s vs `main` `f56529d`) | `373e0fed` — **ALL PASS, 0 blocking findings** | **READY FOR HUMAN OWNER REVIEW** |

## Protected Paths Modified (CODEOWNERS Review Required)
- `db/migrations/003_partial_refund_idempotency.sql` (new additive migration; flagged automatically by fresh builder)
- `tests/protected/`, `tests/architecture/`, `contracts/`, `.github/`, `scripts/verify*`, `go.mod`, `go.sum`, `AGENTS.md`: **untouched**.

## Explicit Untested Gaps
- True concurrent `CancelOrder` vs `CreatePartialRefund` overlap across separate DB roles (sequential partial-refund-then-cancel still cannot over-refund thanks to `EnsureRefundRecord` ceiling check, which escalates excess to `NEEDS_RECONCILIATION`).
- Synchronous `provider_response_mismatch` and `provider_unexpected_status` escalation branches specifically on partial refunds.
- Remote GitHub CI and human CODEOWNERS approval for Migration 003.
