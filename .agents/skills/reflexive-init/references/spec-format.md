# Change Specification & Lifecycle Format

Supporting reference for `reflexive-init` and `reflexive-execute`.

## 1. Directory Layout & Lifecycle

```text
.reflexive/
├── changes/
│   ├── <change-id>/
│   │   ├── spec.md          # Approved engineering intent (stable during execution)
│   │   └── execution.md     # Mutable execution log, retry count, and verification evidence
│   └── archive/
│       └── <YYYY-MM-DD>-<change-id>/   # Optional archived evidence for completed changes
└── scratch/                 # Gitignored temporary spikes or notes (never committed)
```

### Artifact Separation Rule

- **`spec.md`** captures *what* must be true (intent, outcomes, invariants, scope, decisions, gaps, risk, approval). Do not mutate approved intent silently during implementation. If execution invalidates an assumption or uncovers a new `BLOCKER`, stop affected work, update `spec.md` explicitly (marking prior approval `stale` if `High`/`Meta-change`), and return to discovery.
- **`execution.md`** captures *how* implementation is progressing (lifecycle state, candidate revision, retry count, minor execution assumptions, raw local verification results, untested gaps, and independent verification handoff).
- **Cleanup / archiving:** Consistent with Reflexive Engineering's artifact lifecycle, do not keep redundant specifications forever. Once a change is merged and its durable lessons live in contracts, tests, or ADRs, either move the folder to `.reflexive/changes/archive/<YYYY-MM-DD>-<change-id>/` (when historical audit evidence is valued) or delete the ephemeral folder.

## 2. `spec.md` Frontmatter Schema

```yaml
---
change_id: <kebab-case-slug>
title: <short descriptive title>
readiness: BLOCKED | READY_WITH_WARNINGS | READY
risk_tier: Low | Standard | High | Meta-change
approval_status: not_required | pending | approved | rejected | stale
approved_by: <@handle or none>
approved_at: <YYYY-MM-DD or none>
base_revision: <git commit SHA>
owner: <@handle>
---
```

### Required Sections in `spec.md`

- `## Problem & Business Intent`
- `## Observable Outcomes`
- `## Acceptance Criteria`
- `## Domain Invariants`
- `## Scope & Non-Goals`
- `## Relevant Modules & Contracts`
- `## Decisions & Assumptions`
- `## Execution Boundaries`
- `## Implementation Plan`
- `## Verification Strategy`
- `## Rollout & Recovery Considerations` (required in detail for `High`; concise `Not applicable` note acceptable for `Low`/`Standard`)
- `## Gaps (Blockers, Warnings, Info)` (Markdown table with columns: `ID | Classification | Status | Description | Impact | Proposed Resolution / Assumption | Evidence`; write a single row or `None.` when zero gaps exist)

## 3. `execution.md` Frontmatter Schema

```yaml
---
change_id: <kebab-case-slug>
lifecycle_state: discovery | blocked | ready | implementing | awaiting_independent_verification | verified | failed_or_stopped
spec_revision: <git commit SHA or revision snapshot>
candidate_revision: <git commit SHA or working-tree>
retry_budget: 3
retries_used: 0
last_updated_by: <agent-or-human-id>
---
```

### Lifecycle States

| State | Meaning | Allowed transitions |
| --- | --- | --- |
| `discovery` | Discovery in progress or spec waiting for explicit human approval (`approval_status: pending`) | `blocked`, `ready` |
| `blocked` | One or more `OPEN` `BLOCKER` gaps prevent implementation | `discovery`, `ready` |
| `ready` | `readiness` is `READY` or `READY_WITH_WARNINGS` and required approval is satisfied | `implementing`, `blocked` |
| `implementing` | Active bounded implementation and local verification loop | `awaiting_independent_verification`, `verified` (only allowlisted `Low` risk), `blocked`, `failed_or_stopped` |
| `awaiting_independent_verification` | Local implementation checks passed; waiting on protected CI, independent verifier, and/or human owner sign-off | `implementing` (rework), `verified`, `blocked`, `failed_or_stopped` |
| `verified` | All verification layers required by `risk_tier` have passed with recorded evidence on the candidate revision | (terminal / archive) |
| `failed_or_stopped` | Retry budget exhausted, contradictory requirements, or hard boundary stop | `discovery`, `blocked`, `ready` |

## 4. Proportional Sizing

Match detail to risk—avoid ceremony bloat:

- **Low (fast path):** Keep `spec.md` brief (~30–45 lines). One-line outcome, 1–2 acceptance criteria, explicit path boundary, local check command, `Rollout: Not applicable`.
- **Standard:** Concise problem, 2–4 acceptance criteria (including at least one failure/edge case), key invariants, authorized modules, local + independent check expectations.
- **High / Meta-change:** Full contract boundaries, competing transitions/races, explicit invariants, protected path boundaries, separate merge vs. rollout plan, pause/reconciliation criteria, and explicit human approval before execution.

## 5. Freshness & Revalidation Rules

Before starting or resuming execution, `reflexive-execute` must check whether `base_revision` is stale relative to current `HEAD`:

- If commits landed since `base_revision` **and** touched any file in `Relevant Modules & Contracts` or `Execution Boundaries`, re-inspect those files before coding.
- If a touched contract, invariant, or risk tier changed materially, mark `approval_status: stale` (when approval applies), record a `BLOCKER` gap if behavior is now ambiguous, and return to `reflexive-init`.
- If intervening commits are unrelated to the change's modules and contracts, record the updated `spec_revision` / current `HEAD` in `execution.md` and proceed.
