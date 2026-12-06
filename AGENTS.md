# Reflexive Showcase — Agent Context Router

Use English for all code, identifiers, SQL, docs, tests, and commits.

## Start here

- Setup and commands: `README.md`, `Makefile`
- System map and module boundaries: `docs/architecture.md`
- Domain states, money rules, and invariants: `docs/domain.md`, `contracts/invariants.md`
- Code conventions: `docs/conventions.md`
- Operational recovery: `docs/runbooks/refund-reconciliation.md`
- Portable Agent Skills (Claude Code, Codex, Antigravity): `.agents/skills/` (`reflexive-init`, `reflexive-execute`), `templates/change-spec-template.md`, `.reflexive/changes/`

## Module-local context (read before editing a module)

- Orders (`internal/orders/`): `internal/orders/README.md`
- Payments (`internal/payments/`): `internal/payments/README.md`
- Payment provider simulator (`internal/provider/`): `internal/provider/README.md`
- API & cross-module schemas: `contracts/` before editing producers or consumers

## Standard commands

- `make up` / `make reset` / `make down` — Manage disposable local PostgreSQL 17
- `make verify` — Format, build, vet, architecture/DB role checks, unit, integration, and protected tests
- `make verify-baseline` — Run untouched `main` baseline checks against HEAD
- `make verify-skills` / `make test-skills` — Validate portable agent skills, adapters, and `.reflexive/changes/` specs
- `make scenario` — Run deterministic 20-order cancellation pilot scenario

## Hard boundaries (enforced by `tests/architecture` & `tests/protected`)

- Use `domain.Money` (`int64` minor units + currency); never `float32`/`float64`.
- Respect DB role isolation (`orders_role` vs `payments_role`) and `internal/` import boundaries.
- Do not add external Go dependencies outside `tests/architecture/boundaries_test.go` allowlist without owner review.
- Never weaken assertions, skip tests, or edit `tests/protected/`, `contracts/`, `.github/`, `db/migrations/`, or `scripts/verify*` to force a passing check.
