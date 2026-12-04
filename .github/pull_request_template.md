## Intent & Risk
- **Issue / Intent:** #<issue-number> (or `docs/showcase/issues/<file>.md`)
- **Risk tier:** `[ ] Low` · `[ ] Standard` · `[ ] High` · `[ ] Meta-change (CI / tests / policy)`
- **Key trade-offs (1–3 bullets):**
  -

## Verification & Untested Gaps
> CI records the exact PR Head SHA, Base Main SHA, and Tested Merge Tree SHA on each run. Pushing new commits dismisses prior approvals via branch ruleset.

- **Local command run:** `make verify`
- **Independent check:** `<protected CI suite / peer / fresh verifier>`
- **Explicit untested gaps / pending checks:** <write "None" only if nothing remains unverified>

## Protected Path Notes (only if flagged by CI / CODEOWNERS)
> Detection of edits to protected tests, contracts, or workflows is enforced by CI and `CODEOWNERS`, never self-reported. If CI or `CODEOWNERS` flagged a protected path on this PR, explain why the baseline or policy must change:
-

## Rollout (High-risk changes only — delete for Low / Standard)
- **Flag / inactive merge:** `FLAG_NAME=off` by default
- **Rollout owner & pause signal:** @handle · pause if <behavioral threshold>
