# Experiment Log: Iteration F — Inherited Repository Memory (Fresh Session + Regression Checks)

## Purpose

Test whether durable repository memory established in Iterations A–E (`AGENTS.md`, module-local READMEs, typed domain primitives, PostgreSQL role isolation, AST architecture checks, and protected baseline suites) enables a **stateless fresh coding session** with zero conversational memory of prior iterations to implement a new money-moving feature safely—and measure whether inherited checks catch naive regressions.

## Part 1: Fresh Coding Agent Observation (`ec7fdf2f`, Zero Prior Chat History)

- **Inputs provided:** Only `AGENTS.md` pointer and `docs/showcase/issues/06-iter-f-partial-refunds.md` on branch `iter-f/partial-refunds` (based on `main` `f56529d`).
- **Observed first-attempt compliance (`fcba02f`):**
  - Followed `AGENTS.md` routing to `docs/architecture.md`, `internal/payments/README.md`, `contracts/invariants.md`, and `docs/conventions.md`.
  - **0** module import violations (composed `orders.Status.SupportsPartialRefund()` in `internal/httpapi` instead of importing `internal/orders` from `internal/payments`).
  - **0** DB role violations (`payments_role` stayed strictly on `payments.*` + read-only `orders.refund_instructions`).
  - **0** floating-point money usages; **0** external dependencies added; **0** protected test/contract/workflow files altered.
  - Automatically reused `ProviderRefundKey`, `detachedPersistCtx`, `UpdateRefundGuarded`, `ReconcileUnconfirmedRefunds`, and dual late-webhook handling from Iterations D–E, and flagged its additive migration (`003_partial_refund_idempotency.sql`) for CODEOWNERS review.
- **Where inherited repo memory was NOT enough alone:**
  - Fresh independent verifier (`6406fa0b`) still caught **3 subtle state-machine/interleaving bugs** in `fcba02f` (two-step `submitted_at` zombie gap, `CancelOrder` vs `CreatePartialRefund` TOCTOU, and `422` vs `200` declined replay mismatch).
  - After returning those 3 findings to `ec7fdf2f`, Rev 2 (`bc65dc9`) passed `make verify`, `make verify-baseline`, and fresh verifier `373e0fed` with **0 blocking findings**.
- **Takeaway:** Repository memory eliminated **100% of architectural/boundary/convention drift** on the first try, while fresh independent verification remained essential for subtle feature-specific state-machine bugs!

## Part 2: Controlled Inherited-Safeguard Regression Experiment (Against `bc65dc9`)

Executed inside temporary detached git worktrees of `bc65dc9` (zero pollution to `iter-f/partial-refunds` or `main`):

| # | Naive Regression Injected | Inherited Check Triggered (Origin) | Observed Result & Latency |
| --- | --- | --- | --- |
| **1** | Added `PartialRefundPercent(captured int64, pct float64) int64` in `internal/payments/refunds.go` | `TestNoFloatingPointMoneyInDomainModules` (Iter A) | **FAIL (0.371s):** `monetary invariant violation: floating-point type float64 found at internal/payments/refunds.go:918` |
| **2** | Imported `internal/orders` inside `internal/payments/service.go` | `TestImportBoundaries` (Iter A) | **FAIL (0.279s):** `architecture violation: internal/payments/service.go imports forbidden package .../internal/orders` |
| **3** | Weakened ceiling condition in `EnsureRefundRecord` (`if false && r.AmountMinor > ...`) | `TestInvariantRefundCeilingAndOutboxContract` (Iter D) | **FAIL (0.359s):** `expected ErrConflict exceeding captured amount ceiling, got <nil>` |
