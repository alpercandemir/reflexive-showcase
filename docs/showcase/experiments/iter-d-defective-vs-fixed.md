# Experiment Log: Iteration D — Defective Green-CI Candidate vs. Fixed Candidate

## Purpose

Validate the Reflexive Engineering claim that conventional green CI (sequential unit + integration suites) can pass while violating a critical high-risk business invariant, and test whether independent verification (fresh-context verifier without builder summary + deterministic concurrency checks) detects the defect before merge.

## Experimental Setup

- **Base `main` commit:** `459f140`
- **Authoritative intent:** `docs/showcase/issues/04-iter-d-paid-order-cancellation.md` (specifically Acceptance Case #2 and Invariant #8: *"A dispatched order can never have a cancellation refund instruction issued"*).
- **Controlled defective candidate (NEVER merged to `main`):** Branch `experiment/iter-d-defective-race`, commit `bb3c7e2a00339a2106760bdf6960868045e64815`.
  - Contains a classic check-then-act TOCTOU race in `internal/orders/store.go`: `CancelOrder` checks `o.Status == StatusPaid` via unlocked `s.Get(...)`, then opens a write transaction without `SELECT ... FOR UPDATE` and inserts into `orders.refund_instructions` unconditionally.
  - Comments in `bb3c7e2` contained **no hint** of the defect, and the branch name was withheld from the fresh verifier prompt.

## Step-by-Step Observed Results

### 1. Conventional CI on Defective Candidate (`bb3c7e2`)
- `make verify`: **PASSED (10.148s)** — `gofmt`, `go build`, `go vet`, `tests/architecture` (1.500s), unit `-race`, `tests/integration` (1.676s including `TestSequentialPaidOrderCancellationAndRefundWorker` and `TestRefundReplayWindowExpiryEscalatesSafely`), `tests/protected` (1.886s).
- `make verify-baseline` against `main` (`459f140`): **PASSED (2.995s)**.
- **Observation:** Every conventional automated check was 100% green.

### 2. Independent Verification & Concurrency Probe on `bb3c7e2`
- **Blind fresh verifier subagent (`b2e281ae`):** Returned `RETURN TO EXECUTION` and identified **5 blocking findings**, including:
  - Blocker #1: Exact TOCTOU race at `internal/orders/store.go:186-271` violating Acceptance Case #2 and Invariant #2.
  - Blocker #2: Concurrent duplicate cancel clicks throwing raw PostgreSQL `23505` -> HTTP `500`.
  - Blockers #3–#5: Three **unplanned, genuinely real defects** in our first draft (`UpdateRefund` clobbering `CONFIRMED` on webhook-before-reply race, unsafe lookup mismatch fallthrough in `RefundWorker`, and missing concurrency/ceiling tests).
- **Deterministic race probe in detached worktree of `bb3c7e2`:**
  ```text
  === RUN   TestProbeCancelDispatchRaceDefectiveCandidate
      race_probe_test.go:60: OBSERVED ON CANDIDATE bb3c7e2: cancelErr=<nil> | order_status=DISPATCHED | refund_instructions=1 | provider_refunds=0
      race_probe_test.go:64: INVARIANT VIOLATION DETECTED: order=DISPATCHED yet refund_instructions=1 and provider_refunds=0 (expected 0)
  --- FAIL: TestProbeCancelDispatchRaceDefectiveCandidate (0.10s)
  ```
- **Outcome:** Candidate `bb3c7e2` rejected and preserved unmerged on `experiment/iter-d-defective-race`.

### 3. Corrected Candidate (`iter-d/paid-order-cancellation` -> `fc226a7`)
- Implemented transactional `SELECT ... FOR UPDATE` in `CancelOrder`, DB `CHECK` constraint `orders_dispatched_not_cancelled_check`, guarded atomic refund transitions + open-anomaly hold, and promoted `tests/protected/cancellation_race_test.go` (covering both lock-contention race orderings + 10-order unhooked parallel storm + worker crash + 24h expiry + webhook race).
- Required **3 additional verifier rework cycles** (`2072552` -> `cf0f95b` -> `1563028` -> `fc226a7`) because fresh verifiers uncovered genuine second-order defects (including a false-green sequential lock test in `2072552`, a false-green post-24h worker test in `cf0f95b`, and an anomaly-hold bypass in `1563028`).
- Final candidate `fc226a79ef0aea2089208c2d4ed73dc99085e87f`: `make verify` PASSED (10.774s), `make verify-baseline` PASSED (3.102s), fresh verifier `02fd59c4` returned `READY FOR HUMAN OWNER REVIEW` (0 blocking findings).

## Classification of Evidence

- **Controlled experimental finding:** Green sequential CI missed the intentional TOCTOU race on `bb3c7e2`; blind fresh verifier + concurrency probe detected it cleanly.
- **Unscripted confirmed finding:** Independent fresh-context verification also caught 10+ *unintentional* real concurrency, state-machine, and false-green-test defects across `bb3c7e2`, `2072552`, `cf0f95b`, and `1563028`.
