# PR #01 — Iteration A: Repository Foundation & Baseline Order/Payment Lifecycle

## Intent & Risk
- **Issue / Intent:** `docs/showcase/issues/01-iter-a-foundation.md`
- **Branch:** `iter-a/foundation` -> `main` (local sandbox integration; remote GitHub PR/CODEOWNERS approval pending)
- **Risk tier:** `[x] High` · `[x] Meta-change (CI / tests / policy)`
- **Key trade-offs:**
  - Selected Go 1.24 + PostgreSQL 17 + `pgx/v5` (1 direct external dependency) over Python/Java for compile-time domain types, built-in `-race`, fast local verify cycles, and zero framework magic (ADR 0001).
  - Enforced real PostgreSQL role boundaries (`orders_role` vs `payments_role`) and AST import/no-float/allowlist checks from day one.
  - Persisted simulator state via an optional JSON ledger file (`PROVIDER_STATE_FILE`) so standalone `cmd/reconcile` fails closed if missing rather than reconciling against an empty in-memory simulator.

## Verification & Revision Trail (SHA-Bound Proof)

| Candidate SHA | Local `make verify` | Independent Fresh Verifier (Subagent) | Verdict |
| --- | --- | --- | --- |
| `a3b662ce97d499dd1ebfdd153f059008fe4eccb8` | PASSED (7.44s) | `f2eecedf` — **6 blocking findings** (cross-tenant provider key collision, concurrent capture race, swallowed persist/notifier errors, empty simulator in `cmd/reconcile`, missing authorize order/active-payment guards, unsafe webhook validation/tx split) | **RETURN TO EXECUTION** |
| `e5d054d00f98f29c46bb74efca411859ea227e5d` | PASSED (9.67s) | `70594102` — **3 blocking findings** (delayed `payment.authorized` webhook reverting capture-`AMBIGUOUS`, reconciler hijacking in-flight `CAPTURING`, post-`DISPATCHED` idempotent capture replay returning `409`) | **RETURN TO EXECUTION** |
| `e680533d377f92fad2483730b0e22a2514460f84` | PASSED (~8s) | `0efdeb95` — **0 blocking findings** (6 non-blocking follow-ups recorded) | **READY FOR HUMAN OWNER REVIEW** |

### Independent Verifier Limitations (Disclosed)
- Fresh verifier subagents ran in isolated contexts without builder conversation history or PR summaries, following `templates/independent-verifier-prompt.md`, but used the same underlying model family as the builder.
- Human CODEOWNERS approval for protected paths (`.github/`, `tests/protected/`, `tests/architecture/`, `contracts/`, `db/init/`, `db/migrations/`, `scripts/verify*`, `Makefile`, `go.mod`, `go.sum`, `AGENTS.md`) remains **Pending human action** (tracked in `docs/showcase/GITHUB_PENDING.md`).

### Explicit Untested Gaps (Carried Forward)
- Remote GitHub Actions execution (`Verify PR`, `Verify against main baseline`) and remote GitHub Branch Ruleset enforcement.
- Live multi-process E2E test of `cmd/server` + `cmd/reconcile` binaries against shared `tmp/provider_state.json`.
- `POST /v1/webhooks/provider` lacks cryptographic signature verification (simulated external dependency only).
- Non-blocking follow-ups from `0efdeb95`: map `ErrProviderDeclined` on capture to HTTP 4xx instead of 500, add `:` check to `NewRefundID` (before Iteration D), add structured logging in `payments.Service`/`httpapi.Server`, and tighten audit tables to append-only grants.
