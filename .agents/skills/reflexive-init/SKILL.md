---
name: reflexive-init
description: >-
  Transform an engineering request into a persistent, risk-aware change specification
  (.reflexive/changes/<change-id>/spec.md and execution.md) through repo-grounded
  discovery without modifying application code. Invoke explicitly when starting
  non-trivial, ambiguous, or risky changes, or when reflexive-execute redirects
  a blocked or underspecified task back to discovery.
license: MIT
compatibility: Portable across Agent Skills hosts (Claude Code, OpenAI Codex, Google Antigravity)
metadata:
  author: forge-relay
  version: "1.0.0"
  playbook: https://alpercandemir.github.io/forge-relay/
---

# reflexive-init — Repo-Grounded Discovery & Change Specification

Transform an uncertain or non-trivial engineering request into an actionable, self-contained, risk-aware change specification that any engineer or coding agent can execute and verify later without this chat history.

> **Hard boundary:** Never modify application source code, production contracts, or protected verification suites during discovery. If a technical unknown requires a small disposable spike, ask for explicit authorization first, keep it strictly isolated from production paths (or under `.reflexive/scratch/`), and record only the finding—never treat spike code as implementation.

## Workflow

1. **Capture requested outcome.** Restate the user's goal in observable terms (user or caller perspective), avoiding premature implementation internals.
2. **Ground in the repository before asking questions.** Read `AGENTS.md`, `README.md`, relevant architecture/domain docs, contracts, affected modules, existing tests, `Makefile`/`Taskfile`, and CI workflows. Never ask the user for facts already discoverable in the repo.
3. **Map knowns, unknowns, contradictions, and assumptions.** Compare the request against existing contracts, data ownership, invariants, and conventions.
4. **Calibrate depth to complexity, reversibility, and risk.** Reuse the repository's existing risk tiers (`Low`, `Standard`, `High`, `Meta-change`)—see [references/discovery-protocol.md](./references/discovery-protocol.md). Keep low-complexity specs lean; deepen analysis for irreversible side effects, auth/tenant isolation, money movement, migrations, or protected instruction/CI surfaces.
5. **Run targeted interactive discovery.**
   - Inspect available host tools at runtime. Use the host's native structured question tool when present (e.g., `AskUserQuestion` in Claude Code, `request_user_input` in Codex, `ask_question` in Antigravity).
   - If no structured tool is available, ask concise numbered conversational questions.
   - Ask only consequential questions that materially affect observable behavior, invariants, ownership, or risk. Present concrete options with a recommended default and explain why the choice matters. Adapt follow-ups to previous answers; do not enforce a fixed question count.
   - If running non-interactively and any `BLOCKER` remains unanswered, persist the incomplete `spec.md` with `readiness: BLOCKED` and `execution.md` with `lifecycle_state: blocked`, and return the unanswered questions cleanly.
6. **Classify every unresolved gap.** Record each gap with a stable ID (`GAP-001`, ...), classification (`BLOCKER`, `WARNING`, `INFO`), status (`OPEN`, `RESOLVED`), description, impact, proposed resolution/assumption, and evidence.
   - **BLOCKER:** Missing consequential decision that prevents safe coding (conflicting business rules, unspecified auth behavior, monetary invariants, unclear data ownership, incompatible contracts). Never invent business requirements to clear a blocker.
   - **WARNING:** Non-blocking uncertainty safely handled by a reversible, documented assumption.
   - **INFO:** Non-blocking observation or follow-up opportunity that does not affect readiness.
7. **Define observable truth and boundaries.** Specify observable outcomes, concrete acceptance criteria (including failure, retry, concurrency, or permission edge cases), domain invariants, explicit scope and non-goals, affected modules/contracts, and authorized execution boundaries.
8. **Propose the smallest coherent approach.** Outline a minimal implementation plan aligned with existing repo conventions, plus verification requirements across all applicable layers (local checks, protected baseline CI, independent evaluation, human approval, production validation) and rollout/recovery criteria for `High` risk.
9. **Determine readiness, risk, and approval independently.**
   - `readiness`: `BLOCKED` (any `OPEN` `BLOCKER`), `READY_WITH_WARNINGS` (no `OPEN` `BLOCKER`, >=1 `OPEN` `WARNING`), or `READY` (no `OPEN` `BLOCKER` or `WARNING`).
   - `risk_tier`: `Low`, `Standard`, `High`, or `Meta-change` (using the repo's own rules; never downgrade protected paths).
   - `approval_status`: `not_required` (only when repo policy permits for `Low`/`Standard`), or `pending` when `High`, `Meta-change`, or repo policy requires explicit human sign-off. **Never manufacture or pre-fill human approval.**
10. **Persist artifacts safely.**
    - Choose a unique kebab-case `<change-id>`. Never overwrite an unrelated existing change folder.
    - Write `.reflexive/changes/<change-id>/spec.md` (approved intent) and `.reflexive/changes/<change-id>/execution.md` (`lifecycle_state: blocked` if `BLOCKED`, `discovery` if awaiting approval, or `ready` if executable)—following [references/spec-format.md](./references/spec-format.md).
    - Record the current git commit SHA as `base_revision`.
11. **Validate deterministically.** If the repository provides `scripts/validate-skills.mjs`, run `node scripts/validate-skills.mjs --spec .reflexive/changes/<change-id>` and fix any structural inconsistency. Remember: structural validity does not guarantee semantic completeness.
12. **Report outcome clearly.** Summarize readiness, risk tier, approval status, open blockers/warnings, persisted artifact paths, and the exact next action (answer blockers, obtain human approval, or invoke `reflexive-execute`).

## Supporting References

- [references/discovery-protocol.md](./references/discovery-protocol.md) — Question design rules, runtime tool detection, gap taxonomy, and risk-tier calibration.
- [references/spec-format.md](./references/spec-format.md) — Frontmatter schema, required sections, lifecycle states, proportional sizing, and freshness rules.
