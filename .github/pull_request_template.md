## Intent & Risk
- **Issue / Intent:** #<issue-number> (or `docs/showcase/issues/<file>.md`)
- **Proposed risk tier:** `[ ] Low` · `[ ] Standard` · `[ ] High` · `[ ] Meta-change (CI / tests / agent-routed docs / policy)`
> **Non-authoritative metadata:** Checking `Low` here never unlocks auto-merge. Merge requires the `main` branch ruleset (required checks + Code Owner review); `Meta-change` and high-risk boundaries are enforced mechanically by `CODEOWNERS` and the ruleset, and human reviewers escalate semantic risk when inspecting the diff.
- **Key trade-offs (1–3 bullets):**
  -

## Observable behavior
> Keep concise (1–2 sentences for routine PRs). For behavior-preserving
> refactors, dependency upgrades, docs, or tooling, state what stays unchanged.

- **Before:**
- **After:**

## Verification & Untested Gaps
> CI records the exact PR Head SHA, Base Main SHA, and Tested Merge Tree SHA on each run. Pushing new commits dismisses prior approvals via branch ruleset.

- **Local command run:** `make verify` (and `make verify-baseline` when protected paths are touched)
- **Independent check:** `<protected CI suite / peer / fresh verifier>`
- **Explicit untested gaps / pending checks:** <write "None" only if nothing remains unverified>

## Protected Path Notes (only if flagged by CI / CODEOWNERS)
> Detection of edits to protected tests, contracts, workflows, or agent-routed docs is enforced by CI and `CODEOWNERS`, never self-reported. If CI or `CODEOWNERS` flagged a protected path on this PR, explain why the baseline or policy must change:
-

## Rollout (High-risk changes only — delete for Low / Standard)
- **Flag / inactive merge:** `FLAG_NAME=off` by default
- **Rollout owner & pause signal:** @handle · pause if <behavioral threshold>
