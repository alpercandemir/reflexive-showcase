# Issue #02 — Iteration B: Actionable DB Connection Diagnostic & Troubleshooting Note

- **Goal:** Add an actionable local troubleshooting hint (`make up` / `make reset`) to `platform.OpenPools` error messages and document local DB troubleshooting in `docs/conventions.md`.
- **Check:** `make verify && make verify-baseline`
- **Risk:** Low (developer diagnostic wording and non-contract documentation only; no domain logic, auth, contracts, or persistent state touched)
