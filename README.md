# Reflexive Showcase — Order & Payment Lifecycle Service

A living reference implementation and critical empirical evaluation of the [Reflexive Engineering playbook](https://alpercandemir.github.io/forge-relay/) (evaluated against `alpercandemir/forge-relay@3106d428a9e6608b7fe49305051d615b03ad29bf`).

## What This Application Does

A Go 1.24 + PostgreSQL 17 modular monolith implementing an **Order & Payment Lifecycle Service** paired with a deterministic, fault-injecting payment provider simulator:

- **Orders (`internal/orders`):** Tenant- and customer-scoped order creation, explicit state transitions (`CREATED -> PAID -> DISPATCHED | CANCELLED`), date/status/customer filtering, combined status view, and transactional paid-order cancellation with `SELECT ... FOR UPDATE` dispatch exclusion.
- **Payments & Refunds (`internal/payments`):** Idempotent authorization and capture with tenant-namespaced provider keys, ambiguous-outcome lookup and reconciliation (`cmd/reconcile`), transactional outbox refund worker (`orders.refund_instructions -> payments.refunds`), worker crash recovery, 24h provider replay-window expiry safety, proactive pre-deadline lookup (`T+8m`), dual late-webhook handling, and support-initiated partial refunds enforcing `SUM(refunds) <= captured_amount_minor`.
- **Provider Simulator (`internal/provider`):** Deterministic external processor supporting declines, timeouts before/after commit, 503 outages, 24h idempotency window expiry, delayed/duplicate/conflicting webhooks, and optional JSON ledger persistence (`PROVIDER_STATE_FILE`). Never connects to a real payment processor or real customer data.

## Why This Showcase Exists

The objective is not to prove Reflexive Engineering right—it is to **test whether its practices work** across authentic incremental iterations (`iter-a` through `iter-f`), real verification rework loops, controlled red-team bypass attacks, simulated 20-order pilot rollouts, and a genuinely fresh stateless coding session inheriting repository memory.

## Quick Start

Prerequisites: Go 1.24+, Docker with Compose, `make`, Python 3 (for `make redteam`).

```bash
make bootstrap        # Download Go deps (only pgx/v5) and start disposable PostgreSQL 17
make verify           # Run gofmt, build, vet, architecture/DB role checks, unit, integration, and protected tests
make verify-baseline  # Overlay untouched main protected baseline onto HEAD and execute go test directly
make verify-skills    # Validate portable Agent Skills (.agents/skills/, .claude/skills/) and .reflexive/changes/ specs
make test-skills      # Run deterministic Node.js skill & adapter consistency tests
make scenario         # Run deterministic 20-order cancellation pilot (Pilot 2: 20/20 within 10m SLA)
make redteam          # Run reproducible 6-attack verification-gate selftest in disposable worktrees
make demo             # Run baseline lifecycle and ambiguous-payment reconciliation test
make reset            # Wipe and recreate disposable local PostgreSQL state
make down             # Stop and remove disposable containers
```

## Portable Agent Skills (Claude Code, Codex, Antigravity)

This repository includes the canonical Reflexive Engineering skills under [`.agents/skills/`](.agents/skills/reflexive-init/SKILL.md) (`reflexive-init` and `reflexive-execute`), synced Claude Code adapters under `.claude/skills/`, a minimal [`CLAUDE.md`](CLAUDE.md) router (`@AGENTS.md`), and [`templates/change-spec-template.md`](templates/change-spec-template.md). Invoke via `/reflexive-init` & `/reflexive-execute` (Claude Code, Antigravity) or `$reflexive-init` & `$reflexive-execute` (OpenAI Codex). For full per-harness installation and usage documentation, see the [Agent Skills section of the playbook](https://alpercandemir.github.io/forge-relay/skills/).

## Architecture & Module Boundaries

```mermaid
flowchart LR
    Caller["HTTP Caller<br/>(X-Tenant-ID, X-Customer-ID)"] --> API["internal/httpapi<br/>(thin REST transport)"]
    API --> Orders["internal/orders<br/>(orders_role)"]
    API --> Payments["internal/payments<br/>(payments_role)"]
    Orders --> DBOrders[("PostgreSQL 17<br/>schema: orders<br/>orders, audit_events,<br/>refund_instructions")]
    Payments -. "narrow SELECT + status UPDATE<br/>(DENIED on orders.orders)" .-> DBOrders
    Payments --> DBPayments[("PostgreSQL 17<br/>schema: payments<br/>payments, refunds,<br/>webhook_events, tasks")]
    Payments --> Worker["RefundWorker +<br/>Pre-Deadline Sweep"]
    Worker --> Sim["internal/provider<br/>(Deterministic Simulator)"]
    Payments --> Sim
    Sim -. "Webhooks" .-> API
```

## Order & Payment State Transitions

```mermaid
stateDiagram-v2
    [*] --> CREATED
    CREATED --> PAID: Payment captured
    PAID --> DISPATCHED: Warehouse commits (FOR UPDATE)
    PAID --> CANCELLED: Customer cancels before dispatch (FOR UPDATE)
```

```mermaid
stateDiagram-v2
    [*] --> PENDING
    PENDING --> AUTHORIZED: Provider authorizes
    PENDING --> REJECTED: Provider declines
    PENDING --> AMBIGUOUS: Timeout / 503 (fail closed)
    AUTHORIZED --> CAPTURING: Row-locked capture claim
    CAPTURING --> CAPTURED: Provider captures
    CAPTURING --> AMBIGUOUS: Timeout / 503
    AMBIGUOUS --> AUTHORIZED: Reconcile lookup
    AMBIGUOUS --> CAPTURED: Reconcile lookup
    AMBIGUOUS --> FAILED: Reconcile (0 auth matches)
```

## Cancellation & Asynchronous Refund Flow

```mermaid
sequenceDiagram
    participant C as Customer
    participant O as Orders (orders_role)
    participant W as RefundWorker (payments_role)
    participant P as Provider Simulator
    C->>O: POST /v1/orders/{id}/cancel (flag gated)
    O->>O: SELECT ... FOR UPDATE (orders.orders)
    O->>O: status=CANCELLED + INSERT orders.refund_instructions (1 tx)
    O-->>C: 200 OK (CancellationID + stable RefundID)
    W->>O: Claim PENDING instruction (FOR UPDATE SKIP LOCKED)
    W->>W: Persist payments.refunds + ProviderRefundKey BEFORE call
    W->>P: Refund(captureRef, ProviderRefundKey, Money)
    alt Synchronous REFUNDED
        W->>W: UpdateRefundGuarded -> CONFIRMED
    else Async PENDING (delayed webhook)
        W->>W: UpdateRefundGuarded -> SUBMITTED
        Note over W,P: T+8m pre-deadline LookupByIdempotencyKey confirms before 10m SLA
        P-->>W: T+18m late refund.confirmed webhook -> acknowledged (0 tasks)
    else Timeout / >24h Replay Expiry
        W->>P: LookupByIdempotencyKey (NEVER blind resubmit past 23h)
        W->>W: Confirm match OR atomic NEEDS_RECONCILIATION + task
    end
```

## Verification Trust Boundaries & Feedback Loops

```mermaid
flowchart TD
    subgraph Untrusted["Candidate Branch (Untrusted Builder Diff)"]
        Code["internal/, cmd/, tests/integration/"]
        PrCheck["PR-local make verify"]
    end
    subgraph Protected["Protected Baseline (Untouched main Overlay + CODEOWNERS)"]
        Arch["tests/architecture/ (imports, no-float, allowlist, DB 42501, CI guardrails)"]
        Prot["tests/protected/ (contracts, invariants, cancel/dispatch races, late webhooks)"]
        Roles["db/init/00_roles.sql + contracts/"]
    end
    subgraph Independent["Independent Evaluation (Fresh Context)"]
        Verif["Fresh Verifier Session<br/>(intent + diff + raw logs; builder summary withheld)"]
        Human["Human Owner / CODEOWNERS / Release Lead<br/>(Ruleset #28753612 active; human review open)"]
    end
    Code --> PrCheck
    Code --> Protected
    Code --> Verif
    Protected --> Human
    Verif --> Human
```

```mermaid
flowchart LR
    Intent["02 Intent & Spec"] --> Exec["03 Bounded Execution"]
    Exec --> Verify["04 Verification & Risk"]
    Verify --> Evolve["05 Production & Evolution"]
    Exec -. "Inner loop: local make verify" .-> Exec
    Verify -. "Verification loop: reject & rework" .-> Exec
    Evolve -. "Outer loop: promote tests, runbook, types" .-> Found["01 Foundation & Harness"]
```

## Engineering Safeguards: Enforced vs. Human-Dependent

| Safeguard | Location | Enforcement Layer |
| --- | --- | --- |
| Module import isolation & no-float money | [boundaries_test.go](tests/architecture/boundaries_test.go) | Mechanically enforced (Go AST check) |
| Direct dependency allowlist (`pgx/v5` only) | [boundaries_test.go](tests/architecture/boundaries_test.go) | Mechanically enforced (`go.mod` check) |
| DB schema ownership (`orders_role` vs `payments_role`) | [00_roles.sql](db/init/00_roles.sql), [boundaries_test.go](tests/architecture/boundaries_test.go) | Mechanically enforced (live PostgreSQL `42501`) |
| Core invariants, cancel/dispatch races, late webhooks | [tests/protected/](tests/protected/cancellation_race_test.go) | Mechanically enforced locally via `make verify-baseline` |
| Tamper-resistant `main` baseline overlay | [protected-verify.yml](.github/workflows/protected-verify.yml), [verify_baseline.sh](scripts/verify_baseline.sh) | Mechanically enforced locally (`make redteam`: 6/6 blocked) & live on GitHub Actions ([PR #1](https://github.com/alpercandemir/reflexive-showcase/pull/1)–[#4](https://github.com/alpercandemir/reflexive-showcase/pull/4): 4/4 blocked) |
| `CODEOWNERS`, branch rulesets, approval dismissal | [CODEOWNERS](.github/CODEOWNERS), [Ruleset #28753612](https://github.com/alpercandemir/reflexive-showcase/rules/28753612), [CODEOWNERS_REVIEW_PACKET.md](docs/showcase/CODEOWNERS_REVIEW_PACKET.md) | Mechanically enforced on `main` (`bypass_actors: []`); **human owner review packet ready** |
| Feature rollout authorization (`ORDER_CANCELLATION_ENABLED`) | [cmd/server/main.go](cmd/server/main.go), [refund-reconciliation.md](docs/runbooks/refund-reconciliation.md) | Default OFF in code; **human Release Lead sign-off required** |

## Follow the Development History & Evidence

- **Curated End-to-End Walkthrough:** [docs/showcase/WALKTHROUGH.md](docs/showcase/WALKTHROUGH.md)
- **Companion Case Study (for Reflexive Engineering site):** [docs/showcase/CASE_STUDY.md](docs/showcase/CASE_STUDY.md)
- **Honest Critical Evaluation & Undertow Assessment:** [docs/showcase/EVALUATION.md](docs/showcase/EVALUATION.md)
- **Playbook Practice Coverage Map:** [docs/showcase/PRACTICE_COVERAGE_MAP.md](docs/showcase/PRACTICE_COVERAGE_MAP.md)
- **Progress Record, Live GitHub Evidence & Human Review Packet:** [docs/showcase/PROGRESS.md](docs/showcase/PROGRESS.md) · [docs/showcase/GITHUB_PENDING.md](docs/showcase/GITHUB_PENDING.md) · [docs/showcase/CODEOWNERS_REVIEW_PACKET.md](docs/showcase/CODEOWNERS_REVIEW_PACKET.md)
- **Durable Engineering Docs:** [AGENTS.md](AGENTS.md) · [docs/architecture.md](docs/architecture.md) · [docs/domain.md](docs/domain.md) · [docs/conventions.md](docs/conventions.md) · [ADR 0001](docs/adr/0001-stack-and-modular-monolith.md) · [Runbook](docs/runbooks/refund-reconciliation.md)

## Known Limitations

- **Solo-owner human principal separation & bot token scoping:** Live GitHub Branch Ruleset [`#28753612`](https://github.com/alpercandemir/reflexive-showcase/rules/28753612) and live 4-PR GitHub Actions red-team selftest are verified ([GITHUB_PENDING.md](docs/showcase/GITHUB_PENDING.md)), but a single-owner repository lacks a second human principal for CODEOWNERS approval, and automated bot token scoping (`no workflows: write`) applies when adding CI/agent apps. Human Code Owner review remains open ([CODEOWNERS_REVIEW_PACKET.md](docs/showcase/CODEOWNERS_REVIEW_PACKET.md)).
- **Simulated external provider & pilot traffic:** Operational pilots run against an in-process deterministic simulator and controllable clock rather than live payment networks or real customers.
- **Same-model verifier independence:** Fresh independent verifier sessions ran in isolated contexts with builder summaries withheld, but used the same underlying model family as the builder; human owner review remains essential.
- **Transport security:** `POST /v1/webhooks/provider` has no cryptographic HMAC signature check, and caller auth headers (`X-Tenant-ID`, `X-Customer-ID`) assume an upstream authenticating gateway.
