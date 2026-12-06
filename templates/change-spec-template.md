# Change Specification & Execution Record Template

Use this two-file format for changes that need persistent, resumable intent across sessions or coding agents (typically `Standard`, `High`, or `Meta-change` work, or a compact fast-path record for `Low` risk).

Store active changes under `.reflexive/changes/<change-id>/`:

- `spec.md` — **Approved engineering intent.** Keep stable during execution; update only through explicit re-discovery (`reflexive-init`) and re-approval when required.
- `execution.md` — **Mutable execution state and verification evidence.** Updated as work progresses so any fresh agent or engineer can resume without chat history.

> For routine changes that do not need a persistent change folder, keep using the 3-to-8-line issue notes in the [Reflexive Engineering Intent Templates](https://alpercandemir.github.io/forge-relay/starter-kit/#intent-templates). Match specification depth to risk and reversibility.

---

## 1. `spec.md` (Approved Engineering Intent)

```markdown
---
change_id: <kebab-case-slug>
title: <concise human title>
readiness: BLOCKED | READY_WITH_WARNINGS | READY
risk_tier: Low | Standard | High | Meta-change
approval_status: not_required | pending | approved | rejected | stale
approved_by: <@handle or none>
approved_at: <YYYY-MM-DD or none>
base_revision: <git commit SHA>
owner: <@handle>
---

# Change Specification: <title>

## Problem & Business Intent
<What fails today or what capability is needed, stated from the user or caller perspective.>

## Observable Outcomes
1. <Exact observable behavior after the change.>

## Acceptance Criteria
1. <Primary happy path.>
2. <Failure, retry, race, or authorization edge case.>

## Domain Invariants
- <Hard rule that must hold across retries, restarts, and callers.>

## Scope & Non-Goals
### In Scope
- <Modules, endpoints, contracts, or docs authorized for change.>

### Non-Goals
- <Explicit boundaries this change must not cross.>

## Relevant Modules & Contracts
- `<path/to/module>` — <role and owner>
- `<path/to/contract>` — <contract or schema boundary>

## Decisions & Assumptions
- **DEC-001:** <Settled decision or reversible assumption and why it is safe.>

## Execution Boundaries
- **Authorized paths:** <directories or files allowed to change>
- **Protected paths (do not weaken or silently edit):** <tests/protected/, contracts/, .github/, scripts/verify*, AGENTS.md>
- **Retry budget:** 3

## Implementation Plan
1. <Smallest coherent implementation step.>

## Verification Strategy
- **Local implementation checks:** `<e.g. make verify>`
- **Protected verification:** `<e.g. Verify against main baseline CI job>`
- **Independent evaluation:** `<None (Low) | Fresh-context verifier or peer (Standard) | Fresh-context verifier + domain owner (High/Meta-change)>`
- **Human approval:** `<Not required (allowlisted Low) | Accountable reviewer (Standard) | Domain / Code Owner (High/Meta-change)>`
- **Production validation:** `<Not applicable | Pilot cohort, behavioral signal, and pause criteria>`

## Rollout & Recovery Considerations
<!-- Required for High risk; keep brief or state "Not applicable (standard deploy/revert)" for Low/Standard. -->
- **Merge strategy:** <e.g. Inactive behind feature flag `FLAG_NAME=off`>
- **Pilot & pause criteria:** <cohort size, behavioral metric, exact pause condition>
- **Reconciliation / recovery:** <how to repair partial or external side effects if paused>

## Gaps (Blockers, Warnings, Info)

| ID | Classification | Status | Description | Impact | Proposed Resolution / Assumption | Evidence |
| --- | --- | --- | --- | --- | --- | --- |
| GAP-001 | BLOCKER | OPEN | <Missing consequential business decision> | <Why coding now is unsafe> | <Question with options and recommended default> | <File path, contract, or trace> |
```

---

## 2. `execution.md` (Mutable Progress & Verification Evidence)

```markdown
---
change_id: <kebab-case-slug>
lifecycle_state: discovery | blocked | ready | implementing | awaiting_independent_verification | verified | failed_or_stopped
spec_revision: <git SHA of base/spec snapshot>
candidate_revision: <git commit SHA or working-tree>
retry_budget: 3
retries_used: 0
last_updated_by: <agent-or-human-id>
---

# Execution Record: <change_id>

## Current Status
- **Lifecycle state:** `<state>`
- **Active spec:** [spec.md](./spec.md)
- **Readiness checked at start:** `<READY | READY_WITH_WARNINGS>`

## Execution Log
- **YYYY-MM-DD:** <Concise milestone, decision, or attempt result.>

## Recorded Assumptions During Execution
- <Minor non-blocking assumption recorded safely during implementation, or "None".>

## Local Verification Evidence
- **Command:** `<exact command run>`
- **Candidate revision:** `<commit SHA or working-tree>`
- **Exit code:** `<0 | non-zero>`
- **Observed output (verbatim excerpt):**
  ```text
  <paste raw output summary>
  ```
- **Explicit untested gaps:** <list anything not covered locally, or "None">

## Independent Verification Handoff
> Local verification executed by the implementation agent is NEVER independent verification.

- **Local implementation checks:** `[PASSED | FAILED | PENDING]` — <command + revision>
- **Protected verification (CI / baseline overlay):** `[PASSED | FAILED | PENDING | N/A]` — <check name or workflow run>
- **Independent evaluation (fresh context / peer):** `[PASSED | FAILED | PENDING | N/A]` — <reviewer or verifier artifact>
- **Human approval:** `[APPROVED | PENDING | N/A]` — <approver and commit SHA>
- **Production validation:** `[PASSED | PENDING | N/A]` — <pilot or post-deploy signal>
```
