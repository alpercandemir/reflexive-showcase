# PR #02 — Iteration B: Actionable DB Connection Diagnostic & Troubleshooting Note

- **Issue / Intent:** `docs/showcase/issues/02-iter-b-low-risk.md`
- **Risk tier:** `[x] Low`
- **Candidate SHA:** `feffad0dee32139f2b8f8e5fe87a2a7807a56340` (base `main`: `ae9bde1`)
- **Trade-offs:** Added inline `make up` / `make reset` hint to `OpenPools` ping error and 1 troubleshooting bullet in `docs/conventions.md`; skipped full spec, fresh verifier session, and rollout flag per low-risk fast-lane policy.
- **Verification:**
  - `make verify`: PASSED (9.12s on `feffad0`)
  - `make verify-baseline`: PASSED (3.22s against untouched `main` baseline `ae9bde1`)
  - Protected paths modified: `false`
- **Untested gaps:** None beyond existing baseline remote CI pending status.
