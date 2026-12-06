# Discovery Protocol & Gap Classification Reference

Supporting reference for `reflexive-init`. Load on demand during discovery.

## 1. Runtime Interaction Detection

Do not assume a specific host tool name exists. Check the tools available in your current runtime:

| Host Agent | Typical Structured Question Tool | Fallback |
| --- | --- | --- |
| Claude Code | `AskUserQuestion` | Concise numbered Markdown questions |
| OpenAI Codex | `request_user_input` (when supported by mode) | Concise numbered Markdown questions |
| Google Antigravity | `ask_question` | Concise numbered Markdown questions |
| Non-interactive / CI / headless | None | Persist `spec.md` (`readiness: BLOCKED`) and `execution.md` (`lifecycle_state: blocked`), list open `BLOCKER` questions, and stop |

### Question Quality Rules

1. **Repo first, human second.** Check `AGENTS.md`, contracts, schemas, tests, and recent commits before asking. Never ask what language, framework, or existing contract shape the repo uses.
2. **Ask only what changes the design.** Skip cosmetic preferences or obvious implementation details you can decide inside existing conventions.
3. **Explain the stakes.** State in one sentence why the answer changes observable behavior, invariants, or risk.
4. **Offer concrete options + recommended default.** Provide 2–4 distinct choices with trade-offs and mark the pragmatic default when one exists.
5. **Adapt dynamically.** Stop asking as soon as all `BLOCKER` gaps are resolved; do not pad to an arbitrary number of questions.

## 2. Gap Classification Rules

Every unresolved uncertainty recorded in `spec.md` must include:

- **ID:** Stable identifier within the spec (`GAP-001`, `GAP-002`, ...; never reuse an ID after resolving).
- **Classification:** `BLOCKER`, `WARNING`, or `INFO`.
- **Status:** `OPEN` or `RESOLVED`.
- **Description:** Concrete missing decision, contradiction, or unknown.
- **Impact:** What breaks or becomes ambiguous if left unresolved.
- **Proposed Resolution / Assumption:** Concrete decision options (for `BLOCKER`), reversible assumption (for `WARNING`), or follow-up note (for `INFO`).
- **Evidence:** File paths, contract names, test failures, or user statements grounding the gap.

### Examples by Classification

| Classification | When to use | Examples |
| --- | --- | --- |
| `BLOCKER` | Cannot safely implement without guessing business intent, authorization, or irreversible behavior | Conflicting refund rules between Orders and Payments; unknown caller permission boundary (owner vs. support admin); ambiguous currency rounding on partial refunds; unclear schema ownership; incompatible public API change. |
| `WARNING` | Safe to proceed using a documented, reversible assumption that does not silently alter business invariants or risk tier | Default sort tie-breaker when timestamps collide (e.g., deterministic ID order); default pagination limit when omitted by caller; exact warning log phrasing. |
| `INFO` | Observation worth noting without blocking execution | Pre-existing unused helper in an adjacent module; future refactor opportunity outside current scope. |

> **Rule:** Never downgrade a business-critical uncertainty to `WARNING` just to reach `READY_WITH_WARNINGS`. If getting the assumption wrong causes data corruption, authorization bypass, financial loss, or contract breakage, it is a `BLOCKER`.

## 3. Orthogonal Status Model

Keep three dimensions strictly separate:

1. **Readiness** (completeness of engineering intent):
   - `BLOCKED` — >=1 `OPEN` `BLOCKER`. Execution is prohibited.
   - `READY_WITH_WARNINGS` — 0 `OPEN` `BLOCKER`, >=1 `OPEN` `WARNING`. Execution allowed if assumptions remain documented and safe.
   - `READY` — 0 `OPEN` `BLOCKER` and 0 `OPEN` `WARNING`.
2. **Risk Tier** (reuse the repository's existing classification—in Reflexive Engineering playbooks):
   - `Low` — Strictly allowlisted external/non-executable docs or isolated low-impact edits with trivial revert.
   - `Standard` — Everyday product feature or bugfix touching application code within clear boundaries.
   - `High` — Auth/tenant isolation, money movement/billing, irreversible external side effects, schema/data migrations, concurrency-sensitive state machines.
   - `Meta-change` — Edits to `.github/` workflows, `tests/protected/`, `contracts/`, `scripts/verify*`, `AGENTS.md`, or agent-routed engineering docs.
3. **Approval Status** (human authorization of intent):
   - `not_required` — Only valid when risk is `Low` or `Standard` and repo policy does not require pre-execution spec approval.
   - `pending` — Required for `High`, `Meta-change`, or whenever repo policy requires explicit sign-off before execution.
   - `approved` — Explicitly granted by a named human owner (`approved_by` and `approved_at` populated by human confirmation, never fabricated by an agent).
   - `rejected` — Human rejected the proposed approach.
   - `stale` — Previously approved spec whose `base_revision`, touched contracts, or risk tier materially changed and requires re-confirmation.

## 4. Disposable Technical Exploration (Spikes)

When discovery hits a genuine technical unknown (e.g., library behavior, query plan, external API payload) that reading code alone cannot answer:

1. Explain the specific question the spike will answer and ask for explicit authorization before running throwaway code.
2. Keep spike files strictly outside production modules (e.g., under `.reflexive/scratch/`, which is gitignored) or discard them cleanly before finalizing `spec.md`.
3. Record the verified finding in `spec.md` under `Decisions & Assumptions` and never carry unreviewed spike code straight into production implementation.
